package main

import (
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

const phase1A1CatalogSetup = phase1LabelTable + `
UPDATE restaurant SET name='北方家宴' WHERE id='r1';
UPDATE food SET name='宫爆鸡丁' WHERE id IN ('f2','f7');
UPDATE food_menu_labels SET cuisine='川菜',ingredients='鸡肉、花生',spice_level='辣' WHERE food_id='f2';
UPDATE food_menu_labels SET ingredients='猪肉、米饭',spice_level='不辣' WHERE food_id='f3';
UPDATE food_menu_labels SET ingredients='鸡肉、米饭',spice_level='不辣' WHERE food_id='f4';
`

const phase1A1UnboundRestaurant = `{"purpose":"discover","filter":{"q":"北方家宴"}}`
const phase1A1BoundRestaurant = `{"purpose":"discover","filter":{"q":"北方家宴"},"intent":{"kind":"fact","source_input_seq":1,"clauses":[]}}`

// The controlled Model supplies each proposal below. These cases verify the
// HTTP/SDK tool contract and Go settlement, independently of language accuracy.
func TestPhase1A1ControlledCatalogRoutes(t *testing.T) {
	t.Run("A_unbound_lookup_then_hard_taste_clarification", func(t *testing.T) {
		run := phase1A1Start(t, "帮我推荐北方家宴不辣的菜。")
		_, id := phase1A1ResolveRestaurant(t, run, phase1A1UnboundRestaurant, false)
		intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
			{"restaurant", id, "hard", "北方家宴"},
			{"exclude_taste", "辣", "hard", "不辣"},
		}}
		blocked := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
		requireSlice3Receipt(t, "a recorded spice label cannot verify a hard taste condition", blocked, "not_executed", "taste_or_method_unverified")
		phase1RequireObservationCount(t, run, 1)
		run.assertNoPublication()
		phase1A1RequireQuestion(t, run, "taste_or_method_unverified", "口味")
		t.Logf("hard taste receipt: %s/%s", blocked.Status, blocked.Code)
	})

	t.Run("B_bound_fact_can_finish_restaurant_search", func(t *testing.T) {
		run := phase1A1Start(t, "北方家宴有哪些餐厅？")
		observation, id := phase1A1ResolveRestaurant(t, run, phase1A1BoundRestaurant, true)
		ref := catalog.Reference{RestaurantID: id}
		result := run.finish("search", "zh-CN", slice3Select(observation, ref))
		if result.Kind != "search" || len(result.Items) != 1 || result.Items[0].Reference != ref || result.Items[0].Name != "北方家宴" {
			t.Fatalf("Fact restaurant list published the wrong result: %+v", result)
		}
	})

	t.Run("C_scoped_dish_fact_returns_exact_private_labels", func(t *testing.T) {
		run := phase1A1Start(t, "北方家宴的宫爆鸡丁在目录里标了哪些主要食材？")
		_, id := phase1A1ResolveRestaurant(t, run, phase1A1UnboundRestaurant, false)
		intent := remediationIntent{Kind: "fact", Seq: 1, Clauses: []remediationClause{
			{"restaurant", id, "hard", "北方家宴"},
			{"dish_keyword", "宫爆鸡丁", "hard", "宫爆鸡丁"},
		}}
		args := map[string]any{"purpose": "discover", "filter": map[string]string{"q": "宫爆鸡丁", "restaurant_id": id}, "intent": intent}
		fact := run.tool("search_dishes", slice3Encode(t, args))
		requireSlice3Receipt(t, "scoped Fact dish search", fact, "ok", "")
		page := slice3Decode[phase1SearchPage](t, fact.Data)
		ref := slice3Dish("r1", "f2")
		if page.Total != 1 || len(page.Items) != 1 || page.Items[0].Ref != ref || page.Items[0].Price != 1000 {
			t.Fatalf("Fact search did not identify the exact dish at its fixture price: %s", fact.Data)
		}
		phase1CheckLabels(t, "specific Fact dish", page.Items[0].Labels, phase1Labels{
			"cuisine":     {status: "recorded", value: "川菜"},
			"ingredients": {status: "recorded", value: "鸡肉、花生"},
			"spice_level": {status: "recorded", value: "辣"},
		})
		phase1CheckNoPrivateLabelData(t, fact.Data)
		result := run.finish("search", "zh-CN", slice3Select(fact, ref))
		requireSlice3DishResult(t, result, "search", ref, 1000)
		phase1NativeCheckPublicViews(t, run)
		if strings.Contains(result.Text, "鸡肉、花生") {
			t.Fatalf("the A1 route changed the existing public result: %+v", result)
		}
	})

	t.Run("D_invalid_display_name_recovers_through_unbound_lookup", func(t *testing.T) {
		run := phase1A1Start(t, "帮我推荐北方家宴15元以内的正餐。")
		bad := run.tool("search_restaurants", `{"purpose":"discover","filter":{"q":"北方家宴"},
"intent":{"kind":"fact","source_input_seq":1,"clauses":[{"kind":"restaurant","value":"北方家宴","strength":"hard","quote":"北方家宴"}]}}`)
		requireSlice3Receipt(t, "restaurant display name is not a stable ID", bad, "not_executed", "invalid_restaurant_id")
		remediationRequireNoEvidence(t, run)
		t.Logf("invalid display-name receipt: %s/%s", bad.Status, bad.Code)

		_, id := phase1A1ResolveRestaurant(t, run, phase1A1UnboundRestaurant, false)
		intent := remediationIntent{Kind: "recommend", Seq: 1,
			Clauses: []remediationClause{{"restaurant", id, "hard", "北方家宴"}},
			Budget:  &remediationBudget{Op: "lte", Amount: remediationFen(1500), Quote: "15元以内"},
		}
		current := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
		requireSlice3Receipt(t, "unbound resolution leaves room for the correct Recommend intent", current, "ok", "")
		phase1NativeCheckRecommendation(t, current)
		ref := slice3Dish(id, "f2")
		requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(current, ref)), "recommend", ref, 1000)
		phase1NativeCheckPublicViews(t, run)
	})

	t.Run("E_bound_fact_prevents_same_input_recommend_rebinding", func(t *testing.T) {
		run := phase1A1Start(t, "北方家宴有哪些餐厅？顺便帮我推荐一道正餐。")
		fact, id := phase1A1ResolveRestaurant(t, run, phase1A1BoundRestaurant, true)
		intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{{"restaurant", id, "hard", "北方家宴"}}}
		got := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
		requireSlice3Receipt(t, "a correct stable ID does not allow same-revision rebinding", got, "not_executed", "intent_conflict")
		phase1RequireObservationCount(t, run, 1)
		run.assertNoPublication()
		t.Logf("same-input rebinding receipt: %s/%s", got.Status, got.Code)
		ref := catalog.Reference{RestaurantID: id}
		result := run.finish("search", "zh-CN", slice3Select(fact, ref))
		if result.Kind != "search" || len(result.Items) != 1 || result.Items[0].Reference != ref {
			t.Fatalf("rejected Recommend changed the original accepted Fact publication: %+v", result)
		}
	})

	t.Run("F_pork_exclusion_cannot_publish_using_partial_ingredients", func(t *testing.T) {
		run := phase1A1Start(t, "不吃猪肉，帮我推荐一道菜。")
		intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{{"exclude_ingredient", "猪肉", "hard", "不吃猪肉"}}}
		blocked := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
		requireSlice3Receipt(t, "partial ingredient labels cannot prove pork absence", blocked, "not_executed", "ingredients_unverified")
		attempt := run.tool("finish", slice3Encode(t, map[string]any{
			"kind": "recommend", "locale": "zh-CN", "refs": []slice3FinishRef{{ObservationID: "unsupported", Entity: &catalog.Reference{
				RestaurantID: "r1", FoodID: "f4", VariantID: "f4:base",
			}}},
		}))
		requireSlice3Receipt(t, "unsupported recommendation cannot bypass the hard exclusion", attempt, "not_executed", "ingredients_unverified")
		remediationRequireNoEvidence(t, run)
		publishPreferenceQuestion(t, run, "ingredients_unverified", "zh-CN", "食材")
		t.Logf("hard ingredient receipts: %s/%s and %s/%s", blocked.Status, blocked.Code, attempt.Status, attempt.Code)
	})

	t.Run("G_missing_ingredient_fact_clarifies_without_a_card", func(t *testing.T) {
		run := phase1A1Start(t, "我对花生过敏，蘑菇盖饭能确定完全不含花生吗？")
		scopedFact := run.tool("search_dishes", `{"purpose":"discover","filter":{"q":"蘑菇盖饭"},
"intent":{"kind":"fact","source_input_seq":1,"clauses":[{"kind":"dish_keyword","value":"蘑菇盖饭","strength":"hard","quote":"蘑菇盖饭"}]}}`)
		requireSlice3Receipt(t, "factual ingredient lookup", scopedFact, "ok", "")
		page := slice3Decode[phase1SearchPage](t, scopedFact.Data)
		if len(page.Items) != 1 || page.Items[0].Ref != slice3Dish("r1", "f5") {
			t.Fatalf("wrong dish returned by Fact search: %s", scopedFact.Data)
		}
		phase1CheckLabels(t, "the missing ingredient record remains unknown", page.Items[0].Labels, phase1UnknownLabels)
		run.assertNoPublication()
		phase1A1RequireQuestion(t, run, "ingredients_unverified", "食材")
	})
}

