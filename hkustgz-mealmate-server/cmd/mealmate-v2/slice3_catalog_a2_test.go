package main

import (
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

// The controlled model executes explicit proposals. The descriptions are
// checked at the SDK boundary. Model choice is measured in live acceptance.
func TestPhase1A2CatalogToolRoutes(t *testing.T) {
	t.Run("R1_reuse_current_scoped_search", func(t *testing.T) {
		run := phase1A1Start(t, "北方家宴的宫爆鸡丁有哪些记录？")
		requireA2Description(t, run, "finish", "even for one match", "Reuse the search Observation")
		requireA2Description(t, run, "search_dishes", "finish search")
		fact := run.tool("search_dishes", `{"purpose":"discover","filter":{"restaurant_id":"r1","q":"宫爆鸡丁"},
"intent":{"kind":"fact","source_input_seq":1,"clauses":[{"kind":"restaurant","value":"r1","strength":"hard","quote":"北方家宴"},{"kind":"dish_keyword","value":"宫爆鸡丁","strength":"hard","quote":"宫爆鸡丁"}]}}`)
		requireSlice3Receipt(t, "scoped Fact search", fact, "ok", "")
		ref := slice3Dish("r1", "f2")
		bad := run.tool("finish", slice3Encode(t, map[string]any{
			"kind": "detail", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(fact, ref)},
		}))
		requireSlice3Receipt(t, "search is not exact detail", bad, "not_executed", "invalid_observation")
		run.assertNoPublication()
		requireSlice3DishResult(t, run.finish("search", "zh-CN", slice3Select(fact, ref)), "search", ref, 1000)
		phase1RequireObservationCount(t, run, 1)
	})

	t.Run("R2_use_exact_detail_when_new_variant_facts_are_needed", func(t *testing.T) {
		f := phase1Fixture(t, phase1VariantSetup+phase1LabelTable)
		run := f.start(t, f.conversation(t), "a2-detail", "想查这店那道土豆盖饭当前大份的价格。")
		run.rawCatalog = true
		requireA2Description(t, run, "get_dish_details", "exact detail or variant facts", "keep that scoped search")
		bound := run.tool("search_dishes", `{"purpose":"discover","intent":{"kind":"fact","source_input_seq":1,"clauses":[]}}`)
		requireSlice3Receipt(t, "bind current Fact", bound, "ok", "")
		ref := catalog.Reference{RestaurantID: "r1", FoodID: "f2", VariantID: "f2:large"}
		detail := run.tool("get_dish_details", slice3DetailArgs(t, ref, "", "current"))
		requireSlice3Receipt(t, "exact current details", detail, "ok", "")
		requireSlice3DishResult(t, run.finish("detail", "zh-CN", slice3Select(detail, ref)), "detail", ref, 1600)
		phase1RequireObservationCount(t, run, 2)
	})

	t.Run("R3_finalize_empty_observation_using_documented_shape", func(t *testing.T) {
		run := phase1A1Start(t, "学校有火星月岩饭吗？")
		desc := requireA2Description(t, run, "finish", "status=empty", "Omit entity_ref", "insufficient_evidence")
		empty := a2EmptyDishSearch(t, run)
		// Execute the wire example actually sent to the SDK. Fall back to the
		// independently known shape during RED to exercise the real contract.
		example := `{"kind":"no_results","locale":"zh-CN","refs":[{"obs_id":"EMPTY_OBS_ID"}]}`
		if !strings.Contains(desc, example) {
			t.Error("SDK finish description is missing the executable no_results example")
		}
		result := run.publish(strings.Replace(example, "EMPTY_OBS_ID", empty.ID, 1))
		requireA2EmptyResult(t, result)
	})

	t.Run("R4_correct_rejected_entity_ref_without_querying_again", func(t *testing.T) {
		run := phase1A1Start(t, "学校有火星月岩饭吗？")
		requireA2Description(t, run, "finish", "After an invalid_observation for no_results", "resubmit only its obs_id")
		empty := a2EmptyDishSearch(t, run)
		bad := run.tool("finish", slice3Encode(t, map[string]any{
			"kind": "no_results", "locale": "zh-CN", "refs": []slice3FinishRef{
				slice3Select(empty, catalog.Reference{RestaurantID: "r1"}),
			},
		}))
		requireSlice3Receipt(t, "an empty search has no entity to cite", bad, "not_executed", "invalid_observation")
		run.assertNoPublication()
		phase1RequireObservationCount(t, run, 1)
		requireA2EmptyResult(t, run.finish("no_results", "zh-CN", slice3FinishRef{ObservationID: empty.ID}))
		phase1RequireObservationCount(t, run, 1)
	})
}

