package main

import (
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

func TestSlice3RemediationIndependentFactScope(t *testing.T) {
	dir := t.TempDir()
	runtimePath := filepath.Join(dir, "runtime.sqlite")
	before := filepath.Join(dir, "before.sqlite")
	after := filepath.Join(dir, "after.sqlite")
	const setup = preferenceMenuSetup + "UPDATE food_variants SET price_fen=2000 WHERE id='f7:base';"
	var conversation string

	if !t.Run("unrestricted_list_and_explicit_dish_filters", func(t *testing.T) {
		f := openSlice3HistoryFixture(t, runtimePath, before, setup)
		conversation = f.conversation(t)
		base, _ := seedPreferenceLunch(t, f, conversation, "meal", "沙县小吃午饭最多15元。",
			1500, "", "r1", slice3Dish("r1", "f2"), 1000)
		beforeFact, beforeChanges := preferenceState(t, base)

		list := f.start(t, conversation, "school-restaurants", "学校目前有什么餐厅？")
		list.rawCatalog = true
		found := list.tool("search_restaurants", `{"purpose":"discover","intent":{"kind":"fact","source_input_seq":1,"clauses":[]}}`)
		requireSlice3Receipt(t, "first independent restaurant search", found, "ok", "")
		scope := slice3Decode[preferenceSearchPage](t, found.Data).Conditions
		if scope.Budget != nil || scope.RestaurantID != "" || scope.At != "" {
			t.Fatalf("standalone discovery inherited the prior task scope: %s", found.Data)
		}
		refs := reviewRestaurantSearchRefs(t, found)
		requireReviewRestaurantResult(t, list.finish("search", "zh-CN", refs...), refs)
		requirePreferenceChanges(t, list, 0)
		if list.calls != 2 {
			t.Fatalf("the first list query should directly support finalization: calls=%d", list.calls)
		}

		dish := f.start(t, conversation, "independent-dish", "查兰州拉面的土豆盖饭，看看有没有21元以内的规格。")
		dish.rawCatalog = true
		receipt := dish.tool("search_dishes", `{"purpose":"discover","filter":{"q":"土豆盖饭","max_price_fen":2100},
			"intent":{"kind":"fact","source_input_seq":1,"clauses":[
			 {"kind":"restaurant","value":"r2","strength":"hard","quote":"兰州拉面"},
			 {"kind":"dish_keyword","value":"土豆盖饭","strength":"hard","quote":"土豆盖饭"}]}}`)
		requireSlice3Receipt(t, "standalone dish fact search with its own scope", receipt, "ok", "")
		page := slice3Decode[preferenceSearchPage](t, receipt.Data)
		want := slice3Dish("r2", "f7")
		if page.Conditions.Budget == nil || *page.Conditions.Budget != 2100 ||
			page.Conditions.RestaurantID != "r2" || page.Conditions.Query != "土豆盖饭" ||
			page.Conditions.At != "" || page.Total != 1 || len(page.Items) != 1 ||
			page.Items[0].Ref != want || page.Items[0].Price == nil || *page.Items[0].Price != 2000 {
			t.Fatalf("dish facts did not use the current query's explicit filters: %s", receipt.Data)
		}
		requireSlice3DishResult(t, dish.finish("search", "zh-CN", slice3Select(receipt, want)), "search", want, 2000)
		requirePreferenceChanges(t, dish, 0)

		saved, changes := preferenceState(t, base)
		if !reflect.DeepEqual(beforeFact, saved) || !slices.Equal(beforeChanges, changes) ||
			saved.RestaurantID != "r1" || saved.Budget == nil || *saved.Budget != 1500 || saved.At != preferenceLunchUTC {
			t.Fatalf("fact queries modified the saved task: %+v", saved)
		}
	}) {
		return
	}

	t.Run("restart_and_recommend_with_original_scope", func(t *testing.T) {
		f := openSlice3HistoryFixture(t, runtimePath, after, setup)
		if bootstrapSHA(t, before) != bootstrapSHA(t, after) {
			t.Fatal("reopened fixture must use the same Catalog digest")
		}
		run := f.start(t, conversation, "continue-meal", "按原条件再推荐一道。")
		run.rawCatalog = true
		intent := remediationIntent{Kind: "recommend", Seq: 1}
		got := run.tool("search_dishes", slice3Encode(t, remediationSearch(intent, nil)))
		requireSlice3Receipt(t, "recommendation after reopening task", got, "ok", "")
		page := slice3Decode[preferenceSearchPage](t, got.Data)
		requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
		requireMealScope(t, page.Conditions, "r1", "")
		if slices.ContainsFunc(page.Items, func(item preferenceCandidate) bool { return item.Ref.RestaurantID != "r1" }) {
			t.Fatalf("independent fact search changed the later task's restaurant: %s", got.Data)
		}
		want := slice3Dish("r1", "f2")
		requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(got, want)), "recommend", want, 1000)
	})
}

