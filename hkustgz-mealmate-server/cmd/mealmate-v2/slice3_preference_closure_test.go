package main

import (
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func TestSlice3RestaurantExclusionDoesNotFallBack(t *testing.T) {
	f := newPreferenceFixture(t)
	conversation := f.conversation(t)
	firstDish, secondDish := slice3Dish("r1", "f2"), slice3Dish("r2", "f7")
	seedPreferenceLunch(t, f, conversation, "older-single", "15元以内选一份午饭。", 1500, "", "", firstDish, 1000)

	latest := f.start(t, conversation, "latest-multiple", "请从两家不同的店各推荐一道。")
	_, first, _ := preferenceSearch(t, latest, nil, "r1")
	_, second, _ := preferenceSearch(t, latest, nil, "r2")
	result := latest.finish("recommend", "zh-CN", first[firstDish], second[secondDish])
	if len(result.Items) != 2 || result.Items[0].Reference != firstDish || result.Items[1].Reference != secondDish {
		t.Fatalf("fixture needs a newer committed recommendation from both restaurants: %+v", result)
	}

	run := f.start(t, conversation, "exclude-ambiguous", "别去刚才那家。")
	changes := []preferenceChange{
		preferenceSet("max_price_fen", 1200),
		preferenceSet("excluded_restaurant_ids", "previous_recommendation_restaurant"),
	}
	receipt := run.tool("search_dishes", slice3Encode(t, preferenceDishArgs(changes, "")))
	requireSlice3Receipt(t, "latest result is ambiguous despite the older single-restaurant result", receipt,
		"not_executed", "ambiguous_restaurant_reference")
	requirePreferenceChanges(t, run, 0)
	run.assertNoPublication()
	publishPreferenceQuestion(t, run, "previous_restaurant_ambiguous", "zh-CN", "餐厅")
}

func TestSlice3ReplacementExclusionAcrossSearchAndFinish(t *testing.T) {
	f := newPreferenceFixture(t)
	conversation := f.conversation(t)
	seedPreferenceLunch(t, f, conversation, "older-r1", "15元以内选一份午饭。", 1500, "", "", slice3Dish("r1", "f2"), 1000)

	change := f.start(t, conversation, "exclude-r1", "换一家店，别去上次那家。")
	_, moved, _ := preferenceSearch(t, change, []preferenceChange{
		preferenceSet("excluded_restaurant_ids", "previous_recommendation_restaurant"),
	}, "")
	publishPreferenceDish(t, change, moved, slice3Dish("r2", "f7"), 900, "zh-CN")

	batch := f.start(t, conversation, "replacement", "再换一批，排除之前推荐的菜。")
	conditions, refs, dishes := preferenceSearch(t, batch, []preferenceChange{
		preferenceSet("excluded_food_ids", "previous_recommendations"),
	}, "")
	requireMealScope(t, conditions, "", "")
	requirePreferenceBudget(t, conditions, dishes, 1500)
	if conditions.Version != 1 || !slices.Equal(conditions.ExcludedRestaurants, []string{"r1"}) ||
		!slices.Equal(conditions.ExcludedFoods, []string{"f2", "f7"}) {
		t.Fatalf("replacement lost its inherited and newly applied exclusions: %+v", conditions)
	}
	for _, dish := range dishes {
		if dish.Ref.RestaurantID == "r1" || slices.Contains(conditions.ExcludedFoods, dish.Ref.FoodID) {
			t.Fatalf("dish search returned an excluded item: %+v", dish)
		}
	}

	restaurants := batch.tool("search_restaurants", `{"purpose":"recommend","limit":5}`)
	requireSlice3Receipt(t, "restaurant search after replacement", restaurants, "ok", "")
	found := slice3Decode[struct {
		Items      []catalog.Reference  `json:"items"`
		Conditions preferenceConditions `json:"effective_filters"`
	}](t, restaurants.Data)
	if len(found.Items) != 1 || found.Items[0].RestaurantID != "r2" || !reflect.DeepEqual(found.Conditions, conditions) {
		t.Fatalf("restaurant search diverged from this batch's dish search: %s", restaurants.Data)
	}

	// This dish is within budget and was never shown. Only its restaurant
	// excludes it, so the Finalizer cannot pass by checking food IDs alone.
	blocked := slice3Dish("r1", "f3")
	detail := batch.tool("get_dish_details", slice3DetailArgs(t, blocked, "", "current"))
	requireSlice3Detail(t, "allowed fact lookup on a different dish at the excluded restaurant", detail, blocked, 1200)
	rejected := batch.tool("finish", slice3Encode(t, map[string]any{
		"kind": "recommend", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(detail, blocked)},
	}))
	requireSlice3Receipt(t, "finalizer enforces the inherited restaurant exclusion", rejected,
		"not_executed", "invalid_observation")
	batch.assertNoPublication()
	publishPreferenceDish(t, batch, refs, slice3Dish("r2", "p-other"), 1100, "zh-CN")
	saved := requirePreferenceChanges(t, batch, 1, "excluded_food_ids")
	if !slices.Equal(saved.ExcludedRestaurants, conditions.ExcludedRestaurants) {
		t.Fatalf("committed batch changed the inherited restaurant exclusion: %+v", saved)
	}
}

