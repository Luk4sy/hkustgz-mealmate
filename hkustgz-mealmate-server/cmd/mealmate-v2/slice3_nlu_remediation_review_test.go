package main

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

// These probes document the current behavior of the review baseline. A pass
// means the specified symptom was observed through HTTP, SDK, and SQLite.
func TestSlice3RemediationReviewEarlyIntentBinding(t *testing.T) {
	const input = "请推荐沙县小吃15元以内的正餐。"
	correct := remediationIntent{
		Kind:    "recommend",
		Seq:     1,
		Clauses: []remediationClause{{"restaurant", "r1", "hard", "沙县小吃"}},
		Budget:  &remediationBudget{Op: "lte", Amount: remediationFen(1500), Quote: "15元以内"},
	}
	args := slice3Encode(t, remediationSearch(correct, nil))

	f := newPreferenceFixture(t)
	t.Run("same_run", func(t *testing.T) {
		run := f.start(t, f.conversation(t), "invalid-cursor", input)
		run.rawCatalog = true
		first := run.tool("search_dishes", `{"purpose":"recommend","cursor":"not-issued",
			"intent":{"kind":"fact","source_input_seq":1,"clauses":[]}}`)
		requireSlice3Receipt(t, "whole query fails cursor validation", first, "not_executed", "invalid_cursor")
		remediationRequireNoEvidence(t, run)

		second := run.tool("search_dishes", args)
		requireSlice3Receipt(t, "valid corrected declaration in the same input", second, "not_executed", "intent_conflict")
		remediationRequireNoEvidence(t, run)

		var models, invocations int
		err := f.service.runtimeDB.QueryRowContext(t.Context(), `
SELECT count(*),count(DISTINCT invocation_id) FROM v2_model WHERE run_id=?`, run.id).Scan(&models, &invocations)
		if err != nil || models != 3 || invocations != 1 {
			t.Fatalf("the original and corrected calls should share one SDK invocation: models=%d invocations=%d err=%v", models, invocations, err)
		}
		t.Log("invalid_cursor without an Observation, then intent_conflict on corrected arguments in the same input and SDK invocation")
	})
	t.Run("same_parameters_fresh_run", func(t *testing.T) {
		run := f.start(t, f.conversation(t), "valid-query", input)
		run.rawCatalog = true
		got := run.tool("search_dishes", args)
		requireSlice3Receipt(t, "identical corrected arguments on a fresh Run", got, "ok", "")
		page := slice3Decode[preferenceSearchPage](t, got.Data)
		requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
		if page.Conditions.RestaurantID != "r1" {
			t.Fatalf("restaurant not retained by control: %+v", page.Conditions)
		}
		ref := slice3Dish("r1", "f2")
		requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(got, ref)), "recommend", ref, 1000)
	})
}

