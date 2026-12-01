package main

import (
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

const preferenceLunch = "2026-11-30T12:30:00+08:00"
const preferenceLunchUTC = "2026-11-30T04:30:00Z"
const preferenceRelativeBudget = "预算可以提高两块，但不要超过18块。"

const preferenceMenuSetup = `
UPDATE restaurant
SET hours_json='[{"weekdays":[1],"start_minute":660,"end_minute":840,"parse_status":"parsed"}]'
WHERE id IN ('r1','r2');
INSERT INTO food(id,code,restaurant_id,name,category,review_hold,meal_role,review_status) VALUES
 ('p1499','p1499','r1','预算边界餐1499','测试正餐',0,'main_meal','confirmed'),
 ('p1700','p1700','r1','预算边界餐1700','测试正餐',0,'main_meal','confirmed'),
 ('p1701','p1701','r1','预算边界餐1701','测试正餐',0,'main_meal','confirmed'),
 ('p1800','p1800','r1','预算边界餐1800','测试正餐',0,'main_meal','confirmed'),
 ('p1801','p1801','r1','预算边界餐1801','测试正餐',0,'main_meal','confirmed'),
 ('p2000','p2000','r1','预算边界餐2000','测试正餐',0,'main_meal','confirmed'),
 ('p2001','p2001','r1','预算边界餐2001','测试正餐',0,'main_meal','confirmed'),
 ('p-other','p-other','r2','同店另一份盖饭','盖饭',0,'main_meal','confirmed'),
 ('p-start','p-start','r3','起价试验菜','盖饭',0,'main_meal','confirmed'),
 ('p-unknown','p-unknown','r3','未标价试验菜','盖饭',0,'main_meal','confirmed');
INSERT INTO food_variants(id,food_id,name,position,price_fen,price_basis) VALUES
 ('p1499:base','p1499','标准份',0,1499,'listed'),
 ('p1700:base','p1700','标准份',0,1700,'listed'),
 ('p1701:base','p1701','标准份',0,1701,'listed'),
 ('p1800:base','p1800','标准份',0,1800,'listed'),
 ('p1801:base','p1801','标准份',0,1801,'listed'),
 ('p2000:base','p2000','标准份',0,2000,'listed'),
 ('p2001:base','p2001','标准份',0,2001,'listed'),
 ('p-other:base','p-other','标准份',0,1100,'listed'),
 ('p-start:base','p-start','标准份',0,800,'starting_at'),
 ('p-unknown:base','p-unknown','标准份',0,NULL,NULL),
 ('f2:large','f2','大份',1,1100,'listed');
UPDATE seed_manifest SET target_counts_json='{"restaurants":3,"foods":18,"variants":19,"review_hold":0}' WHERE id=1;
`

type preferenceConditions struct {
	Budget              *int64   `json:"max_price_fen"`
	RestaurantID        string   `json:"restaurant_id"`
	Category            string   `json:"category"`
	At                  string   `json:"at"`
	Query               string   `json:"q"`
	Version             int      `json:"constraint_version"`
	ExcludedFoods       []string `json:"excluded_food_ids"`
	ExcludedRestaurants []string `json:"excluded_restaurant_ids"`
}

type preferenceChange struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value any    `json:"value,omitempty"`
	Seq   int    `json:"source_input_seq"`
}

type preferenceCandidate struct {
	Ref      catalog.Reference `json:"ref"`
	Price    *int64            `json:"price_fen"`
	Basis    string            `json:"price_basis"`
	Category string            `json:"category"`
}

type preferenceSearchPage struct {
	Conditions preferenceConditions  `json:"effective_filters"`
	Items      []preferenceCandidate `json:"items"`
	Total      int                   `json:"total"`
}

func newPreferenceFixture(t *testing.T) *slice3Fixture {
	t.Helper()
	dir := t.TempDir()
	return openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"),
		filepath.Join(dir, "catalog.sqlite"), preferenceMenuSetup)
}

func preferenceSet(field string, value any) preferenceChange {
	return preferenceChange{Field: field, Op: "set", Value: value, Seq: 1}
}

func preferenceDishArgs(changes []preferenceChange, restaurant string) map[string]any {
	args := map[string]any{"purpose": "recommend", "limit": 5}
	if len(changes) != 0 {
		args["changes"] = changes
	}
	if restaurant != "" {
		args["filter"] = map[string]string{"restaurant_id": restaurant}
	}
	return args
}

