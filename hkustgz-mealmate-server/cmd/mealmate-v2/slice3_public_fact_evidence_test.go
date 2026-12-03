package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

func phase1BRejectStart(t *testing.T) *slice3Run {
	t.Helper()
	f := phase1Fixture(t, phase1GuardLabelSetup)
	run := f.start(t, f.conversation(t), "public-fact", "查土豆盖饭的主要食材。")
	run.rawCatalog = true
	return run
}

func phase1BRejectWire(t *testing.T, kind string, ref slice3FinishRef, extra string) string {
	t.Helper()
	wire := slice3Encode(t, map[string]any{
		"kind": kind, "locale": "zh-CN", "refs": []slice3FinishRef{ref},
	})
	return strings.TrimSuffix(wire, "}") + "," + extra + "}"
}

func phase1BRejectFinish(t *testing.T, run *slice3Run, wire, code string, rev int) {
	t.Helper()
	callID := run.send("finish", wire)
	deadline := time.NewTimer(4 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case run.next = <-run.fixture.provider.requests:
			receipt := run.next.toolReceipt(t, callID)
			got := slice3Decode[slice3Receipt](t, []byte(slice3Encode(t, receipt)))
			requireSlice3Receipt(t, "rejected Fact publication", got, "not_executed", code)
			if got.InputRev != rev {
				t.Fatalf("rejection input revision = %d, want %d", got.InputRev, rev)
			}
			run.assertNoPublication()
			return
		case <-ticker.C:
			snapshot := catalogIntegrationJSON(t, run.fixture.server, "GET", run.path(), "", 200)
			if snapshot["status"] != "running" {
				t.Fatalf("invalid Fact proposal settled the Run: %+v", snapshot)
			}
		case <-deadline.C:
			t.Fatal("invalid Fact proposal returned neither a correction nor a terminal state")
		}
	}
}

