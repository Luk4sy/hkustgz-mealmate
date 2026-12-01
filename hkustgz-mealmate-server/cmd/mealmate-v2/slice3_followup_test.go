package main

import (
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

type finishCorrectionCase struct {
	field, id, tool, purpose, requiredPurpose string
	tools                                     []string
	hint                                      string
}

func requireFinishCorrection(t *testing.T, run *slice3Run, proposal map[string]any, want finishCorrectionCase) {
	t.Helper()
	callID := run.send("finish", slice3Encode(t, proposal))
	run.next = nextCatalogRequest(t, run.fixture.provider)
	wire := run.next.toolReceipt(t, callID)
	receipt := slice3Decode[struct {
		slice3Receipt
		Correction *struct {
			Field           string   `json:"field"`
			RejectedObsID   string   `json:"rejected_obs_id"`
			ObservedTool    string   `json:"observed_tool"`
			ObservedPurpose string   `json:"observed_purpose"`
			RequiredTools   []string `json:"required_tools"`
			RequiredPurpose string   `json:"required_purpose"`
			Hint            string   `json:"hint"`
		} `json:"correction"`
	}](t, []byte(slice3Encode(t, wire)))
	requireSlice3Receipt(t, "finish with wrong observation", receipt.slice3Receipt, "not_executed", "invalid_observation")
	run.assertNoPublication()
	correction := receipt.Correction
	if correction == nil || correction.Field != want.field || correction.RejectedObsID != want.id ||
		correction.ObservedTool != want.tool || correction.ObservedPurpose != want.purpose ||
		correction.RequiredPurpose != want.requiredPurpose || !slices.Equal(correction.RequiredTools, want.tools) ||
		!strings.Contains(correction.Hint, want.hint) {
		t.Fatalf("the next SDK request lacks the exact recovery instruction: %+v", wire)
	}
}

func TestSlice3FollowupCorrectsMenuSearchInSameRun(t *testing.T) {
	f := newSlice3Fixture(t)
	run := f.start(t, f.conversation(t), "restaurant-menu", "帮我看看沙县小吃有什么可以吃的。")
	restaurant := catalog.Reference{RestaurantID: "r1"}
	found := run.tool("search_restaurants", `{"purpose":"discover","filter":{"q":"沙县小吃"}}`)
	requireSlice3Receipt(t, "find restaurant", found, "ok", "")
	menu := run.tool("get_restaurant_menu", slice3Encode(t, map[string]any{
		"ref": map[string]string{"obs_id": found.ID, "restaurant_id": restaurant.RestaurantID},
	}))
	requireSlice3Receipt(t, "read its menu", menu, "ok", "")
	requireFinishCorrection(t, run, map[string]any{
		"kind": "search", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(menu, restaurant)},
	}, finishCorrectionCase{"refs[0]", menu.ID, "get_restaurant_menu", "", "",
		[]string{"search_dishes", "search_restaurants"}, "finish detail"})

	// Even when the model chooses the repaired result kind, a dish from the
	// other restaurant cannot be substituted by its matching display name.
	wrong := slice3Dish("r2", "f7")
	rejected := run.tool("finish", slice3Encode(t, map[string]any{
		"kind": "detail", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(menu, wrong)},
	}))
	requireSlice3Receipt(t, "foreign restaurant dish", rejected, "not_executed", "invalid_observation")
	run.assertNoPublication()

	good := slice3Dish("r1", "f2")
	result := run.finish("detail", "zh-CN", slice3Select(menu, good))
	requireSlice3DishResult(t, result, "detail", good, 1000)
	if result.Items[0].Name != "土豆盖饭" || run.calls != 5 {
		t.Fatalf("expected the original menu item in five model calls: %+v, %d", result, run.calls)
	}
}