func TestSlice3RestaurantExclusionMissingSourceDiagnostic(t *testing.T) {
	f := newPreferenceFixture(t)
	seedPreferenceLunch(t, f, f.conversation(t), "different-conversation", "午饭15元以内。", 1500, "", "", slice3Dish("r1", "f2"), 1000)

	run := f.start(t, f.conversation(t), "missing-source", "别去刚才那家。")
	receipt := run.tool("search_restaurants", slice3Encode(t, map[string]any{
		"purpose": "recommend",
		"changes": []preferenceChange{preferenceSet("excluded_restaurant_ids", "previous_recommendation_restaurant")},
	}))
	requireSlice3Receipt(t, "no committed recommendation in this conversation", receipt,
		"not_executed", "ambiguous_restaurant_reference")
	requirePreferenceChanges(t, run, 0)
	run.assertNoPublication()
	publishPreferenceQuestion(t, run, "previous_restaurant_ambiguous", "zh-CN", "餐厅")
}

func TestSlice3DialogueReadbacksAfterReopen(t *testing.T) {
	dir := t.TempDir()
	menu := filepath.Join(dir, "catalog.sqlite")
	createBootstrapCatalog(t, menu, slice3Menu)
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	args := appendCatalogArgs([]string{"-catalog-agent", "-db", filepath.Join(dir, "runtime.sqlite"),
		"-listen", "127.0.0.1:0", "-provider", "http://127.0.0.1:1/v1"}, menu, bootstrapSHA(t, menu))
	open := func(t *testing.T) *slice3Fixture {
		t.Helper()
		provider := &catalogTestModel{requests: make(chan catalogModelRequest, 8)}
		service, err := openDevelopmentService(t.Context(), args, func(string, string) model.Model { return provider })
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := service.close(); err != nil {
				t.Error(err)
			}
		})
		server := httptest.NewServer(service.server.Handler)
		server.Client().Timeout = 5 * time.Second
		t.Cleanup(server.Close)
		return &slice3Fixture{service: service, server: server, provider: provider}
	}

	const clientID = "dialogue-restart"
	var conversation, runID string
	var beforeSnapshot, beforeHistory map[string]any
	if !t.Run("commit_clarification", func(t *testing.T) {
		f := open(t)
		conversation = f.conversation(t)
		run := f.start(t, conversation, clientID, "预算可以提高两块吗？")
		publishPreferenceQuestion(t, run, "budget_base_missing", "zh-CN", "预算")
		runID = run.id
		beforeSnapshot = catalogIntegrationJSON(t, f.server, "GET", run.path(), "", 200)
		beforeHistory = catalogIntegrationJSON(t, f.server, "GET", "/api/v2/conversations/"+conversation+"/messages", "", 200)
	}) {
		return
	}
	t.Run("reopened", func(t *testing.T) {
		f := open(t)
		run := &slice3Run{t: t, fixture: f, conversation: conversation, id: runID, clientID: clientID, calls: 1}
		afterSnapshot := catalogIntegrationJSON(t, f.server, "GET", run.path(), "", 200)
		afterHistory := catalogIntegrationJSON(t, f.server, "GET", "/api/v2/conversations/"+conversation+"/messages", "", 200)
		if !reflect.DeepEqual(beforeSnapshot, afterSnapshot) || !reflect.DeepEqual(beforeHistory, afterHistory) {
			t.Fatalf("restart changed the committed clarification: Snapshot %v -> %v, History %v -> %v",
				beforeSnapshot, afterSnapshot, beforeHistory, afterHistory)
		}
		recovered := run.readCommitted(afterSnapshot)
		if recovered.Kind != "clarify" || len(recovered.Items) != 0 || len(recovered.Alternatives) != 0 {
			t.Fatalf("restart changed the clarification shape: %+v", recovered)
		}
		select {
		case request := <-f.provider.requests:
			close(request.Reply)
			t.Fatal("reading a committed clarification invoked the model")
		default:
		}
	})
}
