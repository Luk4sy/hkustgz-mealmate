package main

import (
	"bytes"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

// G5 records the existing cross-tool P2 behavior at the Phase 1 baseline.
// The out-of-scope publications below are known defects. A future scope fix
// should replace these characterizations with rejection tests.
func TestSlice3CatalogLabelsG5KnownFactPriceScopeLoss(t *testing.T) {
	f := phase1Fixture(t, preferenceMenuSetup+phase1GuardLabelSetup)
	run := f.start(t, f.conversation(t), "scoped-price", "只查牛肉盖饭 15 元以内的规格。")
	run.rawCatalog = true

	search := run.tool("search_dishes", `{
		"purpose":"discover",
		"filter":{"max_price_fen":1500},
		"intent":{"kind":"fact","source_input_seq":1,"clauses":[
			{"kind":"food","value":"f6","strength":"hard","quote":"牛肉盖饭"}
		]}
	}`)
	requireSlice3Receipt(t, "fact search at the explicit price cap", search, "empty", "")
	scope := slice3Decode[struct {
		Conditions struct {
			preferenceConditions
			Purpose string `json:"purpose"`
			FoodID  string `json:"food_id"`
		} `json:"effective_filters"`
		Items []preferenceCandidate `json:"items"`
		Total int                   `json:"total"`
	}](t, search.Data)
	if scope.Conditions.Purpose != "discover" || scope.Conditions.FoodID != "f6" ||
		scope.Conditions.Budget == nil || *scope.Conditions.Budget != 1500 ||
		scope.Conditions.RestaurantID != "" || scope.Conditions.At != "" ||
		scope.Conditions.Version != 0 || scope.Total != 0 || len(scope.Items) != 0 {
		t.Fatalf("expected an empty, scoped search of f6 at the 1500-fen cap: %s", search.Data)
	}

	ref := slice3Dish("r1", "f6")
	detail := run.tool("get_dish_details", slice3DetailArgs(t, ref, "", "current"))
	requireSlice3Detail(t, "exact detail outside the search cap", detail, ref, 1501)
	if detail.ID == search.ID {
		t.Fatal("detail reused the scoped search Observation")
	}
	run.assertNoPublication()
	requireSlice3DishResult(t, run.finish("detail", "zh-CN", slice3Select(detail, ref)), "detail", ref, 1501)
	requirePreferenceChanges(t, run, 0)
	requireG5PublicResultWithoutLabels(t, run)
}

func TestSlice3CatalogLabelsG5KnownUnboundCompareHoursScopeLoss(t *testing.T) {
	f := phase1Fixture(t, preferenceMenuSetup+phase1GuardLabelSetup)
	conversation := f.conversation(t)
	base := f.start(t, conversation, "saved-hours", "按周一中午13:30推荐正餐。")
	base.rawCatalog = true
	search := base.tool("search_dishes", `{
		"purpose":"recommend",
		"changes":[{"field":"at","op":"set","value":"2026-11-30T13:30:00+08:00","source_input_seq":1}],
		"intent":{"kind":"recommend","source_input_seq":1,"clauses":[
			{"kind":"meal_time","value":"2026-11-30T13:30:00+08:00","strength":"hard","quote":"周一中午13:30"}
		]}
	}`)
	requireSlice3Receipt(t, "recommendation at the requested time", search, "ok", "")
	page := slice3Decode[preferenceSearchPage](t, search.Data)
	if page.Conditions.At != "2026-11-30T05:30:00Z" || page.Conditions.Version != 1 || len(page.Items) == 0 {
		t.Fatalf("expected the original recommendation to verify the requested time: %s", search.Data)
	}
	requireG5PayloadWithoutLabels(t, "recommendation tool receipt", search.Data)
	choice := page.Items[0]
	if choice.Price == nil {
		t.Fatal("expected a listed fixture price for the original recommendation")
	}
	requireSlice3DishResult(t, base.finish("recommend", "zh-CN", slice3Select(search, choice.Ref)), "recommend", choice.Ref, *choice.Price)
	saved := requirePreferenceChanges(t, base, 1, "at")
	if saved.At != page.Conditions.At {
		t.Fatalf("saved meal time %q differs from the verified time %q", saved.At, page.Conditions.At)
	}

	run := f.start(t, conversation, "unbound-hours", "还是按原条件，比较前两家能不能吃。")
	run.rawCatalog = true
	open := run.tool("get_restaurant_menu", `{"restaurant_id":"r1"}`)
	requireSlice3Receipt(t, "unbound open restaurant menu", open, "ok", "")
	unknown := run.tool("get_restaurant_menu", `{"restaurant_id":"r3"}`)
	requireSlice3Receipt(t, "unbound restaurant menu with unknown hours", unknown, "ok", "")
	requireG5PayloadWithoutLabels(t, "unbound open menu receipt", open.Data)
	requireG5PayloadWithoutLabels(t, "unbound unknown-hours menu receipt", unknown.Data)
	run.assertNoPublication()
	result := run.publish(slice3Encode(t, map[string]any{
		"kind":   "compare",
		"locale": "zh-CN",
		"refs": []slice3FinishRef{
			slice3Select(open, catalog.Reference{RestaurantID: "r1"}),
			slice3Select(unknown, catalog.Reference{RestaurantID: "r3"}),
		},
		"comparison": map[string]any{"dimensions": []string{"hours"}},
	}))
	if result.Kind != "compare" || len(result.Items) != 2 || len(result.Alternatives) != 0 {
		t.Fatalf("expected the known baseline comparison with both restaurants: %+v", result)
	}
	snapshot := requireG5PublicResultWithoutLabels(t, run)
	rawItems := snapshot["recommendation_result"].(map[string]any)["items"]
	items := slice3Decode[[]struct {
		RestaurantID string `json:"restaurant_id"`
		HoursState   string `json:"hours_state"`
	}](t, []byte(slice3Encode(t, rawItems)))
	if items[0].RestaurantID != "r1" || items[0].HoursState != "open" ||
		items[1].RestaurantID != "r3" || items[1].HoursState != "unknown" {
		t.Fatalf("expected one open and one unknown-hours restaurant in the known baseline: %+v", items)
	}
	requirePreferenceChanges(t, run, 0)
}

func requireG5PublicResultWithoutLabels(t *testing.T, run *slice3Run) map[string]any {
	t.Helper()
	server := run.fixture.server
	snapshot := catalogIntegrationJSON(t, server, "GET", run.path(), "", 200)
	requireG5PayloadWithoutLabels(t, "Snapshot", []byte(slice3Encode(t, snapshot)))
	requireG5PayloadWithoutLabels(t, "SSE", catalogIntegrationRequest(t, server, "GET", run.path()+"/events", "", 200))
	// publish already checks that Locate and History return the same committed result.
	return snapshot
}

func requireG5PayloadWithoutLabels(t *testing.T, surface string, data []byte) {
	t.Helper()
	for _, field := range []string{
		"menu_labels", "cuisine", "ingredients", "spice_level", "annotated_spice_level",
		"workbook_sha256", "annotation_row", "review_row", "review_ingredients",
		"review_source_type", "review_note", "review_sources_json",
	} {
		if bytes.Contains(data, []byte(`"`+field+`"`)) {
			t.Errorf("%s exposed private Catalog field %q", surface, field)
		}
	}
}