func TestSlice3FollowupIdentifiesDishDetailAndSearchEvidence(t *testing.T) {
	f := newSlice3Fixture(t)
	run := f.start(t, f.conversation(t), "detail-source", "请查一下沙县的土豆盖饭。")
	good := slice3Dish("r1", "f2")
	found := run.tool("search_dishes", `{"purpose":"discover","filter":{"q":"土豆盖饭","restaurant_id":"r1"}}`)
	requireSlice3Receipt(t, "find dish", found, "ok", "")
	requireFinishCorrection(t, run, map[string]any{
		"kind": "detail", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(found, good)},
	}, finishCorrectionCase{"refs[0]", found.ID, "search_dishes", "discover", "",
		[]string{"get_dish_details", "get_restaurant_menu"}, "get_dish_details"})

	details := run.tool("get_dish_details", slice3DetailArgs(t, good, "", "current"))
	requireSlice3Detail(t, "read exact dish", details, good, 1000)
	requireFinishCorrection(t, run, map[string]any{
		"kind": "search", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(details, good)},
	}, finishCorrectionCase{"refs[0]", details.ID, "get_dish_details", "", "",
		[]string{"search_dishes", "search_restaurants"}, "finish detail"})
	requireSlice3DishResult(t, run.finish("detail", "zh-CN", slice3Select(details, good)), "detail", good, 1000)
}

func TestSlice3FollowupCorrectsAlternativeReferenceWithoutNewQuery(t *testing.T) {
	f := newSlice3Fixture(t)
	run := f.start(t, f.conversation(t), "ordinary-alternative", "在沙县十五元以内有什么可以吃的？")
	observed := run.tool("search_dishes", slice3SetBudget)
	requireSlice3Receipt(t, "ordinary recommendation evidence", observed, "ok", "")
	good := slice3Dish("r1", "f2")
	requireFinishCorrection(t, run, map[string]any{
		"kind": "recommend", "locale": "zh-CN", "refs": []slice3FinishRef{slice3Select(observed, good)},
		"alternative_refs": []slice3FinishRef{slice3Select(observed, slice3Dish("r1", "f3"))},
	}, finishCorrectionCase{"alternative_refs[0]", observed.ID, "search_dishes", "recommend", "alternatives",
		[]string{"search_dishes", "search_restaurants"}, "Omit alternative_refs"})
	requireSlice3DishResult(t, run.finish("recommend", "zh-CN", slice3Select(observed, good)), "recommend", good, 1000)
	if run.calls != 3 {
		t.Fatalf("existing evidence should be reusable without new Catalog search: %d calls", run.calls)
	}
}