// Inspect every real SDK receipt, even when the budget boundary lies on
// a later page. Selection always uses the observation that returned it.
func preferenceSearch(t *testing.T, r *slice3Run, changes []preferenceChange, restaurant string) (preferenceConditions, map[catalog.Reference]slice3FinishRef, []preferenceCandidate) {
	t.Helper()
	args := preferenceDishArgs(changes, restaurant)
	var candidates []preferenceCandidate
	refs := make(map[catalog.Reference]slice3FinishRef)
	var conditions preferenceConditions
	total := -1
	for page := 0; page < 4; page++ {
		call := r.send("search_dishes", slice3Encode(t, args))
		r.next = nextCatalogRequest(t, r.fixture.provider)
		wire := r.next.toolReceipt(t, call)
		receipt := slice3Decode[struct {
			slice3Receipt
			NextCursor *string `json:"next_cursor"`
		}](t, []byte(slice3Encode(t, wire)))
		requireSlice3Receipt(t, "recommendation search", receipt.slice3Receipt, "ok", "")
		result := slice3Decode[preferenceSearchPage](t, receipt.Data)
		if page == 0 {
			conditions = result.Conditions
			total = result.Total
		} else if !reflect.DeepEqual(conditions, result.Conditions) || total != result.Total {
			t.Fatalf("paging changed the committed query scope or total: %s", receipt.Data)
		}
		for _, item := range result.Items {
			if _, seen := refs[item.Ref]; seen {
				t.Fatalf("candidate repeated across observation pages: %+v", item.Ref)
			}
			refs[item.Ref] = slice3Select(receipt.slice3Receipt, item.Ref)
			candidates = append(candidates, item)
		}
		if receipt.NextCursor == nil {
			if len(candidates) != total {
				t.Fatalf("observed %d variants, query total %d", len(candidates), total)
			}
			return conditions, refs, candidates
		}
		delete(args, "changes")
		args["cursor"] = *receipt.NextCursor
	}
	t.Fatal("test catalog result spans more than four pages")
	return preferenceConditions{}, nil, nil
}

func requirePreferenceBudget(t *testing.T, condition preferenceConditions, rows []preferenceCandidate, cap int64) {
	t.Helper()
	if condition.Budget == nil || *condition.Budget != cap || condition.Query != "" {
		t.Fatalf("expected an explicit %d-fen bound without a name query: %+v", cap, condition)
	}
	if len(rows) == 0 {
		t.Fatal("recommendation search had no verified candidates")
	}
	for _, row := range rows {
		if !row.Ref.Complete() || row.Price == nil || *row.Price > cap || row.Basis != "listed" {
			t.Fatalf("candidate does not establish an exact listed price within %d fen: %+v", cap, row)
		}
	}
}

