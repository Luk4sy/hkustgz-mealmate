package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

const slice3SetBudget = `{"purpose":"recommend","limit":5,"changes":[
  {"field":"max_price_fen","op":"set","value":1500,"source_input_seq":1},
  {"field":"restaurant_id","op":"set","value":"r1","source_input_seq":1}
]}`
const slice3Inherit = `{"purpose":"recommend","limit":5}`

type slice3SearchData struct {
	Items []struct {
		Ref      catalog.Reference `json:"ref"`
		PriceFen *int64            `json:"price_fen"`
	} `json:"items"`
	Filters struct {
		RestaurantID string `json:"restaurant_id"`
		Category     string `json:"category"`
		Budget       *int64 `json:"max_price_fen"`
	} `json:"effective_filters"`
}

func slice3Dish(restaurant, food string) catalog.Reference {
	return catalog.Reference{RestaurantID: restaurant, FoodID: food, VariantID: food + ":base"}
}

func requireSlice3Candidates(t *testing.T, got slice3Receipt, category string, wantFoodIDs ...string) {
	t.Helper()
	requireSlice3Receipt(t, "search_dishes", got, "ok", "")
	data := slice3Decode[slice3SearchData](t, got.Data)
	if data.Filters.RestaurantID != "r1" || data.Filters.Category != category ||
		data.Filters.Budget == nil || *data.Filters.Budget != 1500 {
		t.Fatalf("expected original restaurant and 1500-fen budget with category %q, got %s", category, got.Data)
	}
	var ids []string
	for _, item := range data.Items {
		if item.Ref != slice3Dish("r1", item.Ref.FoodID) || item.PriceFen == nil || *item.PriceFen > 1500 {
			t.Fatalf("candidate escaped restaurant, variant or budget: %+v", item)
		}
		ids = append(ids, item.Ref.FoodID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, wantFoodIDs) {
		t.Fatalf("candidate food IDs = %v, want %v", ids, wantFoodIDs)
	}
}

func requireSlice3DishResult(t *testing.T, got slice3Published, kind string, ref catalog.Reference, price int64) {
	t.Helper()
	if got.Kind != kind || len(got.Items) != 1 || len(got.Alternatives) != 0 {
		t.Fatalf("expected one %s dish, got %+v", kind, got)
	}
	requireSlice3Item(t, got.Items[0], ref, price)
}

func requireSlice3Item(t *testing.T, item slice3Item, ref catalog.Reference, price int64) {
	t.Helper()
	if item.Reference != ref || item.PriceFen == nil || *item.PriceFen != price {
		t.Fatalf("expected %v with %d fen, got %+v", ref, price, item)
	}
}

func slice3DetailArgs(t *testing.T, ref catalog.Reference, sourceMessageID, asOf string) string {
	t.Helper()
	return slice3Encode(t, map[string]any{"as_of": asOf, "variants": "original", "ref": struct {
		catalog.Reference
		SourceMessageID string `json:"source_message_id,omitempty"`
	}{ref, sourceMessageID}})
}

func requireSlice3Detail(t *testing.T, operation string, receipt slice3Receipt, ref catalog.Reference, price int64) {
	t.Helper()
	requireSlice3Receipt(t, operation, receipt, "ok", "")
	data := slice3Decode[struct {
		Ref      catalog.Reference `json:"ref"`
		Variants []struct {
			VariantID string `json:"variant_id"`
			PriceFen  *int64 `json:"price_fen"`
		} `json:"variants"`
	}](t, receipt.Data)
	if data.Ref != ref || len(data.Variants) != 1 || data.Variants[0].VariantID != ref.VariantID ||
		data.Variants[0].PriceFen == nil || *data.Variants[0].PriceFen != price {
		t.Fatalf("%s: wrong verified variant or price: %s", operation, receipt.Data)
	}
}

// These inputs exercise acceptance and equivalent execution of one structured
// decision. The controlled provider does not grade linguistic understanding.
func TestSlice3EquivalentChineseRequests(t *testing.T) {
	requests := []string{
		"在沙县帮我选一道正餐，十五元以内。",
		"去沙县吃，正餐最多花15块，帮我挑一样。",
		"帮我找一份沙县的正餐，预算不超过十五块钱。",
		"想吃沙县的一道正餐，给我选个15元以内的。",
		"十五元封顶，给我推荐一份沙县的正餐。",
		"我这顿想在沙县吃，控制在15块以内，推荐一道正餐吧。",
	}
	for i, text := range requests {
		t.Run(fmt.Sprintf("expression_%d", i+1), func(t *testing.T) {
			f := newSlice3Fixture(t)
			r := f.start(t, f.conversation(t), "equivalent", text)
			got := r.tool("search_dishes", slice3SetBudget)
			requireSlice3Candidates(t, got, "", "f1", "f2", "f3", "f4", "f5")
			ref := slice3Dish("r1", "f1")
			requireSlice3DishResult(t, r.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1500)
		})
	}
}

func TestSlice3BudgetRiceAndAnotherBatch(t *testing.T) {
	f := newSlice3Fixture(t)
	c := f.conversation(t)
	first := f.start(t, c, "budget", "在沙县这顿预算15元以内，帮我选一道。")
	menu := first.tool("search_dishes", slice3SetBudget)
	requireSlice3Candidates(t, menu, "", "f1", "f2", "f3", "f4", "f5")
	noodles := slice3Dish("r1", "f1")
	requireSlice3DishResult(t, first.finish("recommend", "zh-CN", slice3Select(menu, noodles)), "recommend", noodles, 1500)

	second := f.start(t, c, "rice", "不想吃面了，换成米饭。")
	rice := second.tool("search_dishes", `{"purpose":"recommend","limit":5,"changes":[
	  {"field":"category","op":"set","value":"盖饭","source_input_seq":1}
	]}`)
	requireSlice3Candidates(t, rice, "盖饭", "f2", "f3", "f4", "f5")
	potato := slice3Dish("r1", "f2")
	requireSlice3DishResult(t, second.finish("recommend", "zh-CN", slice3Select(rice, potato)), "recommend", potato, 1000)

	third := f.start(t, c, "another", "换一批，别推荐之前那两道。")
	batch := third.tool("search_dishes", `{"purpose":"recommend","limit":5,"changes":[
	  {"field":"excluded_food_ids","op":"set","value":"previous_recommendations","source_input_seq":1}
	]}`)
	requireSlice3Candidates(t, batch, "盖饭", "f3", "f4", "f5")
	fresh := slice3Dish("r1", "f3")
	requireSlice3DishResult(t, third.finish("recommend", "zh-CN", slice3Select(batch, fresh)), "recommend", fresh, 1200)
}

func TestSlice3PriceQuestionDoesNotChangeBudget(t *testing.T) {
	f := newSlice3Fixture(t)
	c := f.conversation(t)
	first := f.start(t, c, "budget", "在沙县帮我推荐一道15元以内的正餐。")
	menu := first.tool("search_dishes", slice3SetBudget)
	requireSlice3Candidates(t, menu, "", "f1", "f2", "f3", "f4", "f5")
	first.finish("recommend", "zh-CN", slice3Select(menu, slice3Dish("r1", "f2")))

	price := f.start(t, c, "price", "那沙县牛肉盖饭标准份现在多少钱？")
	outside := slice3Dish("r1", "f6")
	facts := price.tool("get_dish_details", slice3DetailArgs(t, outside, "", "current"))
	requireSlice3Detail(t, "price-only lookup", facts, outside, 1501)
	requireSlice3DishResult(t, price.finish("detail", "zh-CN", slice3Select(facts, outside)), "detail", outside, 1501)

	resume := f.start(t, c, "resume", "按原来的预算再推荐一道。")
	again := resume.tool("search_dishes", slice3Inherit)
	requireSlice3Candidates(t, again, "", "f1", "f2", "f3", "f4", "f5")
	inside := slice3Dish("r1", "f1")
	requireSlice3DishResult(t, resume.finish("recommend", "zh-CN", slice3Select(again, inside)), "recommend", inside, 1500)
}

func TestSlice3SearchWithinNamedRestaurant(t *testing.T) {
	f := newSlice3Fixture(t)
	r := f.start(t, f.conversation(t), "restaurant", "查一下沙县小吃的菜单。")
	found := r.tool("search_restaurants", `{"purpose":"discover","filter":{"q":"沙县小吃"}}`)
	requireSlice3Receipt(t, "restaurant name search", found, "ok", "")
	matches := slice3Decode[struct {
		Items []struct {
			ID   string `json:"restaurant_id"`
			Name string `json:"name"`
		} `json:"items"`
	}](t, found.Data)
	if len(matches.Items) != 1 || matches.Items[0].ID != "r1" || matches.Items[0].Name != "沙县小吃" {
		t.Fatalf("bad named restaurant result: %s", found.Data)
	}

	menu := r.tool("get_restaurant_menu", fmt.Sprintf(`{"ref":{"restaurant_id":"r1","obs_id":%q}}`, found.ID))
	requireSlice3Receipt(t, "scoped restaurant menu", menu, "ok", "")
	data := slice3Decode[struct {
		Restaurant catalog.Reference `json:"restaurant"`
		Total      int               `json:"total"`
		Groups     []struct {
			Items []struct {
				Ref catalog.Reference `json:"ref"`
			} `json:"items"`
		} `json:"groups"`
	}](t, menu.Data)
	var ids []string
	for _, group := range data.Groups {
		for _, entry := range group.Items {
			if entry.Ref.RestaurantID != "r1" {
				t.Fatalf("menu included a dish from a different restaurant: %v", entry.Ref)
			}
			ids = append(ids, entry.Ref.FoodID)
		}
	}
	slices.Sort(ids)
	if data.Restaurant.RestaurantID != "r1" || data.Total != 6 || !slices.Equal(ids, []string{"f1", "f2", "f3", "f4", "f5", "f6"}) {
		t.Fatalf("named restaurant menu does not match its catalog: %s", menu.Data)
	}
	result := r.finish("detail", "zh-CN", slice3Select(menu, catalog.Reference{RestaurantID: "r1"}))
	if result.Kind != "detail" || len(result.Items) != 1 || result.Items[0].RestaurantID != "r1" ||
		result.Items[0].Name != "沙县小吃" || len(result.Alternatives) != 0 {
		t.Fatalf("published the wrong restaurant: %+v", result)
	}
}

func TestSlice3CompareSecondAndFourthPreviouslyShown(t *testing.T) {
	f := newSlice3Fixture(t)
	c := f.conversation(t)
	first := f.start(t, c, "show", "给我推荐四道沙县的盖饭，各不超过15元。")
	observed := first.tool("search_dishes", `{"purpose":"recommend","limit":5,
	  "filter":{"restaurant_id":"r1","category":"盖饭","max_price_fen":1500}}`)
	requireSlice3Candidates(t, observed, "盖饭", "f2", "f3", "f4", "f5")
	// Show a deliberate order that differs from fixture ID and price order.
	display := []string{"f5", "f2", "f4", "f3"}
	var shownRefs []slice3FinishRef
	for _, food := range display {
		shownRefs = append(shownRefs, slice3Select(observed, slice3Dish("r1", food)))
	}
	shown := first.finish("recommend", "zh-CN", shownRefs...)
	if len(shown.Items) != len(display) {
		t.Fatalf("expected four displayed dishes: %+v", shown)
	}
	for i, item := range shown.Items {
		if item.Reference != slice3Dish("r1", display[i]) {
			t.Fatalf("published order at position %d = %v", i+1, item.Reference)
		}
	}

	followup := f.start(t, c, "compare", "比较上一条里第二道和第四道显示的规格与价格。")
	var history slice3Published
	for _, message := range followup.next.Request.Messages {
		if message.Role == model.RoleAssistant && json.Unmarshal([]byte(message.Content), &history) == nil &&
			history.Kind == "recommend" && len(history.Items) == len(display) {
			break
		}
		history = slice3Published{}
	}
	if len(history.Items) != len(display) {
		t.Fatal("comparison model request lost the four previously displayed dishes")
	}
	for i, item := range history.Items {
		if item.Reference != slice3Dish("r1", display[i]) {
			t.Fatalf("model history order at position %d = %v", i+1, item.Reference)
		}
	}
	var refs []slice3FinishRef
	for i, position := range []int{2, 4} {
		ref := history.Items[position-1].Reference
		price := []int64{1000, 1200}[i]
		facts := followup.tool("get_dish_details", slice3DetailArgs(t, ref, shown.MessageID, "shown"))
		requireSlice3Detail(t, fmt.Sprintf("published-card position %d", position), facts, ref, price)
		refs = append(refs, slice3Select(facts, ref))
	}
	result := followup.publish(slice3Encode(t, map[string]any{"kind": "compare", "locale": "zh-CN", "refs": refs,
		"comparison": map[string]any{"dimensions": []string{"price", "variant"}}}))
	if result.Kind != "compare" || len(result.Items) != 2 || len(result.Alternatives) != 0 {
		t.Fatalf("expected a comparison for the two shown dishes: %+v", result)
	}
	requireSlice3Item(t, result.Items[0], slice3Dish("r1", "f2"), 1000)
	requireSlice3Item(t, result.Items[1], slice3Dish("r1", "f3"), 1200)
}

func TestSlice3ConflictingSourceCardReferenceIsCorrected(t *testing.T) {
	f := newSlice3Fixture(t)
	c := f.conversation(t)
	first := f.start(t, c, "choose", "给我推荐一道沙县的正餐，15元以内。")
	menu := first.tool("search_dishes", slice3SetBudget)
	requireSlice3Candidates(t, menu, "", "f1", "f2", "f3", "f4", "f5")
	want := slice3Dish("r1", "f2")
	shown := first.finish("recommend", "zh-CN", slice3Select(menu, want))

	next := f.start(t, c, "reference", "刚才这份土豆盖饭的当前价格是多少？")
	// f7 and its variant exist, but belong to the other shop and weren't shown.
	wrong := next.tool("get_dish_details", slice3DetailArgs(t, slice3Dish("r2", "f7"), shown.MessageID, "current"))
	requireSlice3Receipt(t, "same-name dish conflicts with published source card", wrong, "not_executed", "entity_conflict")
	next.assertNoPublication()
	valid := next.tool("get_dish_details", slice3DetailArgs(t, want, shown.MessageID, "current"))
	requireSlice3Detail(t, "corrected source card", valid, want, 1000)
	requireSlice3DishResult(t, next.finish("detail", "zh-CN", slice3Select(valid, want)), "detail", want, 1000)
}

func TestSlice3NoMatchingDishes(t *testing.T) {
	f := newSlice3Fixture(t)
	r := f.start(t, f.conversation(t), "empty", "帮我找沙县的榴莲盖饭。")
	empty := r.tool("search_dishes", `{"purpose":"recommend","filter":{"restaurant_id":"r1","q":"榴莲盖饭"}}`)
	requireSlice3Receipt(t, "executed empty search", empty, "empty", "")
	data := slice3Decode[slice3SearchData](t, empty.Data)
	if data.Items == nil || len(data.Items) != 0 {
		t.Fatalf("expected an empty candidate array, got %s", empty.Data)
	}
	// An existing meal may not be substituted using an empty observation.
	fake := r.tool("finish", slice3Encode(t, map[string]any{"kind": "recommend", "locale": "zh-CN",
		"refs": []slice3FinishRef{slice3Select(empty, slice3Dish("r1", "f2"))}}))
	requireSlice3Receipt(t, "unobserved recommendation", fake, "not_executed", "invalid_observation")
	r.assertNoPublication()
	result := r.finish("no_results", "zh-CN", slice3FinishRef{ObservationID: empty.ID})
	if result.Kind != "no_results" || result.Items == nil || result.Alternatives == nil ||
		len(result.Items) != 0 || len(result.Alternatives) != 0 {
		t.Fatalf("empty search fabricated a recommendation: %+v", result)
	}
}

func TestSlice3ChineseEnglishLanguageSwitch(t *testing.T) {
	f := newSlice3Fixture(t)
	c := f.conversation(t)
	for i, turn := range []struct{ text, locale, marker string }{
		{"在沙县帮我选15元以内的正餐。", "zh-CN", "元"},
		{"Please answer in English. Find another option within the same budget.", "en", "yuan"},
		{"换回中文，预算不变。", "zh-CN", "元"},
	} {
		r := f.start(t, c, fmt.Sprintf("language-%d", i), turn.text)
		args := slice3Inherit
		if i == 0 {
			args = slice3SetBudget
		}
		got := r.tool("search_dishes", args)
		requireSlice3Candidates(t, got, "", "f1", "f2", "f3", "f4", "f5")
		ref := slice3Dish("r1", "f2")
		price := int64(1000)
		if i == 1 {
			ref = slice3Dish("r1", "f3")
			price = 1200
		}
		published := r.finish("recommend", turn.locale, slice3Select(got, ref))
		requireSlice3DishResult(t, published, "recommend", ref, price)
		if !strings.Contains(published.Text, turn.marker) {
			t.Fatalf("published locale for %s is incorrect: %q", turn.locale, published.Text)
		}
	}
}

func TestSlice3MissingOpeningHoursOrInventoryEvidence(t *testing.T) {
	t.Run("opening_hours", func(t *testing.T) {
		f := newSlice3Fixture(t)
		r := f.start(t, f.conversation(t), "hours", "中午12点，时段未录餐厅开门吗？")
		unknown := r.tool("search_restaurants", `{"purpose":"recommend",
		  "restaurant_ids":["r3"],"filter":{"at":"2026-11-30T12:00:00+08:00"}}`)
		requireSlice3Receipt(t, "missing opening hours", unknown, "insufficient_evidence", "")
		if !slices.Contains(unknown.Warnings, "hours_unknown") {
			t.Fatalf("hours gap is missing from the verified observation: %+v", unknown)
		}
		bad := r.tool("finish", slice3Encode(t, map[string]any{"kind": "no_results", "locale": "zh-CN",
			"refs": []slice3FinishRef{{ObservationID: unknown.ID}}}))
		requireSlice3Receipt(t, "unknown hours cannot prove an empty result", bad, "not_executed", "invalid_observation")
		r.assertNoPublication()
		result := r.publish(slice3Encode(t, map[string]any{"kind": "clarify", "locale": "zh-CN", "issue": map[string]string{
			"obs_id": unknown.ID, "code": "hours_unknown"}}))
		if result.Kind != "clarify" || len(result.Items) != 0 || len(result.Alternatives) != 0 {
			t.Fatalf("missing opening-hours evidence published a confirmed option: %+v", result)
		}
	})
	t.Run("inventory", func(t *testing.T) {
		f := newSlice3Fixture(t)
		r := f.start(t, f.conversation(t), "inventory", "能确认沙县土豆盖饭现在还有库存吗？")
		ref := slice3Dish("r1", "f2")
		details := r.tool("get_dish_details", slice3DetailArgs(t, ref, "", "current"))
		requireSlice3Detail(t, "catalog details", details, ref, 1000)
		proposal := map[string]any{"kind": "detail", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(details, ref)},
			"text": "库存已确认"}
		falseClaim := r.tool("finish", slice3Encode(t, proposal))
		requireSlice3Receipt(t, "model cannot assert stock from menu visibility", falseClaim, "not_executed", "invalid_arguments")
		r.assertNoPublication()
		result := r.finish("detail", "zh-CN", slice3Select(details, ref))
		requireSlice3DishResult(t, result, "detail", ref, 1000)
		if strings.Contains(result.Text, "库存已确认") {
			t.Fatalf("the durable reply asserted unsupported stock: %q", result.Text)
		}
	})
}