func TestPhase1A2RecommendationSelection(t *testing.T) {
	t.Run("R5_choose_three_from_four_verified_candidates", func(t *testing.T) {
		run := a2StartCandidateRun(t, "推荐北方家宴15元以内的正餐。")
		requireA2Description(t, run, "search_dishes", "candidate page", "Default 3, maximum 5")
		requireA2Description(t, run, "finish", "at most 3 dishes", "including alternatives", "never pad")
		refs := a2ReadCandidates(t, run, 1500, "15元以内", []string{"f2", "f3", "f4", "f5"})
		if got := run.finish("recommend", "zh-CN", refs[:3]...); got.Kind != "recommend" || len(got.Items) != 3 || len(got.Alternatives) != 0 {
			t.Fatalf("compliant selected recommendations were not published: %+v", got)
		}
	})
	t.Run("R6_one_eligible_dish_is_enough", func(t *testing.T) {
		run := a2StartCandidateRun(t, "推荐北方家宴10元以内的正餐。")
		refs := a2ReadCandidates(t, run, 1000, "10元以内", []string{"f2"})
		requireSlice3DishResult(t, run.finish("recommend", "zh-CN", refs...), "recommend", slice3Dish("r1", "f2"), 1000)
	})
	t.Run("R7_reject_hard_budget_override_and_unobserved_padding", func(t *testing.T) {
		run := a2StartCandidateRun(t, "推荐北方家宴10元以内的正餐。")
		refs := a2ReadCandidates(t, run, 1000, "10元以内", []string{"f2"})
		widened := run.tool("search_dishes", `{"purpose":"recommend","filter":{"restaurant_id":"r1","max_price_fen":1500},"limit":4}`)
		requireSlice3Receipt(t, "reject widening the hard budget", widened, "not_executed", "condition_not_authorized")
		attempt := []slice3FinishRef{
			refs[0],
			{ObservationID: refs[0].ObservationID, Entity: &catalog.Reference{RestaurantID: "r1", FoodID: "f3", VariantID: "f3:base"}},
			{ObservationID: refs[0].ObservationID, Entity: &catalog.Reference{RestaurantID: "r1", FoodID: "f4", VariantID: "f4:base"}},
		}
		padded := run.tool("finish", slice3Encode(t, map[string]any{"kind": "recommend", "locale": "zh-CN", "refs": attempt}))
		requireSlice3Receipt(t, "reject unobserved dishes above the budget", padded, "not_executed", "invalid_observation")
		run.assertNoPublication()
		phase1RequireObservationCount(t, run, 1)
		requireSlice3DishResult(t, run.finish("recommend", "zh-CN", refs...), "recommend", slice3Dish("r1", "f2"), 1000)
	})
}

func requireA2Description(t *testing.T, run *slice3Run, tool string, required ...string) string {
	t.Helper()
	got, ok := run.next.Request.Tools[tool]
	if !ok {
		t.Fatalf("SDK request is missing %s", tool)
	}
	description := got.Declaration().Description
	for _, text := range required {
		if !strings.Contains(description, text) {
			t.Errorf("SDK %s description is missing %q", tool, text)
		}
	}
	return description
}

func a2EmptyDishSearch(t *testing.T, run *slice3Run) slice3Receipt {
	t.Helper()
	empty := run.tool("search_dishes", `{"purpose":"discover","filter":{"q":"火星月岩饭"},
"intent":{"kind":"fact","source_input_seq":1,"clauses":[{"kind":"dish_keyword","value":"火星月岩饭","strength":"hard","quote":"火星月岩饭"}]}}`)
	requireSlice3Receipt(t, "executed current Fact with no match", empty, "empty", "")
	return empty
}

func requireA2EmptyResult(t *testing.T, got slice3Published) {
	t.Helper()
	if got.Kind != "no_results" || len(got.Items) != 0 || len(got.Alternatives) != 0 {
		t.Fatalf("unexpected no_results publication: %+v", got)
	}
}

func a2StartCandidateRun(t *testing.T, text string) *slice3Run {
	t.Helper()
	f := phase1Fixture(t, phase1A1CatalogSetup+`UPDATE food SET active=0 WHERE id NOT IN ('f2','f3','f4','f5');`)
	run := f.start(t, f.conversation(t), "a2-candidates", text)
	run.rawCatalog = true
	return run
}

func a2ReadCandidates(t *testing.T, run *slice3Run, cap int64, quote string, wantIDs []string) []slice3FinishRef {
	t.Helper()
	intent := remediationIntent{Kind: "recommend", Seq: 1,
		Clauses: []remediationClause{{"restaurant", "r1", "hard", "北方家宴"}},
		Budget:  &remediationBudget{Op: "lte", Quote: quote, Amount: &cap},
	}
	args := remediationSearch(intent, map[string]string{"restaurant_id": "r1"})
	args["limit"] = 4
	found := run.tool("search_dishes", slice3Encode(t, args))
	requireSlice3Receipt(t, "eligible budgeted candidates", found, "ok", "")
	page := slice3Decode[phase1SearchPage](t, found.Data)
	if page.Total != len(wantIDs) || len(page.Items) != len(wantIDs) {
		t.Fatalf("wrong candidate count, want %v: %s", wantIDs, found.Data)
	}
	remaining := make(map[string]bool, len(wantIDs))
	for _, id := range wantIDs {
		remaining[id] = true
	}
	var refs []slice3FinishRef
	for _, dish := range page.Items {
		if !remaining[dish.Ref.FoodID] || dish.Ref != slice3Dish("r1", dish.Ref.FoodID) || int64(dish.Price) > cap {
			t.Fatalf("unexpected or duplicate candidate: %+v", dish)
		}
		delete(remaining, dish.Ref.FoodID)
		refs = append(refs, slice3Select(found, dish.Ref))
	}
	return refs
}
