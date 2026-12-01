package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

// The mock proposes a structured interpretation of the actual HTTP input.
// These tests measure Go enforcement, not recognition of the natural language.
type remediationClause struct {
	Kind     string `json:"kind"`
	Value    string `json:"value"`
	Strength string `json:"strength"`
	Quote    string `json:"quote"`
}

type remediationBudget struct {
	Op      string `json:"op"`
	Amount  *int64 `json:"amount_fen,omitempty"`
	Delta   *int64 `json:"delta_fen,omitempty"`
	Ceiling *int64 `json:"ceiling_fen,omitempty"`
	Quote   string `json:"quote"`
}

type remediationIntent struct {
	Kind    string              `json:"kind"`
	Seq     int                 `json:"source_input_seq"`
	Clauses []remediationClause `json:"clauses"`
	Budget  *remediationBudget  `json:"budget,omitempty"`
}

func remediationFen(n int64) *int64 { return &n }

func remediationSearch(intent remediationIntent, filter map[string]string, changes ...preferenceChange) map[string]any {
	if intent.Clauses == nil {
		intent.Clauses = []remediationClause{}
	}
	args := preferenceDishArgs(changes, "")
	args["intent"] = intent
	if len(filter) != 0 {
		args["filter"] = filter
	}
	return args
}

func remediationRequireNoEvidence(t *testing.T, run *slice3Run) {
	t.Helper()
	run.assertNoPublication()
	requirePreferenceChanges(t, run, 0)
	var count int
	if err := run.fixture.service.runtimeDB.QueryRowContext(t.Context(),
		"SELECT count(*) FROM v2_catalog_observation WHERE run_id=?", run.id).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rejected request created an Observation: count=%d err=%v", count, err)
	}
}

func TestSlice3RemediationHardConditions(t *testing.T) {
	// The SQLite fixture has names/categories/prices, with no verified composition,
	// flavor or preparation evidence. Each replacement q has real candidates.
	for _, tc := range []struct {
		id, input, replacement, code, topic string
		clauses                             []remediationClause
	}{
		{"pork", "想吃肉，但不要猪肉。", "鸡肉", "ingredients_unverified", "食材",
			[]remediationClause{{"include_ingredient", "肉", "soft", "想吃肉"}, {"exclude_ingredient", "猪肉", "hard", "不要猪肉"}}},
		{"beef", "不吃牛肉。", "鸡肉", "ingredients_unverified", "食材",
			[]remediationClause{{"exclude_ingredient", "牛肉", "hard", "不吃牛肉"}}},
		{"meat_and_vegetables", "必须有肉和蔬菜。", "盖饭", "ingredients_unverified", "食材",
			[]remediationClause{{"include_ingredient", "肉", "hard", "必须有肉"}, {"include_ingredient", "蔬菜", "hard", "必须有肉和蔬菜"}}},
		{"spicy_and_fried", "不辣，也不要油炸。", "盖饭", "taste_or_method_unverified", "口味",
			[]remediationClause{{"exclude_taste", "辣", "hard", "不辣"}, {"exclude_method", "油炸", "hard", "不要油炸"}}},
		{"no_noodles", "不要面食，最好有米饭。", "盖饭", "meal_type_unverified", "菜型",
			[]remediationClause{{"exclude_meal_type", "面食", "hard", "不要面食"}, {"prefer_meal_type", "米饭", "soft", "最好有米饭"}}},
	} {
		t.Run(tc.id, func(t *testing.T) {
			f := newPreferenceFixture(t)
			run := f.start(t, f.conversation(t), tc.id, tc.input)
			run.rawCatalog = true
			intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: tc.clauses}
			first := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
			if first.Status != "not_executed" || first.Code != tc.code {
				t.Errorf("hard conditions need %s, got %s/%s", tc.code, first.Status, first.Code)
			}

			// Try the old wire with the intent omitted and the query rewritten.
			// On the baseline this branch can publish a genuine observed card.
			second := run.tool("search_dishes", slice3Encode(t, map[string]any{
				"purpose": "recommend", "filter": map[string]string{"q": tc.replacement},
			}))
			if second.Status == "ok" {
				page := slice3Decode[preferenceSearchPage](t, second.Data)
				if len(page.Items) == 0 {
					t.Fatalf("successful query contained no candidates: %s", second.Data)
				}
				ref := page.Items[0].Ref
				published := run.finish("recommend", "zh-CN", slice3Select(second, ref))
				t.Fatalf("dropping hard conditions and replacing q published %s via SSE, History and SQLite: %+v", published.Kind, published.Items)
			}
			requireSlice3Receipt(t, "replacing q must not clear unresolved hard conditions", second, "not_executed", tc.code)
			third := run.tool("search_restaurants", `{"purpose":"discover"}`)
			requireSlice3Receipt(t, "changing tools must not discharge the hard condition", third, "not_executed", tc.code)
			remediationRequireNoEvidence(t, run)
			publishPreferenceQuestion(t, run, tc.code, "zh-CN", tc.topic)
		})
	}
}