func TestSlice3WrongFoodIDCorrectsInOriginalRun(t *testing.T) {
	f := newSlice3Fixture(t)
	r := f.start(t, f.conversation(t), "correct", "看看沙县土豆盖饭的规格和价格。")
	wrong := r.tool("get_dish_details", slice3DetailArgs(t, slice3Dish("r1", "missing-food"), "", "current"))
	requireSlice3Receipt(t, "unknown food ID", wrong, "not_executed", "entity_missing")
	r.assertNoPublication()
	ref := slice3Dish("r1", "f2")
	corrected := r.tool("get_dish_details", slice3DetailArgs(t, ref, "", "current"))
	requireSlice3Detail(t, "corrected food ID", corrected, ref, 1000)
	requireSlice3DishResult(t, r.finish("detail", "zh-CN", slice3Select(corrected, ref)), "detail", ref, 1000)
}

func TestSlice3TraditionalCatalogRetrievalUsesZeroModelCalls(t *testing.T) {
	f := newSlice3Fixture(t)
	// Exercise the existing direct Catalog reader; the public Explore route
	// belongs to Slice 4.
	rows, err := catalog.Search(t.Context(), f.service.catalogDB, catalog.Filter{Keyword: "土豆盖饭"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, row := range rows {
		ids = append(ids, row.VariantID)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []string{"f2:base", "f7:base"}) {
		t.Fatalf("direct retrieval returned %v", ids)
	}
	var models int
	err = f.service.runtimeDB.QueryRowContext(t.Context(), "SELECT count(*) FROM v2_model").Scan(&models)
	if err != nil || models != 0 || len(f.provider.requests) != 0 {
		t.Fatalf("direct retrieval started a model: ledger_calls=%d requests=%d err=%v", models, len(f.provider.requests), err)
	}
}
