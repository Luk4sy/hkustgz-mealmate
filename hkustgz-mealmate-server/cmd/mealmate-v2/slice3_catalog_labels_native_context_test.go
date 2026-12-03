package main

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

// An input revision gates tool and publication authority. The same SDK Run
// retains earlier native receipts, including authorized Fact labels.
func TestPhase1LabelsNativeContextAAppendKeepsFactTextWithoutPublicationAuthority(t *testing.T) {
	f := phase1Fixture(t, phase1GuardLabelSetup)
	run := f.start(t, f.conversation(t), "fact-steered", "查土豆盖饭。")
	run.rawCatalog = true
	fact, factCallID, originalWire := phase1NativeReadLabeledFact(t, run)
	selected := slice3Dish("r1", "f2")
	staleProposal := slice3Encode(t, map[string]any{
		"kind": "recommend", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(fact, selected)},
	})

	catalogIntegrationJSON(t, f.server, "POST", run.path()+"/inputs", slice3Encode(t, map[string]string{
		"client_input_id": "append-recommend", "text": historicalTaskAInput,
	}), 202)
	stale := run.tool("finish", staleProposal)
	requireSlice3Receipt(t, "a proposal from the pre-Append model step is stale", stale, "not_executed", "input_changed")
	run.assertNoPublication()

	messages := run.next.Request.Messages
	if !slices.ContainsFunc(messages, func(message model.Message) bool {
		var input rt.Input
		return message.Role == model.RoleUser && json.Unmarshal([]byte(message.Content), &input) == nil &&
			input.Seq == 2 && input.Ticket != "" && input.Text == historicalTaskAInput
	}) {
		t.Fatal("the actual SDK request did not contain the appended recommendation input")
	}
	var native []map[string]any
	for _, message := range messages {
		if message.Role == model.RoleTool && message.ToolID == factCallID {
			native = append(native, slice3Decode[map[string]any](t, []byte(message.Content)))
		}
	}
	if len(native) != 1 || !reflect.DeepEqual(native[0], originalWire) {
		t.Fatalf("the appended recommendation request did not retain the exact native Fact receipt: %+v", native)
	}

	stale = run.tool("finish", staleProposal)
	requireSlice3Receipt(t, "the current step cannot publish from an older Fact before searching", stale, "not_executed", "input_changed")
	if stale.InputRev != 2 {
		t.Fatalf("expected an active revision 2 rejection, got %+v", stale)
	}
	run.assertNoPublication()

	query := strings.ReplaceAll(replaceBaselineScopedQuery, `"source_input_seq":1`, `"source_input_seq":2`)
	current := run.tool("search_dishes", query)
	if current.Status != "ok" || current.InputRev != 2 || current.ID == "" {
		t.Fatalf("the appended input did not establish a current recommendation Observation: %+v", current)
	}
	phase1NativeCheckRecommendation(t, current)

	stale = run.tool("finish", staleProposal)
	requireSlice3Receipt(t, "successful current recommendation lookup does not authorize an older Fact", stale, "not_executed", "input_changed")
	if stale.InputRev != 2 {
		t.Fatalf("expected the post-search rejection to bind active revision 2, got %+v", stale)
	}
	run.assertNoPublication()

	// The entity is identical in both proposals. The current recommendation
	// Observation is what permits the final publish.
	requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(current, selected)), "recommend", selected, 1000)
	phase1NativeCheckPublicViews(t, run)
}

func TestPhase1LabelsNativeContextBNewRunDoesNotInheritFactLabels(t *testing.T) {
	f := phase1Fixture(t, phase1GuardLabelSetup)
	conversation := f.conversation(t)
	selected := slice3Dish("r1", "f2")
	factRun := f.start(t, conversation, "fact", "查土豆盖饭。")
	factRun.rawCatalog = true
	fact, _, _ := phase1NativeReadLabeledFact(t, factRun)
	requireSlice3DishResult(t, factRun.finish("search", "zh-CN", slice3Select(fact, selected)), "search", selected, 1000)
	phase1NativeCheckPublicViews(t, factRun)

	run := f.start(t, conversation, "recommend-separate", historicalTaskAInput)
	run.rawCatalog = true
	phase1NativeCheckMessagesWithoutLabels(t, run.next.Request.Messages)
	current := run.tool("search_dishes", replaceBaselineScopedQuery)
	requireSlice3Receipt(t, "independent recommendation lookup", current, "ok", "")
	phase1NativeCheckRecommendation(t, current)
	phase1NativeCheckMessagesWithoutLabels(t, run.next.Request.Messages)

	stale := run.tool("finish", slice3Encode(t, map[string]any{
		"kind": "recommend", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(fact, selected)},
	}))
	requireSlice3Receipt(t, "a Fact from another Run cannot authorize publication", stale, "not_executed", "invalid_observation")
	run.assertNoPublication()
	requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(current, selected)), "recommend", selected, 1000)
	phase1NativeCheckPublicViews(t, run)
}

func phase1NativeReadLabeledFact(t *testing.T, run *slice3Run) (slice3Receipt, string, map[string]any) {
	t.Helper()
	callID := run.send("search_dishes", phase1FactSearch)
	run.next = nextCatalogRequest(t, run.fixture.provider)
	wire := run.next.toolReceipt(t, callID)
	fact := slice3Decode[slice3Receipt](t, []byte(slice3Encode(t, wire)))
	requireSlice3Receipt(t, "bound Fact", fact, "ok", "")
	page := slice3Decode[phase1SearchPage](t, fact.Data)
	ref := slice3Dish("r1", "f2")
	index := slices.IndexFunc(page.Items, func(item phase1Dish) bool { return item.Ref == ref })
	if index < 0 || page.Items[index].Price != 1000 {
		t.Fatalf("Fact receipt did not contain the selected fixture dish and price: %s", fact.Data)
	}
	phase1CheckLabels(t, "native Fact receipt", page.Items[index].Labels, phase1Labels{
		"cuisine":     {status: "recorded", value: "phase1-cuisine-canary"},
		"ingredients": {status: "recorded", value: "土豆、米饭或藜麦"},
		"spice_level": phase1Unknown,
	})
	phase1CheckNoPrivateLabelData(t, fact.Data)
	return fact, callID, wire
}

func phase1NativeCheckRecommendation(t *testing.T, receipt slice3Receipt) {
	t.Helper()
	phase1GuardNoLabel(t, "current recommendation tool receipt", receipt.Data)
	page := slice3Decode[preferenceSearchPage](t, receipt.Data)
	requirePreferenceBudget(t, page.Conditions, page.Items, 1500)
	if page.Conditions.RestaurantID != "r1" {
		t.Errorf("recommendation lost its current restaurant scope: %s", receipt.Data)
	}
}

func phase1NativeCheckMessagesWithoutLabels(t *testing.T, messages []model.Message) {
	t.Helper()
	for _, message := range messages {
		phase1GuardNoLabel(t, "independent SDK request", []byte(message.Content))
	}
}

func phase1NativeCheckPublicViews(t *testing.T, run *slice3Run) {
	t.Helper()
	conversation := "/api/v2/conversations/" + run.conversation
	for _, path := range []string{run.path(), run.path() + "/events", conversation + "/requests/" + run.clientID, conversation + "/messages"} {
		raw := catalogIntegrationRequest(t, run.fixture.server, "GET", path, "", 200)
		phase1GuardNoLabel(t, path, raw)
		if strings.Contains(string(raw), "土豆、米饭或藜麦") {
			t.Errorf("%s published the private Fact ingredient text", path)
		}
	}
}