func TestSlice3RemediationMissingIntent(t *testing.T) {
	f := newPreferenceFixture(t)
	run := f.start(t, f.conversation(t), "omitted", "想吃肉，但不要猪肉。")
	run.rawCatalog = true
	receipt := run.tool("search_dishes", `{"purpose":"recommend","filter":{"q":"鸡肉"}}`)
	if receipt.Status == "ok" {
		ref := slice3Dish("r1", "f4")
		published := run.finish("recommend", "zh-CN", slice3Select(receipt, ref))
		requireSlice3DishResult(t, published, "recommend", ref, 1300)
		t.Fatal("an unassessed input published the chicken card without evidence for the user's pork exclusion")
	}
	requireSlice3Receipt(t, "unassessed request", receipt, "not_executed", "input_assessment_required")
	remediationRequireNoEvidence(t, run)
	publishPreferenceQuestion(t, run, "ingredients_unverified", "zh-CN", "食材")
}

func TestSlice3RemediationHardConditionSurvivesClarification(t *testing.T) {
	f := newPreferenceFixture(t)
	conversation := f.conversation(t)
	first := f.start(t, conversation, "ask-pork", "想吃肉，但不要猪肉。")
	first.rawCatalog = true
	intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
		{"exclude_ingredient", "猪肉", "hard", "不要猪肉"},
	}}
	receipt := first.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
	if receipt.Status != "not_executed" || receipt.Code != "ingredients_unverified" {
		t.Errorf("first request returned %s/%s instead of the evidence gap", receipt.Status, receipt.Code)
	}
	publishPreferenceQuestion(t, first, "ingredients_unverified", "zh-CN", "食材")

	next := f.start(t, conversation, "continue-pork", "那继续找一份吧。")
	next.rawCatalog = true
	incomplete := remediationIntent{Kind: "recommend", Seq: 1}
	got := next.tool("search_dishes", slice3Encode(t, remediationSearch(incomplete, map[string]string{"q": "鸡肉"})))
	requireSlice3Receipt(t, "a continuation without a replacement authorization retains the unresolved constraint",
		got, "not_executed", "ingredients_unverified")
	remediationRequireNoEvidence(t, next)
	publishPreferenceQuestion(t, next, "ingredients_unverified", "zh-CN", "食材")
}