func TestSlice3RemediationBoundFactCompareIgnoresTaskExclusions(t *testing.T) {
	f := newPreferenceFixture(t)
	conversation := f.conversation(t)
	_, _ = seedPreferenceLunch(t, f, conversation, "prior", "兰州拉面午饭最多15元。",
		1500, "", "r2", slice3Dish("r2", "f7"), 900)
	priorScope := f.start(t, conversation, "exclude", "不要上一家，换成沙县小吃。")
	priorScope.rawCatalog = true
	intent := remediationIntent{Kind: "recommend", Seq: 1, Clauses: []remediationClause{
		{"exclude_previous_restaurant", "previous_recommendation_restaurant", "hard", "不要上一家"},
		{"restaurant", "r1", "hard", "沙县小吃"},
	}}
	args := remediationSearch(intent, nil, preferenceSet("excluded_restaurant_ids", "previous_recommendation_restaurant"))
	res := priorScope.tool("search_dishes", slice3Encode(t, args))
	requireSlice3Receipt(t, "recommendation with an excluded restaurant", res, "ok", "")
	ref := slice3Dish("r1", "f2")
	requireSlice3DishResult(t, priorScope.finish("recommend", "zh-CN", slice3Select(res, ref)), "recommend", ref, 1000)
	task := requirePreferenceChanges(t, priorScope, 1, "excluded_restaurant_ids", "restaurant_id")
	if !slices.Equal(task.ExcludedRestaurants, []string{"r2"}) {
		t.Fatalf("test task did not save the exclusion: %+v", task)
	}

	run := f.start(t, conversation, "compare-facts", "比较沙县小吃和兰州拉面两家餐厅。")
	run.rawCatalog = true
	found := run.tool("search_restaurants", `{"purpose":"discover","restaurant_ids":["r1","r2"],
		"intent":{"kind":"fact","source_input_seq":1,"clauses":[]}}`)
	requireSlice3Receipt(t, "bound factual comparison can look up both explicit restaurants", found, "ok", "")
	data := slice3Decode[struct {
		Items []struct {
			RestaurantID string `json:"restaurant_id"`
		} `json:"items"`
	}](t, found.Data)
	if len(data.Items) != 2 {
		t.Fatalf("comparison search lost the formerly excluded restaurant: %s", found.Data)
	}
	refs := []slice3FinishRef{
		slice3Select(found, catalog.Reference{RestaurantID: "r1"}),
		slice3Select(found, catalog.Reference{RestaurantID: "r2"}),
	}
	published := run.publish(slice3Encode(t, map[string]any{"kind": "compare", "locale": "zh-CN", "refs": refs,
		"comparison": map[string]any{"dimensions": []string{"restaurant"}}}))
	if published.Kind != "compare" || len(published.Items) != 2 ||
		published.Items[0].RestaurantID != "r1" || published.Items[1].RestaurantID != "r2" {
		t.Fatalf("bound factual comparison did not retain both current references: %+v", published)
	}
	requirePreferenceChanges(t, run, 0)
	requirePreferenceChanges(t, priorScope, 1, "excluded_restaurant_ids", "restaurant_id")
}