func TestSlice3PublicFactRejectMalformedSelectors(t *testing.T) {
	for _, tc := range []struct{ name, extra string }{
		{"duplicate_field_in_list", `"fact_fields":["ingredients","ingredients"]`},
		{"escaped_duplicate_field_in_list", `"fact_fields":["spice_level","spice_\u006cevel"]`},
		{"duplicate_top_level", `"fact_fields":["ingredients"],"fact_fields":["cuisine"]`},
		{"escaped_duplicate_top_level", `"fact_fields":["ingredients"],"fact_\u0066ields":["cuisine"]`},
		{"noncanonical_key", `"FACT_FIELDS":["ingredients"]`},
		{"null_selector", `"fact_fields":null`},
		{"empty_selector", `"fact_fields":[]`},
		{"unknown_field", `"fact_fields":["allergens"]`},
		{"model_supplied_label_object", `"fact_fields":[{"field":"ingredients","value":"MODEL_FACT_CANARY"}]`},
		{"extra_model_supplied_value", `"fact_fields":["ingredients"],"ingredients":"MODEL_FACT_CANARY"`},
		{"extra_model_supplied_text", `"fact_fields":["ingredients"],"text":"MODEL_FACT_CANARY"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := phase1BRejectStart(t)
			fact, _, _ := phase1NativeReadLabeledFact(t, run)
			ref := slice3Dish("r1", "f2")
			proposal := phase1BRejectWire(t, "search", slice3Select(fact, ref), tc.extra)
			phase1BRejectFinish(t, run, proposal, "invalid_arguments", 1)

			// Ordinary finish remains legal on the very same bound observation.
			result := run.finish("search", "zh-CN", slice3Select(fact, ref))
			requireSlice3DishResult(t, result, "search", ref, 1000)
			if strings.Contains(result.Text, "MODEL_FACT_CANARY") || strings.Contains(result.Text, "土豆、米饭或藜麦") {
				t.Fatalf("legacy finish acquired label prose after rejection: %q", result.Text)
			}
		})
	}
}

func TestSlice3PublicFactRejectUnsupportedKind(t *testing.T) {
	run := phase1BRejectStart(t)
	fact, _, _ := phase1NativeReadLabeledFact(t, run)
	ref := slice3Dish("r1", "f2")
	phase1BRejectFinish(t, run, phase1BRejectWire(t, "recommend", slice3Select(fact, ref),
		`"fact_fields":["ingredients"]`), "invalid_arguments", 1)
	phase1BRejectFinish(t, run, `{"kind":"chat","locale":"zh-CN","fact_fields":["ingredients"]}`, "invalid_arguments", 1)
	phase1BRejectFinish(t, run, `{"kind":"clarify","locale":"zh-CN","dialogue":{"code":"ingredients_unverified","source_input_seq":1},"fact_fields":["ingredients"]}`, "invalid_arguments", 1)
	phase1BRejectFinish(t, run, phase1BRejectWire(t, "no_results", slice3FinishRef{ObservationID: fact.ID},
		`"fact_fields":["ingredients"]`), "invalid_arguments", 1)
	requireSlice3DishResult(t, run.finish("search", "zh-CN", slice3Select(fact, ref)), "search", ref, 1000)
}

func TestPhase1BRejectMismatchedFactSnapshot(t *testing.T) {
	for _, tc := range []struct{ name, update, code string }{
		{"catalog", `catalog_sha256=printf('%064d',0)`, "observation_stale"},
		{"constraint", `scope_json=json_set(scope_json,'$.constraint_version',42)`, "observation_stale"},
		{"intent", `scope_json=json_set(scope_json,'$.intent_sha256',printf('%064d',0))`, "invalid_observation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := phase1BRejectStart(t)
			fact, _, _ := phase1NativeReadLabeledFact(t, run)
			db := run.fixture.service.runtimeDB
			if _, err := db.ExecContext(t.Context(), "UPDATE v2_catalog_observation SET "+tc.update+" WHERE run_id=? AND id=?", run.id, fact.ID); err != nil {
				t.Fatal(err)
			}
			ref := slice3Select(fact, slice3Dish("r1", "f2"))
			phase1BRejectFinish(t, run, phase1BRejectWire(t, "search", ref, `"fact_fields":["ingredients"]`), tc.code, 1)
		})
	}
}

func TestPhase1BRejectComparingTwoVariantsOfOneFood(t *testing.T) {
	f := phase1Fixture(t, phase1VariantSetup+phase1LabelTable)
	run := f.start(t, f.conversation(t), "same-food-compare", "比较土豆盖饭的辣度。")
	run.rawCatalog = true
	fact := run.tool("search_dishes", phase1FactSearch)
	requireSlice3Receipt(t, "Fact returned active variants", fact, "ok", "")
	first := slice3Dish("r1", "f2")
	second := catalog.Reference{RestaurantID: "r1", FoodID: "f2", VariantID: "f2:large"}
	refs := []slice3FinishRef{slice3Select(fact, first), slice3Select(fact, second)}
	page := slice3Decode[phase1SearchPage](t, fact.Data)
	for _, ref := range []catalog.Reference{first, second} {
		if !slices.ContainsFunc(page.Items, func(item phase1Dish) bool { return item.Ref == ref }) {
			t.Fatalf("fixture did not return %v: %s", ref, fact.Data)
		}
	}
	proposal := slice3Encode(t, map[string]any{
		"kind": "compare", "locale": "zh-CN", "refs": refs,
		"comparison":  map[string]any{"dimensions": []string{}},
		"fact_fields": []string{"spice_level"},
	})
	phase1BRejectFinish(t, run, proposal, "invalid_observation", 1)
	requireSlice3DishResult(t, run.finish("search", "zh-CN", refs[0]), "search", first, 1000)
}

func TestSlice3PublicFactRejectUnverifiedIdentity(t *testing.T) {
	for _, tc := range []struct {
		name string
		ref  catalog.Reference
	}{
		{"wrong_restaurant", catalog.Reference{RestaurantID: "r2", FoodID: "f2", VariantID: "f2:base"}},
		{"wrong_food", slice3Dish("r1", "f3")},
		{"wrong_variant", catalog.Reference{RestaurantID: "r1", FoodID: "f2", VariantID: "f3:base"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := phase1BRejectStart(t)
			fact, _, _ := phase1NativeReadLabeledFact(t, run)
			wire := phase1BRejectWire(t, "search", slice3Select(fact, tc.ref), `"fact_fields":["ingredients"]`)
			phase1BRejectFinish(t, run, wire, "invalid_observation", 1)
			selected := slice3Dish("r1", "f2")
			requireSlice3DishResult(t, run.finish("search", "zh-CN", slice3Select(fact, selected)), "search", selected, 1000)
		})
	}
}

func TestSlice3PublicFactRejectDetailWithoutFactBinding(t *testing.T) {
	run := phase1BRejectStart(t)
	ref := slice3Dish("r1", "f2")
	detail := run.tool("get_dish_details", slice3DetailArgs(t, ref, "", "current"))
	requireSlice3Receipt(t, "current detail without a Fact binding", detail, "ok", "")
	projected := slice3Decode[struct {
		Ref    catalog.Reference `json:"ref"`
		Labels json.RawMessage   `json:"menu_labels"`
	}](t, detail.Data)
	if projected.Ref != ref || len(projected.Labels) != 0 {
		t.Fatalf("fixture did not produce exact detail without labels: %s", detail.Data)
	}
	phase1BRejectFinish(t, run, phase1BRejectWire(t, "detail", slice3Select(detail, ref),
		`"fact_fields":["ingredients"]`), "invalid_observation", 1)
	requireSlice3DishResult(t, run.finish("detail", "zh-CN", slice3Select(detail, ref)), "detail", ref, 1000)
}

func TestSlice3PublicFactRejectBoundObservationWithoutProjection(t *testing.T) {
	run := phase1BRejectStart(t)
	bound := run.tool("search_restaurants", `{"purpose":"discover","filter":{"q":"沙县小吃","max_price_fen":1500},"intent":{"kind":"fact","source_input_seq":1,"clauses":[]}}`)
	requireSlice3Receipt(t, "bound restaurant Fact with representative dishes", bound, "ok", "")
	data := slice3Decode[struct {
		Items []struct {
			RestaurantID string              `json:"restaurant_id"`
			Dishes       []catalog.Reference `json:"eligible_dish_refs"`
		} `json:"items"`
	}](t, bound.Data)
	if len(data.Items) != 1 || data.Items[0].RestaurantID != "r1" || len(data.Items[0].Dishes) == 0 ||
		bytes.Contains(bound.Data, []byte(`"menu_labels"`)) {
		t.Fatalf("fixture did not produce a bound representative without labels: %s", bound.Data)
	}
	ref := data.Items[0].Dishes[0]
	phase1BRejectFinish(t, run, phase1BRejectWire(t, "search", slice3Select(bound, ref),
		`"fact_fields":["ingredients"]`), "invalid_observation", 1)
	plain := run.finish("search", "zh-CN", slice3Select(bound, ref))
	if len(plain.Items) != 1 || plain.Items[0].Reference != ref {
		t.Fatalf("ordinary representative evidence became unavailable: %+v", plain)
	}
}

func TestSlice3PublicFactRejectForeignRunObservation(t *testing.T) {
	run := phase1BRejectStart(t)
	foreign, _, _ := phase1NativeReadLabeledFact(t, run)
	ref := slice3Dish("r1", "f2")
	requireSlice3DishResult(t, run.finish("search", "zh-CN", slice3Select(foreign, ref)), "search", ref, 1000)

	fresh := run.fixture.start(t, run.conversation, "public-fact-fresh", "查土豆盖饭的主要食材。")
	fresh.rawCatalog = true
	own, _, _ := phase1NativeReadLabeledFact(t, fresh)
	if fresh.id == run.id || own.ID == foreign.ID {
		t.Fatal("fixture did not make a different Run and Observation")
	}
	phase1BRejectFinish(t, fresh, phase1BRejectWire(t, "search", slice3Select(foreign, ref),
		`"fact_fields":["ingredients"]`), "invalid_observation", 1)
	requireSlice3DishResult(t, fresh.finish("search", "zh-CN", slice3Select(own, ref)), "search", ref, 1000)
}

func TestSlice3PublicFactRejectStaleInputObservation(t *testing.T) {
	run := phase1BRejectStart(t)
	old, _, _ := phase1NativeReadLabeledFact(t, run)
	catalogIntegrationJSON(t, run.fixture.server, "POST", run.path()+"/inputs",
		`{"client_input_id":"public-fact-steering","text":"改查番茄盖饭的主要食材。"}`, 202)

	// Consume the model request already in flight on revision 1. This is
	// independent of the later revision-2 proposal referring to old evidence.
	oldStep := run.tool("search_dishes", phase1FactSearch)
	requireSlice3Receipt(t, "pre-append SDK step", oldStep, "not_executed", "input_changed")
	if oldStep.InputRev != 1 {
		t.Fatalf("stale SDK request was not the original revision: %+v", oldStep)
	}
	phase1BRejectFinish(t, run, phase1BRejectWire(t, "search", slice3Select(old, slice3Dish("r1", "f2")),
		`"fact_fields":["ingredients"]`), "input_changed", 2)

	newFact := run.tool("search_dishes", `{"purpose":"discover","filter":{"q":"番茄盖饭"},"intent":{"kind":"fact","source_input_seq":2,"clauses":[{"kind":"dish_keyword","value":"番茄盖饭","strength":"hard","quote":"番茄盖饭"}]}}`)
	if newFact.Status != "ok" || newFact.InputRev != 2 || newFact.ID == "" {
		t.Fatalf("new input did not obtain fresh Fact evidence: %+v", newFact)
	}
	ref := slice3Dish("r1", "f3")
	requireSlice3DishResult(t, run.finish("search", "zh-CN", slice3Select(newFact, ref)), "search", ref, 1200)
}

func TestSlice3PublicFactRejectHeldFoodProjection(t *testing.T) {
	f := phase1Fixture(t, phase1GuardLabelSetup+`
UPDATE food SET review_hold=1 WHERE id='f6';
UPDATE seed_manifest SET target_counts_json='{"restaurants":3,"foods":8,"variants":8,"review_hold":1}' WHERE id=1;
`)
	run := f.start(t, f.conversation(t), "public-fact-held", "查沙县小吃已收录菜的主要食材。")
	run.rawCatalog = true
	bound := run.tool("search_restaurants", `{"purpose":"discover","filter":{"q":"沙县小吃"},"intent":{"kind":"fact","source_input_seq":1,"clauses":[]}}`)
	requireSlice3Receipt(t, "bound restaurant search", bound, "ok", "")
	menu := run.tool("get_restaurant_menu", `{"restaurant_id":"r1","limit":50}`)
	requireSlice3Receipt(t, "visible menu with Fact labels", menu, "ok", "")
	foods := slice3Decode[struct {
		Groups []struct {
			Items []phase1Dish `json:"items"`
		} `json:"groups"`
	}](t, menu.Data)
	var visibleLabel bool
	for _, group := range foods.Groups {
		if slices.ContainsFunc(group.Items, func(item phase1Dish) bool { return item.Ref.FoodID == "f6" }) {
			t.Fatalf("menu exposed held food: %s", menu.Data)
		}
		visibleLabel = visibleLabel || slices.ContainsFunc(group.Items, func(item phase1Dish) bool {
			return item.Ref.FoodID == "f2" && len(item.Labels) != 0
		})
	}
	if !visibleLabel {
		t.Fatalf("menu did not project known visible labels: %s", menu.Data)
	}
	held := slice3Dish("r1", "f6")
	phase1BRejectFinish(t, run, phase1BRejectWire(t, "detail", slice3Select(menu, held),
		`"fact_fields":["ingredients"]`), "invalid_observation", 1)
	ref := slice3Dish("r1", "f2")
	requireSlice3DishResult(t, run.finish("detail", "zh-CN", slice3Select(menu, ref)), "detail", ref, 1000)
}
