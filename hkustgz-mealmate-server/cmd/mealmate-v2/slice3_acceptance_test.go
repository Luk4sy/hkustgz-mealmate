package main

import (
	"slices"
	"strings"
	"testing"
)

func TestSlice3SDKAdvertisesSequentialHistoricalComparison(t *testing.T) {
	f := newSlice3Fixture(t)
	run := f.start(t, f.conversation(t), "compare-schema", "刚才第二道菜和第四道菜有什么区别？")
	tools := run.next.Request.Tools
	finish := tools["finish"].Declaration().InputSchema.Properties
	compare := finish["comparison"].Properties["dimensions"].Items
	if !slices.Equal(compare.Enum, []any{"price", "restaurant", "variant", "category", "hours"}) {
		t.Errorf("the SDK exposed dimensions the Finalizer rejects: %v", compare.Enum)
	}
	if !slices.Equal(finish["reason_codes"].Items.Enum, []any{"budget", "main_meal", "name", "restaurant", "category", "hours"}) {
		t.Errorf("the SDK exposed reason codes the Finalizer rejects: %v", finish["reason_codes"].Items.Enum)
	}

	details := tools["get_dish_details"].Declaration()
	if !strings.Contains(details.Description, "wait for its receipt") {
		t.Error("historical comparison tool does not tell the model to wait before querying the next card")
	}
	asOf := details.InputSchema.Properties["as_of"]
	if !strings.Contains(asOf.Description, "comparing previously displayed cards") {
		t.Error("historical comparison tool does not explain when to use shown")
	}
	if !strings.Contains(asOf.Description, "without asking for a fresh price") {
		t.Error("price lookups on a prior card have no default shown-versus-current rule")
	}
	search := tools["search_dishes"].Declaration()
	if !strings.Contains(search.Description, "if the dish is within the current meal scope") {
		t.Error("a one-off price-cap check must respect the distinction from inherited meal conditions")
	}
}
