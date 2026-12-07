package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func TestPhase1BMenuFactAndHistoricalReadback(t *testing.T) {
	f := phase1Fixture(t, phase1VariantSetup+phase1LabelTable)
	conversation := f.conversation(t)
	current := f.start(t, conversation, "labels-from-menu", "What ingredients does the menu record for this dish?")
	current.rawCatalog = true
	search := current.tool("search_restaurants", `{"purpose":"discover","intent":{"kind":"fact","source_input_seq":1,"clauses":[]}}`)
	requireSlice3Receipt(t, "current Fact for menu", search, "ok", "")
	menu := current.tool("get_restaurant_menu", `{"restaurant_id":"r1"}`)
	requireSlice3Receipt(t, "current menu", menu, "ok", "")
	page := slice3Decode[struct {
		Groups []struct {
			Items []phase1Dish `json:"items"`
		} `json:"groups"`
	}](t, menu.Data)
	for _, group := range page.Groups {
		for _, dish := range group.Items {
			if dish.Ref.FoodID == "f2" {
				phase1CheckLabels(t, "menu labels for the selected food", dish.Labels, phase1F2Labels)
			}
		}
	}
	ref := catalog.Reference{RestaurantID: "r1", FoodID: "f2", VariantID: "f2:large"}
	result := current.publish(slice3Encode(t, map[string]any{
		"kind": "detail", "locale": "en", "refs": []slice3FinishRef{slice3Select(menu, ref)},
		"fact_fields": []string{"ingredients"},
	}))
	requireSlice3DishResult(t, result, "detail", ref, 1600)
	for _, phrase := range []string{"Main ingredients", "土豆、米饭或藜麦", "complete ingredient list"} {
		if !strings.Contains(result.Text, phrase) {
			t.Errorf("English answer missing %q: %q", phrase, result.Text)
		}
	}
	if strings.Contains(result.Text, "cuisine") || strings.Contains(result.Text, "粤菜") {
		t.Errorf("an unselected label appeared in the answer: %q", result.Text)
	}

	old := f.start(t, conversation, "shown-after-labels", "What did the previous large portion cost?")
	old.rawCatalog = true
	if !slices.ContainsFunc(old.next.Request.Messages, func(msg model.Message) bool {
		return msg.Role == model.RoleAssistant && strings.Contains(msg.Content, "土豆、米饭或藜麦")
	}) {
		t.Fatal("new Run did not retain the committed public answer")
	}
	for _, msg := range old.next.Request.Messages {
		if msg.Role == model.RoleTool || strings.Contains(msg.Content, "menu_labels") {
			t.Fatalf("new Run received a prior private receipt: %s", msg.Role)
		}
	}
	shown := old.tool("get_dish_details", slice3DetailArgs(t, ref, result.MessageID, "shown"))
	requireSlice3Receipt(t, "historical card remains readable", shown, "ok", "")
	phase1GuardNoLabel(t, "historical receipt", shown.Data)
	blocked := old.tool("finish", slice3Encode(t, map[string]any{
		"kind": "detail", "locale": "en", "refs": []slice3FinishRef{slice3Select(shown, ref)},
		"fact_fields": []string{"ingredients"},
	}))
	requireSlice3Receipt(t, "shown is not current label evidence", blocked, "not_executed", "invalid_observation")
	old.assertNoPublication()
	recovered := old.finish("detail", "en", slice3Select(shown, ref))
	requireSlice3DishResult(t, recovered, "detail", ref, 1600)
	if !strings.Contains(recovered.Text, "as shown") || strings.Contains(recovered.Text, "土豆、米饭或藜麦") {
		t.Fatalf("old card text semantics changed: %q", recovered.Text)
	}
}