func TestSlice3FollowupFailedRunReadbacksAfterReopen(t *testing.T) {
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
		t.Cleanup(server.Close)
		return &slice3Fixture{service: service, server: server, provider: provider}
	}

	const userText = "帮我看看沙县小吃有什么可以吃的。"
	var conversation, failedID, completedMessage string
	var stored map[string]any
	check := func(t *testing.T, f *slice3Fixture) map[string]any {
		t.Helper()
		path := "/api/v2/runs/" + failedID
		conversationPath := "/api/v2/conversations/" + conversation
		snapshot := catalogIntegrationJSON(t, f.server, "GET", path, "", 200)
		locate := catalogIntegrationJSON(t, f.server, "GET", conversationPath+"/requests/failed-menu", "", 200)
		if !reflect.DeepEqual(snapshot, locate) || snapshot["status"] != "failed" ||
			snapshot["error_code"] != "runner_failed" || snapshot["model_calls"] != float64(8) {
			t.Fatalf("terminal readback mismatch: snapshot=%+v locate=%+v", snapshot, locate)
		}
		for _, key := range []string{"recommendation_result", "message_id", "text"} {
			if _, found := snapshot[key]; found {
				t.Fatalf("failed snapshot unexpectedly contains %q: %+v", key, snapshot)
			}
		}
		conversationInfo := catalogIntegrationJSON(t, f.server, "GET", conversationPath, "", 200)
		if conversationInfo["latest_run_id"] != failedID || conversationInfo["latest_run_status"] != "failed" {
			t.Fatalf("conversation cannot find its last failure: %+v", conversationInfo)
		}
		history := catalogIntegrationJSON(t, f.server, "GET", conversationPath+"/messages", "", 200)["messages"].([]any)
		if len(history) != 3 {
			t.Fatalf("expected a successful turn and preserved failed input, got %+v", history)
		}
		success := history[1].(map[string]any)
		if success["id"] != completedMessage || success["role"] != "assistant" || success["recommendation_result"] == nil {
			t.Fatalf("old successful result was lost: %+v", history)
		}
		input := history[2].(map[string]any)
		if input["run_id"] != failedID || input["role"] != "user" || input["text"] != userText ||
			input["delivery_state"] != "response_received" || input["recommendation_result"] != nil {
			t.Fatalf("History misrepresented failed input: %+v", input)
		}
		stream := string(catalogIntegrationRequest(t, f.server, "GET", path+"/events", "", 200))
		errorAt, doneAt := strings.Index(stream, "event: error"), strings.Index(stream, "event: done")
		if errorAt < 0 || doneAt <= errorAt || !strings.Contains(stream, `"code":"runner_failed"`) ||
			!strings.Contains(stream, `"status":"failed"`) || strings.Contains(stream, "event: result") {
			t.Fatalf("wrong failed SSE replay: %s", stream)
		}
		var results, invocations int
		err := f.service.runtimeDB.QueryRowContext(t.Context(), `
SELECT (SELECT count(*) FROM v2_recommendation_result WHERE run_id=?),
       (SELECT count(DISTINCT invocation_id) FROM v2_model WHERE run_id=?)`, failedID, failedID).
			Scan(&results, &invocations)
		if err != nil || results != 0 || invocations != 1 {
			t.Fatalf("failed Run stored results=%d invocations=%d err=%v", results, invocations, err)
		}
		return snapshot
	}

	if !t.Run("settled", func(t *testing.T) {
		f := open(t)
		conversation = f.conversation(t)
		success := f.start(t, conversation, "prior-success", "先找一碗土豆盖饭。")
		ref := slice3Dish("r1", "f2")
		found := success.tool("get_dish_details", slice3DetailArgs(t, ref, "", "current"))
		requireSlice3Detail(t, "prior committed dish", found, ref, 1000)
		completedMessage = success.finish("detail", "zh-CN", slice3Select(found, ref)).MessageID
		failed := f.start(t, conversation, "failed-menu", userText)
		failedID = failed.id
		menu := failed.tool("get_restaurant_menu", `{"restaurant_id":"r1"}`)
		requireSlice3Receipt(t, "menu", menu, "ok", "")
		wrong := slice3Encode(t, map[string]any{"kind": "search", "locale": "zh-CN",
			"refs": []slice3FinishRef{slice3Select(menu, catalog.Reference{RestaurantID: "r1"})}})
		for failed.calls < 7 {
			rejected := failed.tool("finish", wrong)
			requireSlice3Receipt(t, "wrong search", rejected, "not_executed", "invalid_observation")
		}
		failed.send("finish", wrong)
		catalogIntegrationRequest(t, f.server, "GET", failed.path()+"/events", "", 200)
		stored = check(t, f)
	}) {
		return
	}
	t.Run("reopened", func(t *testing.T) {
		f := open(t)
		if actual := check(t, f); !reflect.DeepEqual(stored, actual) {
			t.Fatalf("restart changed terminal semantics: %+v -> %+v", stored, actual)
		}
		select {
		case <-f.provider.requests:
			t.Fatal("readback asked the model to rerun a terminal turn")
		default:
		}
	})
}

func TestSlice3FollowupStartingPriceCanFinishHonestDetail(t *testing.T) {
	dir := t.TempDir()
	f := openSlice3HistoryFixture(t, filepath.Join(dir, "runtime.sqlite"), filepath.Join(dir, "catalog.sqlite"),
		`UPDATE food_variants SET price_fen=1490,price_basis='starting_at' WHERE id='f2:base';`)
	run := f.start(t, f.conversation(t), "quote", "这道土豆盖饭的实际售价是多少？")
	ref := slice3Dish("r1", "f2")
	got := run.tool("get_dish_details", slice3DetailArgs(t, ref, "", "current"))
	requireSlice3Detail(t, "listed starting price", got, ref, 1490)
	result := run.finish("detail", "zh-CN", slice3Select(got, ref))
	requireSlice3DishResult(t, result, "detail", ref, 1490)
	snapshot := catalogIntegrationJSON(t, f.server, "GET", run.path(), "", 200)
	item := snapshot["recommendation_result"].(map[string]any)["items"].([]any)[0].(map[string]any)
	if item["price_basis"] != "starting_at" || !strings.Contains(result.Text, "14.90 元起") ||
		!strings.Contains(result.Text, "无法确认实际售价") {
		t.Fatalf("published detail overstates the starting price evidence: %+v", snapshot)
	}
}