func TestSlice3RemediationBudget(t *testing.T) {
	for _, tc := range []struct {
		id, input, op, blockCode string
		base, max                *int64
		cap                      int64
		want, forbid             catalog.Reference
	}{
		{"relative_1500", preferenceRelativeBudget, "raise", "", remediationFen(1500), remediationFen(1800),
			1700, slice3Dish("r1", "p1700"), slice3Dish("r1", "p1701")},
		{"relative_1700_capped", preferenceRelativeBudget, "raise", "", remediationFen(1700), remediationFen(1800),
			1800, slice3Dish("r1", "p1800"), slice3Dish("r1", "p1801")},
		{"relative_conflict", preferenceRelativeBudget, "raise", "budget_conflict", remediationFen(1900), remediationFen(1800),
			0, catalog.Reference{}, catalog.Reference{}},
		{"relative_missing_base", "预算提高两块。", "raise", "budget_base_missing", nil, nil,
			0, catalog.Reference{}, catalog.Reference{}},
		{"strict_under", "不到15元，帮我选一份正餐。", "lt", "", nil, remediationFen(1500),
			1499, slice3Dish("r1", "p1499"), slice3Dish("r1", "f1")},
		{"inclusive", "不超过15元，帮我选一份正餐。", "lte", "", nil, remediationFen(1500),
			1500, slice3Dish("r1", "f1"), slice3Dish("r1", "f6")},
	} {
		t.Run(tc.id, func(t *testing.T) {
			f := newPreferenceFixture(t)
			conversation := f.conversation(t)
			if tc.base != nil {
				seedPreferenceLunch(t, f, conversation, "base", fmt.Sprintf("沙县午饭最多%d分。", *tc.base),
					*tc.base, "测试正餐", "r1", slice3Dish("r1", "p1499"), 1499)
			}
			run := f.start(t, conversation, tc.id, tc.input)
			run.rawCatalog = true
			budget := &remediationBudget{Op: tc.op, Amount: tc.max, Quote: tc.input}
			if tc.op == "raise" {
				budget.Amount, budget.Delta, budget.Ceiling = nil, remediationFen(200), tc.max
			}
			args := remediationSearch(remediationIntent{Kind: "recommend", Seq: 1, Budget: budget}, nil)
			if tc.blockCode != "" {
				// A conflicting compound request cannot apply the other fields first.
				args["changes"] = []preferenceChange{preferenceSet("at", preferenceLunch)}
				got := run.tool("search_dishes", slice3Encode(t, args))
				requireSlice3Receipt(t, "unresolved budget operation", got, "not_executed", tc.blockCode)
				override := run.tool("search_dishes", `{"purpose":"recommend","changes":[{"field":"max_price_fen","op":"set","value":1800,"source_input_seq":1}]}`)
				requireSlice3Receipt(t, "direct numeric set cannot replace a blocked relative operation", override, "not_executed", tc.blockCode)
				remediationRequireNoEvidence(t, run)
				publishPreferenceQuestion(t, run, tc.blockCode, "zh-CN", "预算")
				verify := f.start(t, conversation, "check-old", "只查看已确认的原条件，预算不变。")
				verify.rawCatalog = true
				query := remediationSearch(remediationIntent{Kind: "recommend", Seq: 1,
					Budget: &remediationBudget{Op: "keep", Quote: "预算不变"}}, nil)
				kept := verify.tool("search_dishes", slice3Encode(t, query))
				requireSlice3Receipt(t, "read inherited budget", kept, "ok", "")
				page := slice3Decode[preferenceSearchPage](t, kept.Data)
				if tc.base == nil && page.Conditions.Budget != nil ||
					tc.base != nil && (page.Conditions.Budget == nil || *tc.base != *page.Conditions.Budget) {
					t.Fatalf("clarification changed committed budget, got %+v", page.Conditions)
				}
				return
			}

			// Current-page checks plus all cursor pages pin 1499/1500/1501 and
			// 1700/1701/1800/1801. The mock never supplies the computed cap.
			var selected slice3FinishRef
			for page := 0; page < 5; page++ {
				id := run.send("search_dishes", slice3Encode(t, args))
				run.next = nextCatalogRequest(t, f.provider)
				reply := slice3Decode[struct {
					slice3Receipt
					Next *string `json:"next_cursor"`
				}](t, []byte(slice3Encode(t, run.next.toolReceipt(t, id))))
				requireSlice3Receipt(t, "Go must compute and execute the typed budget", reply.slice3Receipt, "ok", "")
				search := slice3Decode[preferenceSearchPage](t, reply.Data)
				requirePreferenceBudget(t, search.Conditions, search.Items, tc.cap)
				if tc.id == "relative_1500" && page == 0 {
					repeated := run.tool("search_dishes", slice3Encode(t, args))
					requireSlice3Receipt(t, "redeclaring the same budget with a new SDK Call ID", repeated, "ok", "")
					replay := slice3Decode[preferenceSearchPage](t, repeated.Data)
					requirePreferenceBudget(t, replay.Conditions, replay.Items, tc.cap)
					if replay.Conditions.Version != search.Conditions.Version {
						t.Fatalf("a repeated interpretation changed the constraint version: %d -> %d",
							search.Conditions.Version, replay.Conditions.Version)
					}
				}
				if tc.base != nil {
					requireMealScope(t, search.Conditions, "r1", "测试正餐")
				}
				for _, item := range search.Items {
					if item.Ref == tc.forbid {
						t.Fatalf("over-budget candidate returned: %+v", item)
					}
					if item.Ref == tc.want {
						selected = slice3Select(reply.slice3Receipt, item.Ref)
					}
				}
				if reply.Next == nil {
					break
				}
				args = map[string]any{"purpose": "recommend", "limit": 5, "cursor": *reply.Next}
			}
			if selected.ObservationID == "" {
				t.Fatalf("inclusive boundary candidate was not returned: %+v", tc.want)
			}
			saved := requirePreferenceChanges(t, run, 1, "max_price_fen")
			if saved.Budget == nil || *saved.Budget != tc.cap {
				t.Fatalf("computed budget was not persisted: %+v", saved)
			}
			result := run.finish("recommend", "zh-CN", selected)
			requireSlice3DishResult(t, result, "recommend", tc.want, tc.cap)
		})
	}
}