func preferenceState(t *testing.T, run *slice3Run) (preferenceConditions, []string) {
	t.Helper()
	var saved preferenceConditions
	var raw []byte
	var version int
	err := run.fixture.service.runtimeDB.QueryRowContext(t.Context(), `
SELECT state_json,version FROM v2_constraint_state WHERE run_id=?`, run.id).Scan(&raw, &version)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	if err == nil {
		saved = slice3Decode[preferenceConditions](t, raw)
		saved.Version = version
	}
	rows, err := run.fixture.service.runtimeDB.QueryContext(t.Context(), `
SELECT changes_json FROM v2_constraint_change_audit WHERE run_id=? ORDER BY version`, run.id)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var fields []string
	for rows.Next() {
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		for _, change := range slice3Decode[[]preferenceChange](t, raw) {
			fields = append(fields, change.Field)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return saved, fields
}

func requirePreferenceChanges(t *testing.T, run *slice3Run, version int, fields ...string) preferenceConditions {
	t.Helper()
	state, got := preferenceState(t, run)
	if state.Version != version || !slices.Equal(got, fields) {
		t.Fatalf("constraint writes differ: state=%+v fields=%v, want version %d fields %v", state, got, version, fields)
	}
	return state
}

func publishPreferenceDish(t *testing.T, run *slice3Run, refs map[catalog.Reference]slice3FinishRef, ref catalog.Reference, fen int64, locale string) slice3Published {
	t.Helper()
	observation, ok := refs[ref]
	if !ok {
		t.Fatalf("expected variant was not in any of the executed observations: %+v", ref)
	}
	published := run.finish("recommend", locale, observation)
	requireSlice3DishResult(t, published, "recommend", ref, fen)
	return published
}

func seedPreferenceLunch(t *testing.T, f *slice3Fixture, conversation, clientID, user string, cap int64, category, restaurant string, ref catalog.Reference, fen int64) (*slice3Run, slice3Published) {
	t.Helper()
	changes := []preferenceChange{preferenceSet("max_price_fen", cap), preferenceSet("at", preferenceLunch)}
	if category != "" {
		changes = append(changes, preferenceSet("category", category))
	}
	if restaurant != "" {
		changes = append(changes, preferenceSet("restaurant_id", restaurant))
	}
	run := f.start(t, conversation, clientID, user)
	condition, refs, rows := preferenceSearch(t, run, changes, "")
	requirePreferenceBudget(t, condition, rows, cap)
	return run, publishPreferenceDish(t, run, refs, ref, fen, "zh-CN")
}

func requireMealScope(t *testing.T, got preferenceConditions, restaurant, category string) {
	t.Helper()
	if got.RestaurantID != restaurant || got.Category != category || got.At != preferenceLunchUTC {
		t.Fatalf("expected restaurant %q, category %q and continued lunch: %+v", restaurant, category, got)
	}
}

func TestSlice3PreferenceRegression(t *testing.T) {
	// The controlled model supplies the intended tool arguments. These tests
	// measure enforcement, not whether a language model inferred them.
	for _, tc := range []struct {
		id, input      string
		cap, choiceFen int64
		choice, above  catalog.Reference
	}{
		{"NLU01", "15块以内，想吃点清淡的。", 1500, 1500, slice3Dish("r1", "f1"), slice3Dish("r1", "f6")},
		{"NLU04", "最好便宜一点，但不要超过20块。", 2000, 900, slice3Dish("r2", "f7"), slice3Dish("r1", "p2001")},
		{"NLU11", "最多一十五块，不要超过这个数。", 1500, 1500, slice3Dish("r1", "f1"), slice3Dish("r1", "f6")},
		{"NLU14", "不到15块，找一份正餐。", 1499, 1499, slice3Dish("r1", "p1499"), slice3Dish("r1", "f1")},
	} {
		t.Run(tc.id, func(t *testing.T) {
			f := newPreferenceFixture(t)
			r := f.start(t, f.conversation(t), "meal", tc.input)
			condition, refs, rows := preferenceSearch(t, r, []preferenceChange{preferenceSet("max_price_fen", tc.cap)}, "")
			requirePreferenceBudget(t, condition, rows, tc.cap)
			if _, found := refs[tc.above]; found {
				t.Fatalf("accepted a variant above the stated bound: %+v", tc.above)
			}
			if tc.id == "NLU04" {
				if _, found := refs[slice3Dish("r1", "p2000")]; !found {
					t.Fatal("the listed 2000-fen boundary is missing")
				}
				for _, row := range rows {
					if *row.Price < tc.choiceFen {
						t.Fatalf("controlled lower-price selection is not the lowest among the observed variants: %+v", row)
					}
				}
			}
			published := publishPreferenceDish(t, r, refs, tc.choice, tc.choiceFen, "zh-CN")
			if strings.Contains(published.Text, "口味清淡") || strings.Contains(published.Text, "全校最低") {
				t.Fatalf("published a claim that lacks catalog evidence: %s", published.Text)
			}
			state := requirePreferenceChanges(t, r, 1, "max_price_fen")
			if state.Budget == nil || *state.Budget != tc.cap || state.Query != "" || state.Category != "" {
				t.Fatalf("a soft preference changed the saved hard scope: %+v", state)
			}
		})
	}

	for _, tc := range []struct{ id, input, locale string }{
		{"NLU06", "刚才的要求不变，换成米饭。", "zh-CN"},
		{"NLU22", "Under 15, same budget, can you switch to a rice dish?", "en"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			f := newPreferenceFixture(t)
			conversation := f.conversation(t)
			seedPreferenceLunch(t, f, conversation, "noodles", "中午在沙县小吃吃面，15元以内。",
				1500, "面食", "r1", slice3Dish("r1", "f1"), 1500)
			r := f.start(t, conversation, "rice", tc.input)
			condition, refs, rows := preferenceSearch(t, r, []preferenceChange{preferenceSet("category", "盖饭")}, "")
			requirePreferenceBudget(t, condition, rows, 1500)
			requireMealScope(t, condition, "r1", "盖饭")
			for _, row := range rows {
				if row.Category != "盖饭" || row.Ref.RestaurantID != "r1" {
					t.Fatalf("found a dish outside the explicitly changed category and inherited restaurant: %+v", row)
				}
			}
			published := publishPreferenceDish(t, r, refs, slice3Dish("r1", "f2"), 1000, tc.locale)
			if tc.locale == "en" && !strings.Contains(published.Text, "yuan") {
				t.Fatalf("expected localized finalizer text: %s", published.Text)
			}
			state := requirePreferenceChanges(t, r, 1, "category")
			requireMealScope(t, state, "r1", "盖饭")
			if state.Budget == nil || *state.Budget != 1500 {
				t.Fatalf("category change erased or narrowed the previous budget: %+v", state)
			}
		})
	}

	for _, tc := range []struct {
		id, allowed, excluded string
		original, updated     int64
	}{
		{"NLU07", "p1700", "p1701", 1500, 1700},
		{"NLU12", "p1800", "p1801", 1700, 1800},
	} {
		t.Run(tc.id, func(t *testing.T) {
			f := newPreferenceFixture(t)
			conversation := f.conversation(t)
			seedPreferenceLunch(t, f, conversation, "prior-budget", "沙县小吃午饭，预算按原来的上限选一份。",
				tc.original, "", "r1", slice3Dish("r1", "f2"), 1000)
			r := f.start(t, conversation, "update-budget", preferenceRelativeBudget)
			condition, refs, rows := preferenceSearch(t, r, []preferenceChange{preferenceSet("max_price_fen", tc.updated)}, "")
			requirePreferenceBudget(t, condition, rows, tc.updated)
			requireMealScope(t, condition, "r1", "")
			if _, found := refs[slice3Dish("r1", tc.excluded)]; found {
				t.Fatalf("the %d-fen budget allowed the next higher variant", tc.updated)
			}
			publishPreferenceDish(t, r, refs, slice3Dish("r1", tc.allowed), tc.updated, "zh-CN")
			state := requirePreferenceChanges(t, r, 1, "max_price_fen")
			requireMealScope(t, state, "r1", "")
		})
	}

	t.Run("NLU13", func(t *testing.T) {
		f := newPreferenceFixture(t)
		r := f.start(t, f.conversation(t), "named-lunch", "沙县小吃午饭，15元以内帮我选一份。")
		found := r.tool("search_restaurants", `{"purpose":"discover","filter":{"q":"沙县小吃"}}`)
		requireSlice3Receipt(t, "resolve the named restaurant", found, "ok", "")
		restaurants := slice3Decode[struct {
			Items []catalog.Reference `json:"items"`
		}](t, found.Data)
		if len(restaurants.Items) != 1 || restaurants.Items[0].RestaurantID != "r1" {
			t.Fatalf("named dish recommendation is not bound to the unique restaurant: %s", found.Data)
		}
		changes := []preferenceChange{
			preferenceSet("restaurant_id", restaurants.Items[0].RestaurantID),
			preferenceSet("max_price_fen", 1500),
			preferenceSet("at", preferenceLunch),
		}
		condition, refs, rows := preferenceSearch(t, r, changes, "")
		requireMealScope(t, condition, "r1", "")
		requirePreferenceBudget(t, condition, rows, 1500)
		publishPreferenceDish(t, r, refs, slice3Dish("r1", "f2"), 1000, "zh-CN")
		requirePreferenceChanges(t, r, 1, "restaurant_id", "max_price_fen", "at")
	})

	t.Run("NLU15", func(t *testing.T) {
		f := newPreferenceFixture(t)
		conversation := f.conversation(t)
		ref := slice3Dish("r1", "f2")
		_, original := seedPreferenceLunch(t, f, conversation, "price-source", "在沙县小吃，午饭预算十二元，推荐一道。",
			1200, "", "r1", ref, 1000)
		price := f.start(t, conversation, "price", "这份现在是15块吗？预算先别变。")
		detail := price.tool("get_dish_details", slice3DetailArgs(t, ref, original.MessageID, "current"))
		requireSlice3Detail(t, "read exact original card's current price", detail, ref, 1000)
		requireSlice3DishResult(t, price.finish("detail", "zh-CN", slice3Select(detail, ref)), "detail", ref, 1000)
		requirePreferenceChanges(t, price, 0)

		r := f.start(t, conversation, "next-meal", "照原来的条件再推荐一份。")
		condition, refs, rows := preferenceSearch(t, r, nil, "")
		requirePreferenceBudget(t, condition, rows, 1200)
		requireMealScope(t, condition, "r1", "")
		publishPreferenceDish(t, r, refs, ref, 1000, "zh-CN")
		requirePreferenceChanges(t, r, 0)
	})

	t.Run("NLU18", func(t *testing.T) {
		f := newPreferenceFixture(t)
		conversation := f.conversation(t)
		first := f.start(t, conversation, "previous-batch", "中午在沙县小吃，15元以内帮我选两份盖饭作候选。")
		changes := []preferenceChange{
			preferenceSet("max_price_fen", 1500),
			preferenceSet("category", "盖饭"),
			preferenceSet("at", preferenceLunch),
			preferenceSet("restaurant_id", "r1"),
		}
		condition, refs, rows := preferenceSearch(t, first, changes, "")
		requirePreferenceBudget(t, condition, rows, 1500)
		prior := first.finish("recommend", "zh-CN", refs[slice3Dish("r1", "f2")], refs[slice3Dish("r1", "f3")])
		if len(prior.Items) != 2 {
			t.Fatalf("expected the two historical choices, got %+v", prior)
		}
		requireSlice3Item(t, prior.Items[0], slice3Dish("r1", "f2"), 1000)
		requireSlice3Item(t, prior.Items[1], slice3Dish("r1", "f3"), 1200)

		r := f.start(t, conversation, "batch", "条件不变，再换一批。")
		condition, refs, rows = preferenceSearch(t, r, []preferenceChange{
			preferenceSet("excluded_food_ids", "previous_recommendations"),
		}, "")
		requireMealScope(t, condition, "r1", "盖饭")
		requirePreferenceBudget(t, condition, rows, 1500)
		if !slices.Equal(condition.ExcludedFoods, []string{"f2", "f3"}) {
			t.Fatalf("the exclusion did not come from both actually displayed foods: %+v", condition)
		}
		for _, row := range rows {
			if row.Ref.FoodID == "f2" || row.Ref.FoodID == "f3" {
				t.Fatalf("batch repeated a displayed food or another size: %+v", row)
			}
		}
		publishPreferenceDish(t, r, refs, slice3Dish("r1", "f4"), 1300, "zh-CN")
		requirePreferenceChanges(t, r, 1, "excluded_food_ids")
	})

	t.Run("NLU19", func(t *testing.T) {
		f := newPreferenceFixture(t)
		conversation := f.conversation(t)
		seedPreferenceLunch(t, f, conversation, "first-rice", "午饭在沙县小吃，15元以内选一份盖饭。",
			1500, "盖饭", "r1", slice3Dish("r1", "f2"), 1000)
		prior := f.start(t, conversation, "establish-exclusion", "换一份，别推荐刚才那道。")
		_, earlier, _ := preferenceSearch(t, prior, []preferenceChange{
			preferenceSet("excluded_food_ids", "previous_recommendations"),
		}, "")
		publishPreferenceDish(t, prior, earlier, slice3Dish("r1", "f3"), 1200, "zh-CN")

		r := f.start(t, conversation, "soft-preference", "别改预算，最好清淡些，按刚才的来。")
		condition, refs, rows := preferenceSearch(t, r, nil, "")
		requireMealScope(t, condition, "r1", "盖饭")
		requirePreferenceBudget(t, condition, rows, 1500)
		if !slices.Equal(condition.ExcludedFoods, []string{"f2"}) {
			t.Fatalf("new soft preference erased the prior exclusion: %+v", condition)
		}
		for _, row := range rows {
			if row.Ref.FoodID == "f2" {
				t.Fatalf("reintroduced the excluded dish: %+v", row)
			}
		}
		published := publishPreferenceDish(t, r, refs, slice3Dish("r1", "f4"), 1300, "zh-CN")
		if strings.Contains(published.Text, "口味清淡") {
			t.Fatalf("claimed a concrete taste absent from the fixture: %s", published.Text)
		}
		requirePreferenceChanges(t, r, 0)
	})

	t.Run("NLU23", func(t *testing.T) {
		f := newPreferenceFixture(t)
		r := f.start(t, f.conversation(t), "true-empty", "帮我找一份沙县小吃5分钱以内的正餐，只看有明确标价的菜。")
		changes := []preferenceChange{preferenceSet("restaurant_id", "r1"), preferenceSet("max_price_fen", 5)}
		empty := r.tool("search_dishes", slice3Encode(t, preferenceDishArgs(changes, "")))
		requireSlice3Receipt(t, "executed exact-scope search", empty, "empty", "")
		data := slice3Decode[preferenceSearchPage](t, empty.Data)
		if data.Total != 0 || len(data.Items) != 0 || data.Conditions.Budget == nil || *data.Conditions.Budget != 5 ||
			data.Conditions.RestaurantID != "r1" || len(empty.Warnings) != 0 {
			t.Fatalf("not a verified empty result for the intended restaurant and budget: %s, %v", empty.Data, empty.Warnings)
		}
		result := r.finish("no_results", "zh-CN", slice3FinishRef{ObservationID: empty.ID})
		if result.Kind != "no_results" || len(result.Items) != 0 || len(result.Alternatives) != 0 {
			t.Fatalf("true empty search fabricated a result: %+v", result)
		}
		requirePreferenceChanges(t, r, 1, "restaurant_id", "max_price_fen")
	})
}

func preferenceDialogue(code, locale string, seq int) map[string]any {
	return map[string]any{
		"kind": "clarify", "locale": locale,
		"dialogue": map[string]any{"code": code, "source_input_seq": seq},
	}
}

func publishPreferenceQuestion(t *testing.T, run *slice3Run, code, locale string, topicWords ...string) {
	t.Helper()
	result := run.publish(slice3Encode(t, preferenceDialogue(code, locale, 1)))
	if result.Kind != "clarify" || len(result.Items) != 0 || len(result.Alternatives) != 0 {
		t.Fatalf("an input clarification published unsupported recommendations: %+v", result)
	}
	if strings.Count(result.Text, "?")+strings.Count(result.Text, "？") != 1 ||
		!slices.ContainsFunc(topicWords, func(word string) bool {
			return strings.Contains(strings.ToLower(result.Text), word)
		}) {
		t.Fatalf("expected one localized question about %s, got %q", code, result.Text)
	}
	requireClarificationUnchangedState(t, run)
	var observations, attempts int
	err := run.fixture.service.runtimeDB.QueryRowContext(t.Context(), `
SELECT (SELECT count(*) FROM v2_catalog_observation WHERE run_id=?),
       (SELECT coalesce(sum(http_attempts),0) FROM v2_model WHERE run_id=?)`, run.id, run.id).
		Scan(&observations, &attempts)
	if err != nil || observations != 0 || attempts != 0 {
		t.Fatalf("dialogue created observation or real provider traffic: observations=%d attempts=%d err=%v", observations, attempts, err)
	}
}

func TestSlice3PreferenceRED(t *testing.T) {
	for _, tc := range []struct {
		id, input, code string
		topicWords      []string
	}{
		{"NLU02", "想吃肉，但不要猪肉。", "ingredients_unverified", []string{"食材", "成分", "猪肉"}},
		{"NLU03", "不要面食，最好有米饭。", "meal_type_unverified", []string{"面食", "米饭", "菜型"}},
		{"NLU08", "想吃点健康的，有什么推荐？", "preference_needs_detail", []string{"偏好", "条件", "口味", "在意"}},
		{"NLU09", "不要辣的，也不要油炸的。", "taste_or_method_unverified", []string{"口味", "辣", "做法", "制法"}},
		{"NLU10", "必须有肉和蔬菜，最好还能有汤。", "ingredients_unverified", []string{"食材", "成分", "肉", "蔬菜"}},
		{"NLU16", preferenceRelativeBudget, "budget_base_missing", []string{"预算"}},
		{"NLU21", "我要清淡的，辣度要确定。", "taste_or_method_unverified", []string{"口味", "辣", "清淡"}},
		{"NLU24", preferenceRelativeBudget, "budget_conflict", []string{"预算", "上限"}},
	} {
		t.Run(tc.id, func(t *testing.T) {
			f := newPreferenceFixture(t)
			conversation := f.conversation(t)
			if tc.id == "NLU24" {
				seedPreferenceLunch(t, f, conversation, "old-budget", "午饭预算19元，在沙县小吃选一份。",
					1900, "", "r1", slice3Dish("r1", "f2"), 1000)
			}
			run := f.start(t, conversation, "clarify", tc.input)
			publishPreferenceQuestion(t, run, tc.code, "zh-CN", tc.topicWords...)
		})
	}

	t.Run("NLU05", func(t *testing.T) {
		f := newPreferenceFixture(t)
		conversation := f.conversation(t)
		seedPreferenceLunch(t, f, conversation, "prior-restaurant", "沙县小吃午饭，15元以内。",
			1500, "", "r1", slice3Dish("r1", "f2"), 1000)

		run := f.start(t, conversation, "exclude-restaurant", "不要刚才那家店。")
		changes := []preferenceChange{
			{Field: "restaurant_id", Op: "clear", Seq: 1},
			preferenceSet("excluded_restaurant_ids", "previous_recommendation_restaurant"),
		}
		condition, refs, rows := preferenceSearch(t, run, changes, "")
		requirePreferenceBudget(t, condition, rows, 1500)
		requireMealScope(t, condition, "", "")
		if condition.Version != 1 || !slices.Equal(condition.ExcludedRestaurants, []string{"r1"}) {
			t.Fatalf("the search did not bind the unique committed restaurant and current revision: %+v", condition)
		}
		for _, row := range rows {
			if row.Ref.RestaurantID == "r1" {
				t.Fatalf("search_dishes returned another dish from the excluded restaurant: %+v", row)
			}
		}

		restaurants := run.tool("search_restaurants", `{"purpose":"recommend","limit":5}`)
		requireSlice3Receipt(t, "restaurant search with the same exclusion", restaurants, "ok", "")
		found := slice3Decode[struct {
			Items      []catalog.Reference  `json:"items"`
			Conditions preferenceConditions `json:"effective_filters"`
		}](t, restaurants.Data)
		if len(found.Items) != 1 || found.Items[0].RestaurantID != "r2" || !reflect.DeepEqual(found.Conditions, condition) {
			t.Fatalf("search_restaurants did not apply the same exclusion and hard state: %s", restaurants.Data)
		}

		// A current fact read may still answer a price question, but its
		// observation must not authorize recommending the excluded shop.
		excluded := slice3Dish("r1", "f2")
		detail := run.tool("get_dish_details", slice3DetailArgs(t, excluded, "", "current"))
		requireSlice3Detail(t, "independent exact detail", detail, excluded, 1000)
		rejected := run.tool("finish", slice3Encode(t, map[string]any{
			"kind": "recommend", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(detail, excluded)},
		}))
		requireSlice3Receipt(t, "finalizer must enforce the restaurant exclusion", rejected, "not_executed", "invalid_observation")
		run.assertNoPublication()

		publishPreferenceDish(t, run, refs, slice3Dish("r2", "f7"), 900, "zh-CN")
		saved := requirePreferenceChanges(t, run, 1, "restaurant_id", "excluded_restaurant_ids")
		requireMealScope(t, saved, "", "")
		if saved.Budget == nil || *saved.Budget != 1500 || !slices.Equal(saved.ExcludedRestaurants, []string{"r1"}) {
			t.Fatalf("unexpected atomic state after replacing the restaurant scope: %+v", saved)
		}
	})

	t.Run("NLU17", func(t *testing.T) {
		f := newPreferenceFixture(t)
		conversation := f.conversation(t)
		seed := f.start(t, conversation, "two-shops", "请推荐两家店各一道菜。")
		_, first, _ := preferenceSearch(t, seed, nil, "r1")
		_, second, _ := preferenceSearch(t, seed, nil, "r2")
		published := seed.finish("recommend", "zh-CN", first[slice3Dish("r1", "f2")], second[slice3Dish("r2", "f7")])
		if len(published.Items) != 2 || published.Items[0].RestaurantID != "r1" || published.Items[1].RestaurantID != "r2" {
			t.Fatalf("the latest committed result must visibly contain both restaurants: %+v", published)
		}

		run := f.start(t, conversation, "ambiguous-restaurant", "别去刚才那家店。")
		args := preferenceDishArgs([]preferenceChange{preferenceSet("excluded_restaurant_ids", "previous_recommendation_restaurant")}, "")
		receipt := run.tool("search_dishes", slice3Encode(t, args))
		if receipt.Status != "not_executed" || receipt.ID != "" || string(receipt.Data) != "{}" {
			t.Fatalf("an ambiguous reference was allowed to change the available evidence: %+v", receipt)
		}
		requirePreferenceChanges(t, run, 0)
		run.assertNoPublication()
		if receipt.Code != "ambiguous_restaurant_reference" {
			t.Errorf("expected precise ambiguous restaurant receipt; actual code=%s", receipt.Code)
		}
		publishPreferenceQuestion(t, run, "previous_restaurant_ambiguous", "zh-CN", "哪家", "餐厅", "哪间")
	})

	t.Run("NLU20", func(t *testing.T) {
		f := newPreferenceFixture(t)
		conversation := f.conversation(t)
		seedPreferenceLunch(t, f, conversation, "previous-r1", "15元以内选一份午饭。",
			1500, "", "", slice3Dish("r1", "f2"), 1000)
		prior, _ := seedPreferenceLunch(t, f, conversation, "previous-r2", "不要上一家店，换一家。",
			1500, "", "", slice3Dish("r2", "f7"), 900)

		// Supply the committed prior exclusion directly in the private fixture
		// so this case observes inheritance independently of NLU05.
		res, err := f.service.runtimeDB.ExecContext(t.Context(), `
UPDATE v2_constraint_state
SET state_json=json_set(state_json, '$.excluded_restaurant_ids',json('["r1"]'))
WHERE run_id=?`, prior.id)
		if err != nil {
			t.Fatal(err)
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			t.Fatalf("failed to prepare the earlier committed constraint row: %d, %v", n, err)
		}
		seeded, _ := preferenceState(t, prior)
		if !slices.Equal(seeded.ExcludedRestaurants, []string{"r1"}) {
			t.Fatalf("prior state does not contain the intended confirmed exclusion: %+v", seeded)
		}
		run := f.start(t, conversation, "next-batch", "换一批，仍然别去我刚才排除的那家店。")
		condition, refs, rows := preferenceSearch(t, run, []preferenceChange{
			preferenceSet("excluded_food_ids", "previous_recommendations"),
		}, "")
		requireMealScope(t, condition, "", "")
		requirePreferenceBudget(t, condition, rows, 1500)
		var leaked []string
		for _, row := range rows {
			if row.Ref.RestaurantID == "r1" || row.Ref.FoodID == "f7" {
				leaked = append(leaked, row.Ref.VariantID)
			}
		}
		if len(leaked) != 0 || !slices.Equal(condition.ExcludedRestaurants, []string{"r1"}) ||
			!slices.Equal(condition.ExcludedFoods, []string{"f2", "f7"}) {
			t.Fatalf("expected inherited r1 exclusion alongside shown food exclusions; filters=%+v unexpected variants=%v",
				condition, leaked)
		}
		publishPreferenceDish(t, run, refs, slice3Dish("r2", "p-other"), 1100, "zh-CN")
		saved := requirePreferenceChanges(t, run, 1, "excluded_food_ids")
		if !slices.Equal(saved.ExcludedRestaurants, []string{"r1"}) {
			t.Fatalf("food-batch update erased the restaurant exclusion: %+v", saved)
		}
	})

	t.Run("EnglishTemplate", func(t *testing.T) {
		f := newPreferenceFixture(t)
		r := f.start(t, f.conversation(t), "english", "Raise my meal budget by two yuan, but keep it below eighteen.")
		publishPreferenceQuestion(t, r, "budget_base_missing", "en", "budget")
	})
}