func TestSlice3RemediationReviewReplacementAfterFailedFirstRun(t *testing.T) {
	dir := t.TempDir()
	f := openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"), filepath.Join(dir, "catalog.sqlite"), `
UPDATE food SET active=0 WHERE id NOT IN ('f2','f3','f7');
UPDATE food_variants SET price_fen=2000 WHERE id='f7:base';`)
	conversation := f.conversation(t)
	first := f.start(t, conversation, "initial", "请推荐沙县小吃15元以内的正餐。")
	first.rawCatalog = true
	intent := remediationIntent{
		Kind:    "recommend",
		Seq:     1,
		Clauses: []remediationClause{{"restaurant", "r1", "hard", "沙县小吃"}},
		Budget:  &remediationBudget{Op: "lte", Amount: remediationFen(1500), Quote: "15元以内"},
	}
	seen := first.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
	requireSlice3Receipt(t, "the first Run executed the user's actual meal constraints", seen, "ok", "")
	initial := slice3Decode[preferenceSearchPage](t, seen.Data)
	requirePreferenceBudget(t, initial.Conditions, initial.Items, 1500)
	saved := requirePreferenceChanges(t, first, 1, "max_price_fen", "restaurant_id")
	if saved.RestaurantID != "r1" || initial.Total != 2 || !slices.EqualFunc(initial.Items,
		[]catalog.Reference{slice3Dish("r1", "f2"), slice3Dish("r1", "f3")},
		func(item preferenceCandidate, ref catalog.Reference) bool { return item.Ref == ref }) {
		t.Fatalf("initial scope was not saved or returned as expected: state=%+v data=%s", saved, seen.Data)
	}

	// Exhaust the same SDK Run with rejected finalizations. This leaves the
	// first Run's accepted constraints and observation in SQLite, without a result.
	foreign := slice3Dish("r2", "f7")
	rejected := slice3Encode(t, map[string]any{"kind": "recommend", "locale": "zh-CN",
		"refs": []slice3FinishRef{slice3Select(seen, foreign)}})
	for first.calls < 7 {
		bad := first.tool("finish", rejected)
		requireSlice3Receipt(t, "the first Run declines the foreign dish", bad, "not_executed", "invalid_observation")
	}
	first.send("finish", rejected)
	catalogIntegrationRequest(t, f.server, "GET", first.path()+"/events", "", 200)
	failed := catalogIntegrationJSON(t, f.server, "GET", first.path(), "", 200)
	if failed["status"] != "failed" || failed["error_code"] != "runner_failed" || failed["model_calls"] != float64(8) {
		t.Fatalf("initial Run did not settle in the intended failure: %v", failed)
	}
	first.assertNoPublication()

	next := f.start(t, conversation, "replacement", "原条件不变，换一批。")
	next.rawCatalog = true
	replace := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
		{"replace_batch", "previous_recommendations", "hard", "换一批"},
	}}
	got := next.tool("search_dishes", slice3Encode(t, remediationSearch(replace, nil,
		preferenceSet("excluded_food_ids", "previous_recommendations"))))
	requireSlice3Receipt(t, "replacement proceeds after the failed first Run", got, "ok", "")
	page := slice3Decode[preferenceSearchPage](t, got.Data)
	if page.Conditions.Budget != nil || page.Conditions.RestaurantID != "" || len(page.Conditions.ExcludedFoods) != 0 ||
		len(page.Conditions.ExcludedRestaurants) != 0 {
		t.Fatalf("expected the missing inherited budget, restaurant, and exclusions: %s", got.Data)
	}
	if !slices.ContainsFunc(page.Items, func(item preferenceCandidate) bool {
		return item.Ref == foreign && item.Price != nil && *item.Price == 2000
	}) {
		t.Fatalf("replacement did not expose the over-budget foreign dish: %s", got.Data)
	}
	published := next.finish("recommend", "zh-CN", slice3Select(got, foreign))
	requireSlice3DishResult(t, published, "recommend", foreign, 2000)
	t.Log("first Run failed after persisting the r1/1500-fen search scope without publication; replacement had no inherited scope or exclusions and published r2/f7 at 2000 fen")
}

func TestSlice3RemediationReviewRestaurantDiscoveryFinish(t *testing.T) {
	f := newSlice3Fixture(t)
	run := f.start(t, f.conversation(t), "restaurants", "学校目前有什么餐厅？")
	run.rawCatalog = true
	unbound := run.tool("search_restaurants", `{"purpose":"discover","limit":5}`)
	requireSlice3Receipt(t, "ordinary restaurant exploration executes without intent", unbound, "ok", "")
	list := slice3Decode[struct {
		Total int `json:"total"`
		Items []struct {
			RestaurantID string `json:"restaurant_id"`
		} `json:"items"`
	}](t, unbound.Data)
	if list.Total != 3 || len(list.Items) != 3 {
		t.Fatalf("expected all three visible restaurants: %s", unbound.Data)
	}

	refs := make([]slice3FinishRef, 0, len(list.Items))
	for _, item := range list.Items {
		refs = append(refs, slice3Select(unbound, catalog.Reference{RestaurantID: item.RestaurantID}))
	}
	proposal := slice3Encode(t, map[string]any{"kind": "search", "locale": "zh-CN", "refs": refs})
	bad := run.tool("finish", proposal)
	requireSlice3Receipt(t, "finish cannot publish the otherwise successful discovery", bad, "not_executed", "input_assessment_required")
	run.assertNoPublication()

	bound := run.tool("search_restaurants", `{"purpose":"discover","limit":5,
		"intent":{"kind":"fact","source_input_seq":1,"clauses":[]}}`)
	requireSlice3Receipt(t, "repeat the lookup with a fact intent", bound, "ok", "")
	if unbound.ID == bound.ID || !reflect.DeepEqual(unbound.Data, bound.Data) {
		t.Fatalf("the repeated query should preserve facts in a separate Observation: before=%s after=%s", unbound.Data, bound.Data)
	}
	old := run.tool("finish", proposal)
	requireSlice3Receipt(t, "old evidence cannot be reused after a declaration", old, "not_executed", "invalid_observation")
	run.assertNoPublication()

	for i := range refs {
		refs[i].ObservationID = bound.ID
	}
	result := run.finish("search", "zh-CN", refs...)
	if result.Kind != "search" || len(result.Items) != len(list.Items) {
		t.Fatalf("the reissued search did not publish all three restaurants: %+v", result)
	}
	for i, item := range result.Items {
		if item.RestaurantID != list.Items[i].RestaurantID {
			t.Fatalf("restaurant %d is %q, want %q", i, item.RestaurantID, list.Items[i].RestaurantID)
		}
	}
	t.Log("discovery returned three restaurants; only a second query with a bound fact intent could publish the identical facts")
}