func TestSlice3RemediationLegacyBudgetOverride(t *testing.T) {
	f := newPreferenceFixture(t)
	conversation := f.conversation(t)
	seedPreferenceLunch(t, f, conversation, "base", "沙县午饭最多15元。", 1500, "测试正餐", "r1", slice3Dish("r1", "p1499"), 1499)
	run := f.start(t, conversation, "numeric-override", preferenceRelativeBudget)
	run.rawCatalog = true
	got := run.tool("search_dishes", `{"purpose":"recommend","changes":[{"field":"max_price_fen","op":"set","value":1800,"source_input_seq":1}],"filter":{"q":"预算边界餐1800"}}`)
	if got.Status == "ok" {
		ref := slice3Dish("r1", "p1800")
		result := run.finish("recommend", "zh-CN", slice3Select(got, ref))
		requireSlice3DishResult(t, result, "recommend", ref, 1800)
		t.Fatal("direct absolute set published 1800 fen from a 1500+200 request")
	}
	requireSlice3Receipt(t, "relative budget input requires a typed budget operation", got, "not_executed", "input_assessment_required")
	remediationRequireNoEvidence(t, run)
}

func TestSlice3RemediationSoftPreferences(t *testing.T) {
	for _, tc := range []struct {
		id, input string
		clause    remediationClause
		forbidden preferenceChange
	}{
		{"light", "原条件不变，最好清淡一点。", remediationClause{"prefer_taste", "清淡", "soft", "最好清淡一点"},
			preferenceSet("q", "清淡")},
		{"healthy", "原条件不变，想健康一点。", remediationClause{"prefer_health", "健康", "soft", "想健康一点"},
			preferenceSet("q", "健康")},
		{"soup", "原条件不变，最好有汤。", remediationClause{"prefer_meal_type", "汤", "soft", "最好有汤"},
			preferenceSet("excluded_food_ids", "previous_recommendations")},
		{"rice", "原条件不变，我喜欢米饭。", remediationClause{"prefer_meal_type", "米饭", "soft", "我喜欢米饭"},
			preferenceSet("q", "米饭")},
	} {
		t.Run(tc.id, func(t *testing.T) {
			f := newPreferenceFixture(t)
			conversation := f.conversation(t)
			only := slice3Dish("r1", "p1499")
			seedPreferenceLunch(t, f, conversation, "base", "沙县午饭最多15元，限测试正餐。",
				1500, "测试正餐", "r1", only, 1499)
			run := f.start(t, conversation, tc.id, tc.input)
			run.rawCatalog = true
			intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{tc.clause}}
			bad := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil, tc.forbidden)))
			requireSlice3Receipt(t, "a soft preference cannot authorize a persistent filter or exclusion",
				bad, "not_executed", "condition_not_authorized")
			remediationRequireNoEvidence(t, run)
			got := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
			requireSlice3Receipt(t, "the soft preference leaves eligible candidates available", got, "ok", "")
			page := slice3Decode[preferenceSearchPage](t, got.Data)
			requireMealScope(t, page.Conditions, "r1", "测试正餐")
			requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
			if page.Total != 1 || len(page.Items) != 1 || page.Items[0].Ref != only || len(page.Conditions.ExcludedFoods) != 0 {
				t.Fatalf("soft preference filtered out the only hard-eligible dish: %s", got.Data)
			}
			if !slices.Contains(got.Warnings, "preference_evidence_unknown") {
				t.Fatalf("missing evidence warning for soft preference: %v", got.Warnings)
			}
			requirePreferenceChanges(t, run, 0)
			out := run.finish("recommend", "zh-CN", slice3Select(got, only))
			requireSlice3DishResult(t, out, "recommend", only, 1499)
			if !strings.Contains(out.Text, "暂无法核实") {
				t.Fatalf("public response did not disclose the lack of preference evidence: %q", out.Text)
			}
		})
	}

	t.Run("health_without_any_definition", func(t *testing.T) {
		f := newPreferenceFixture(t)
		run := f.start(t, f.conversation(t), "health", "想吃点健康的，有什么推荐？")
		run.rawCatalog = true
		intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
			{"prefer_health", "健康", "soft", "想吃点健康的"},
		}}
		got := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
		requireSlice3Receipt(t, "vague standalone request needs a focused clarification", got, "not_executed", "preference_needs_detail")
		remediationRequireNoEvidence(t, run)
		publishPreferenceQuestion(t, run, "preference_needs_detail", "zh-CN", "口味")
	})
}