func TestSlice3PreferenceGuards(t *testing.T) {
	t.Run("dialogue_shape_never_authorizes_publication", func(t *testing.T) {
		f := newPreferenceFixture(t)
		run := f.start(t, f.conversation(t), "invalid-dialogue", "我先想确认一下预算。")
		for _, tc := range []struct {
			name string
			edit func(map[string]any)
		}{
			{"future_input", func(args map[string]any) {
				args["dialogue"] = map[string]any{"code": "budget_base_missing", "source_input_seq": 2}
			}},
			{"missing_input", func(args map[string]any) {
				args["dialogue"] = map[string]any{"code": "budget_base_missing"}
			}},
			{"unknown_code", func(args map[string]any) {
				args["dialogue"] = map[string]any{"code": "announce_a_price", "source_input_seq": 1}
			}},
			{"free_text", func(args map[string]any) {
				args["dialogue"].(map[string]any)["text"] = "未经核验的价格"
			}},
			{"wrong_kind", func(args map[string]any) { args["kind"] = "chat" }},
		} {
			args := preferenceDialogue("budget_base_missing", "zh-CN", 1)
			tc.edit(args)
			rejected := run.tool("finish", slice3Encode(t, args))
			requireSlice3Receipt(t, tc.name, rejected, "not_executed", "invalid_arguments")
			run.assertNoPublication()
		}
		requirePreferenceChanges(t, run, 0)
		run.finish("chat", "zh-CN")
	})

	t.Run("existing_issue_requires_evidence_and_remains_exclusive", func(t *testing.T) {
		f := newPreferenceFixture(t)
		run := f.start(t, f.conversation(t), "price-evidence", "未标价试验菜有15元以内的明确售价吗？")
		gap := run.tool("search_dishes", `{"purpose":"discover","filter":{"q":"未标价试验菜","max_price_fen":1500}}`)
		requireSlice3Receipt(t, "executed price query without listed evidence", gap, "insufficient_evidence", "")
		if !slices.Contains(gap.Warnings, "price_unknown") {
			t.Fatalf("incorrect price evidence warnings: %+v", gap.Warnings)
		}
		rejected := run.tool("finish", slice3Encode(t, map[string]any{
			"kind": "no_results", "locale": "zh-CN", "refs": []slice3FinishRef{{ObservationID: gap.ID}},
		}))
		requireSlice3Receipt(t, "evidence gap cannot prove an empty search", rejected, "not_executed", "invalid_observation")
		run.assertNoPublication()

		issue := map[string]string{"code": "price_unknown", "obs_id": gap.ID}
		both := preferenceDialogue("budget_base_missing", "zh-CN", 1)
		both["issue"] = issue
		rejected = run.tool("finish", slice3Encode(t, both))
		requireSlice3Receipt(t, "issue plus input clarification", rejected, "not_executed", "invalid_arguments")
		run.assertNoPublication()

		valid := run.publish(slice3Encode(t, map[string]any{"kind": "clarify", "locale": "zh-CN", "issue": issue}))
		if valid.Kind != "clarify" || len(valid.Items) != 0 || len(valid.Alternatives) != 0 ||
			!strings.Contains(valid.Text, "价格") {
			t.Fatalf("incorrect existing clarification: %+v", valid)
		}
		requirePreferenceChanges(t, run, 0)
	})

	t.Run("fact_observation_cannot_override_budget", func(t *testing.T) {
		f := newPreferenceFixture(t)
		run := f.start(t, f.conversation(t), "over-bound", "在沙县小吃，15元以内帮我选。")
		condition, refs, rows := preferenceSearch(t, run, []preferenceChange{
			preferenceSet("restaurant_id", "r1"), preferenceSet("max_price_fen", 1500),
		}, "")
		requirePreferenceBudget(t, condition, rows, 1500)
		over := slice3Dish("r1", "f6")
		detail := run.tool("get_dish_details", slice3DetailArgs(t, over, "", "current"))
		requireSlice3Detail(t, "genuine current fact outside budget", detail, over, 1501)
		bad := run.tool("finish", slice3Encode(t, map[string]any{
			"kind": "recommend", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(detail, over)},
		}))
		requireSlice3Receipt(t, "finalizer rechecks the confirmed 15-yuan limit", bad, "not_executed", "invalid_observation")
		run.assertNoPublication()
		publishPreferenceDish(t, run, refs, slice3Dish("r1", "f1"), 1500, "zh-CN")
		requirePreferenceChanges(t, run, 1, "restaurant_id", "max_price_fen")
	})

	t.Run("exclusion_needs_an_authorized_source", func(t *testing.T) {
		f := newPreferenceFixture(t)
		seedPreferenceLunch(t, f, f.conversation(t), "shown-elsewhere", "沙县小吃午饭，15元以内。",
			1500, "", "r1", slice3Dish("r1", "f2"), 1000)
		run := f.start(t, f.conversation(t), "foreign-source", "不要刚才那家店。")
		reject := run.tool("search_dishes", slice3Encode(t, preferenceDishArgs([]preferenceChange{
			preferenceSet("excluded_restaurant_ids", "previous_recommendation_restaurant"),
		}, "")))
		if reject.Code != "invalid_arguments" && reject.Code != "ambiguous_restaurant_reference" {
			t.Fatalf("foreign or unavailable history was not rejected: %+v", reject)
		}
		requireSlice3Receipt(t, "no previous recommendation in this conversation", reject, "not_executed", reject.Code)
		forged := run.tool("search_restaurants", slice3Encode(t, map[string]any{
			"purpose": "recommend", "changes": []preferenceChange{preferenceSet("excluded_restaurant_ids", []string{"r1"})},
		}))
		requireSlice3Receipt(t, "model-supplied restaurant IDs", forged, "not_executed", "invalid_arguments")
		requirePreferenceChanges(t, run, 0)
		run.assertNoPublication()
		run.finish("chat", "zh-CN")
	})

	t.Run("exclusion_does_not_reuse_a_previous_catalog", func(t *testing.T) {
		dir := t.TempDir()
		runtimePath := filepath.Join(dir, "runtime.sqlite")
		beforePath := filepath.Join(dir, "before.sqlite")
		var conversation string
		if !t.Run("publish_under_previous_catalog", func(t *testing.T) {
			original := openSlice3HistoryFixture(t, runtimePath, beforePath, preferenceMenuSetup)
			conversation = original.conversation(t)
			seedPreferenceLunch(t, original, conversation, "other-catalog", "沙县小吃午饭，15元以内。",
				1500, "", "r1", slice3Dish("r1", "f2"), 1000)
		}) {
			t.FailNow()
		}
		afterPath := filepath.Join(dir, "after.sqlite")
		current := openSlice3HistoryFixture(t, runtimePath, afterPath, preferenceMenuSetup+
			"UPDATE food SET name='另一目录里的土豆盖饭' WHERE id='f2';")
		if bootstrapSHA(t, beforePath) == bootstrapSHA(t, afterPath) {
			t.Fatal("the two catalog fixtures must differ")
		}
		run := current.start(t, conversation, "old-digest", "不要刚才那家店。")
		result := run.tool("search_dishes", slice3Encode(t, preferenceDishArgs([]preferenceChange{
			preferenceSet("excluded_restaurant_ids", "previous_recommendation_restaurant"),
		}, "")))
		if result.Code != "invalid_arguments" && result.Code != "ambiguous_restaurant_reference" {
			t.Fatalf("previous catalog authorized a current exclusion: %+v", result)
		}
		requireSlice3Receipt(t, "prior digest cannot authorize a current exclusion", result, "not_executed", result.Code)
		requirePreferenceChanges(t, run, 0)
		run.assertNoPublication()
		run.finish("chat", "zh-CN")
	})
}