func phase1A1Start(t *testing.T, input string) *slice3Run {
	t.Helper()
	f := phase1Fixture(t, phase1A1CatalogSetup)
	run := f.start(t, f.conversation(t), "a1", input)
	run.rawCatalog = true
	t.Cleanup(func() { t.Logf("controlled model proposals: %d", run.calls) })
	return run
}

func phase1A1ResolveRestaurant(t *testing.T, run *slice3Run, args string, bound bool) (slice3Receipt, string) {
	t.Helper()
	got := run.tool("search_restaurants", args)
	requireSlice3Receipt(t, "resolve restaurant by name", got, "ok", "")
	page := slice3Decode[struct {
		Items []struct {
			ID   string `json:"restaurant_id"`
			Name string `json:"name"`
		} `json:"items"`
	}](t, got.Data)
	if len(page.Items) != 1 || page.Items[0].ID != "r1" || page.Items[0].Name != "北方家宴" {
		t.Fatalf("name resolution did not return the fixture's stable restaurant ID: %s", got.Data)
	}
	var binding string
	if err := run.fixture.service.runtimeDB.QueryRowContext(t.Context(), `
SELECT COALESCE(json_extract(scope_json,'$.intent_sha256'),'') FROM v2_catalog_observation WHERE run_id=? AND id=?`, run.id, got.ID).Scan(&binding); err != nil || (binding != "") != bound {
		t.Fatalf("restaurant Observation binding = %q, expected bound=%t, error=%v", binding, bound, err)
	}
	phase1GuardNoLabel(t, "restaurant search receipt", got.Data)
	return got, page.Items[0].ID
}

func phase1A1RequireQuestion(t *testing.T, run *slice3Run, code, topic string) {
	t.Helper()
	result := run.publish(slice3Encode(t, preferenceDialogue(code, "zh-CN", 1)))
	if result.Kind != "clarify" || len(result.Items) != 0 || len(result.Alternatives) != 0 || !strings.Contains(result.Text, topic) {
		t.Fatalf("expected an evidence-gap clarification without cards: %+v", result)
	}
	requireClarificationUnchangedState(t, run)
	phase1NativeCheckPublicViews(t, run)
}