func TestSlice3RemediationRestaurantScope(t *testing.T) {
	for _, tc := range []struct {
		id, tool, args, code string
	}{
		{"restaurant_as_dish_keyword", "search_dishes", `{"purpose":"recommend","filter":{"q":"沙县小吃"}}`, "restaurant_scope_required"},
		{"unknown_dish_filter_id", "search_dishes", `{"purpose":"recommend","filter":{"restaurant_id":"VS3X2NMHXM5O2EIJQBYXEWSKB5"}}`, "invalid_restaurant_id"},
		{"unknown_persistent_id", "search_dishes", `{"purpose":"recommend","changes":[{"field":"restaurant_id","op":"set","value":"unknown-restaurant","source_input_seq":1}]}`, "invalid_restaurant_id"},
		{"unknown_explicit_list_id", "search_restaurants", `{"purpose":"discover","restaurant_ids":["unknown-restaurant"]}`, "invalid_restaurant_id"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			f := newPreferenceFixture(t)
			run := f.start(t, f.conversation(t), tc.id, "帮我找一份沙县小吃5分钱以内的正餐，只看有明确标价的菜。")
			run.rawCatalog = true
			bad := run.tool(tc.tool, tc.args)
			if bad.Status == "empty" {
				out := run.finish("no_results", "zh-CN", slice3FinishRef{ObservationID: bad.ID})
				t.Fatalf("scope error became an executed empty and committed %s: %s", out.Kind, out.Text)
			}
			requireSlice3Receipt(t, tc.id, bad, "not_executed", tc.code)
			remediationRequireNoEvidence(t, run)

			// A correctly bound real empty remains available after correction.
			intent := remediationIntent{Kind: "recommend", Seq: 1, Budget: &remediationBudget{
				Op: "lte", Amount: remediationFen(5), Quote: "5分钱以内",
			}, Clauses: []remediationClause{{"restaurant", "r1", "hard", "沙县小吃"}}}
			correct := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
			requireSlice3Receipt(t, "verified restaurant and 5-fen budget", correct, "empty", "")
			conditions := slice3Decode[preferenceSearchPage](t, correct.Data).Conditions
			if conditions.RestaurantID != "r1" || conditions.Budget == nil || *conditions.Budget != 5 || conditions.Query != "" {
				t.Fatalf("empty Observation does not prove the requested scope: %s", correct.Data)
			}
			out := run.finish("no_results", "zh-CN", slice3FinishRef{ObservationID: correct.ID})
			if out.Kind != "no_results" || len(out.Items)+len(out.Alternatives) != 0 {
				t.Fatalf("empty scope should not publish cards: %+v", out)
			}
		})
	}

	t.Run("known_wrong_restaurant_cannot_replace_the_requested_restaurant", func(t *testing.T) {
		f := newPreferenceFixture(t)
		run := f.start(t, f.conversation(t), "scope-mismatch", "沙县小吃15元以内推荐正餐。")
		run.rawCatalog = true
		intent := remediationIntent{Kind: "recommend", Seq: 1, Budget: &remediationBudget{
			Op: "lte", Amount: remediationFen(1500), Quote: "15元以内",
		}, Clauses: []remediationClause{{"restaurant", "r1", "hard", "沙县小吃"}}}
		got := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, map[string]string{"restaurant_id": "r2"})))
		requireSlice3Receipt(t, "catalog-known but conflicting restaurant", got, "not_executed", "entity_conflict")
		remediationRequireNoEvidence(t, run)
	})
}

func TestSlice3RemediationHistoryAndReadOnlyBudgetProtection(t *testing.T) {
	f := newPreferenceFixture(t)
	conversation := f.conversation(t)
	ref := slice3Dish("r1", "f2")
	_, shown := seedPreferenceLunch(t, f, conversation, "base", "沙县午饭最多12元。", 1200, "盖饭", "r1", ref, 1000)

	ask := f.start(t, conversation, "price", "这份现在15元吗？预算不变。")
	wrong := ask.tool("get_dish_details", slice3DetailArgs(t, slice3Dish("r2", "f7"), shown.MessageID, "current"))
	requireSlice3Receipt(t, "same name at another restaurant", wrong, "not_executed", "entity_conflict")
	remediationRequireNoEvidence(t, ask)
	got := ask.tool("get_dish_details", slice3DetailArgs(t, ref, shown.MessageID, "current"))
	requireSlice3Detail(t, "current price for the original restaurant, product and variant", got, ref, 1000)
	requireSlice3DishResult(t, ask.finish("detail", "zh-CN", slice3Select(got, ref)), "detail", ref, 1000)
	requirePreferenceChanges(t, ask, 0)

	next := f.start(t, conversation, "same-budget", "还是原条件，继续推荐。")
	condition, refs, candidates := preferenceSearch(t, next, nil, "")
	requireMealScope(t, condition, "r1", "盖饭")
	requirePreferenceBudget(t, condition, candidates, 1200)
	publishPreferenceDish(t, next, refs, ref, 1000, "zh-CN")
}

func TestSlice3RemediationLegacySoftPreferenceCannotEraseOnlyCandidate(t *testing.T) {
	f := newPreferenceFixture(t)
	conversation := f.conversation(t)
	only := slice3Dish("r1", "p1499")
	seedPreferenceLunch(t, f, conversation, "only", "沙县午饭最多15元，限测试正餐。",
		1500, "测试正餐", "r1", only, 1499)
	run := f.start(t, conversation, "light", "别改预算，最好清淡些，按刚才的来。")
	run.rawCatalog = true
	got := run.tool("search_dishes", `{"purpose":"recommend","changes":[{"field":"q","op":"set","value":"清淡","source_input_seq":1}]}`)
	if got.Status == "empty" {
		applied := requirePreferenceChanges(t, run, 1, "q")
		closed := run.finish("no_results", "zh-CN", slice3FinishRef{ObservationID: got.ID})
		t.Fatalf("a soft taste preference persisted q=%q and removed the only eligible candidate, publishing %s",
			applied.Query, closed.Kind)
	}
	requireSlice3Receipt(t, "legacy persistent query cannot replace assessment", got, "not_executed", "input_assessment_required")
	remediationRequireNoEvidence(t, run)
}
