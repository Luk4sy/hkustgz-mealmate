package httpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

const stage1PriceMessage = "这个现在多少钱？"

type stage1TraceBuffer struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (b *stage1TraceBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.Write(data)
}

func (b *stage1TraceBuffer) text() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.String()
}

func stage1Capture(t *testing.T) *stage1TraceBuffer {
	t.Helper()
	var buffer stage1TraceBuffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buffer, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buffer
}

func stage1Source(t *testing.T) (*dialogueRun, conversation.CardRef) {
	t.Helper()
	d := followupMenu(t)
	r := d.request("GET", "conversations/"+d.conv+"/requests/first", d.token, "")
	var source conversation.Turn
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &source) != nil ||
		source.AssistantMessage == "" || !strings.Contains(string(source.Result), `"price_yuan":14`) {
		t.Fatalf("missing 14 yuan source card: %d %s", r.Code, r.Body)
	}
	return d, conversation.CardRef{MessageID: source.AssistantMessage, RestaurantID: "r", FoodID: "r4", VariantID: "r4-v"}
}

func stage1Body(t *testing.T, client string, ref conversation.CardRef) string {
	t.Helper()
	return stage1BodyWithText(t, client, stage1PriceMessage, ref)
}

func stage1BodyWithText(t *testing.T, client, text string, ref conversation.CardRef) string {
	t.Helper()
	body, err := json.Marshal(struct {
		Client string               `json:"client_message_id"`
		Text   string               `json:"text"`
		Ref    conversation.CardRef `json:"card_ref"`
	}{client, text, ref})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func stage1ToolReply() model.Message {
	// The model's name argument is untrusted and unrelated to the bound card.
	return askTool("lookup_fact", `{"kind":"dish","name":"sensitive-script-argument"}`)
}

func stage1Submit(t *testing.T, d *dialogueRun, client, body string, reply model.Message) (*httptest.ResponseRecorder, *httptest.ResponseRecorder, conversation.Turn) {
	t.Helper()
	path := "conversations/" + d.conv
	d.model.replies <- reply
	stream := d.request("POST", path+"/messages", d.token, body)
	stored := d.request("GET", path+"/requests/"+client, d.token, "")
	var turn conversation.Turn
	if stream.Code != http.StatusOK || stored.Code != http.StatusOK ||
		!strings.HasPrefix(stream.Header().Get("Content-Type"), "text/event-stream") ||
		json.Unmarshal(stored.Body.Bytes(), &turn) != nil || turn.RequestID == "" {
		t.Fatalf("POST or lookup failed: POST %d %s / GET %d %s", stream.Code, stream.Body, stored.Code, stored.Body)
	}
	return stream, stored, turn
}

func stage1Terminal(t *testing.T, stream *httptest.ResponseRecorder, turn conversation.Turn, status string) {
	t.Helper()
	wantEvent, want := "result", turn.Result
	reject := "error"
	if status == "failed" {
		wantEvent, want, reject = "error", turn.Error, "result"
	}
	raw := stream.Body.String()
	if turn.Status != status || !strings.Contains(raw, "event: "+wantEvent+"\ndata: "+string(want)+"\n\n") ||
		!strings.HasSuffix(raw, "event: done\ndata: {\"status\":\""+status+"\"}\n\n") ||
		strings.Contains(raw, "event: "+reject+"\n") {
		t.Fatalf("SSE and saved terminal differ: %s / %s", raw, turn.Status)
	}
}

func stage1CheckTrace(t *testing.T, traces *stage1TraceBuffer, turn conversation.Turn, origin, toolStatus, commit, terminal string, priceFen int) string {
	t.Helper()
	want := []string{"model_decision", "tool_validation", "tool_execution", "result_publication"}
	var records []map[string]any
	for _, line := range strings.Split(traces.text(), "\n") {
		var record map[string]any
		if line != "" && json.Unmarshal([]byte(line), &record) == nil && record["request_id"] == turn.RequestID {
			for _, stage := range want {
				if record["msg"] == stage {
					records = append(records, record)
				}
			}
		}
	}
	if len(records) != len(want) {
		t.Fatalf("want one event per stage for %s, got %v", turn.RequestID, records)
	}
	observation, ok := records[0]["observation_id"].(string)
	if !ok || observation == "" {
		t.Fatalf("missing model decision observation: %v", records[0])
	}
	decision := records[0]
	if decision["action"] != "get_current_price_by_card_ref" || decision["origin"] != origin || decision["decision_seq"] != float64(1) {
		t.Fatalf("wrong origin or action: %v", decision)
	}
	if origin == "model" && decision["model_tool"] != "lookup_fact" ||
		origin == "go_fallback" && decision["model_tool"] != "" && decision["model_tool"] != nil {
		t.Fatalf("wrong tool attribution: %v", decision)
	}
	for index, stage := range want {
		if records[index]["msg"] != stage || records[index]["observation_id"] != observation {
			t.Fatalf("uncorrelated stage %s: %v", stage, records[index])
		}
		if index < 3 && (origin == "model" && records[index]["tool_call_id"] != "lookup" ||
			origin == "go_fallback" && records[index]["tool_call_id"] != nil) {
			t.Fatalf("wrong SDK call ID for %s: %v", origin, records[index])
		}
	}
	if records[2]["status"] != toolStatus || records[2]["menu_sql"] != (toolStatus != "invalid_reference") {
		t.Fatalf("unexpected execution: %v", records[2])
	}
	if toolStatus == "priced" {
		execution := records[2]
		if execution["restaurant_id"] != "r" || execution["food_id"] != "r4" ||
			execution["variant_id"] != "r4-v" || execution["price_fen"] != float64(priceFen) || execution["read_at"] == nil {
			t.Fatalf("missing or incorrect verified price facts: %v", execution)
		}
	} else if records[2]["price_fen"] != nil {
		t.Fatalf("unexpected price on unsuccessful lookup: %v", records[2])
	}
	publication := records[3]
	if publication["persisted_status"] != turn.Status || publication["commit_result"] != commit ||
		publication["assistant_message_id"] != turn.AssistantMessage || publication["sse_terminal_event"] != terminal ||
		publication["sse_terminal_attempted"] != true || publication["sse_terminal_written"] != true ||
		publication["sse_done_attempted"] != true || publication["sse_done_written"] != true {
		t.Fatalf("unexpected publication: %v", publication)
	}
	adopted, _ := publication["adopted_observation_id"].(string)
	if turn.Status == "completed" && adopted != observation || turn.Status != "completed" && adopted != "" {
		t.Fatalf("incorrect adopted observation: %v", publication)
	}
	return observation
}

func stage1Replay(t *testing.T, d *dialogueRun, traces *stage1TraceBuffer, body string, stored *httptest.ResponseRecorder) {
	t.Helper()
	beforeModel, beforeTrace := len(d.model.prompts), traces.text()
	replay := d.request("POST", "conversations/"+d.conv+"/messages", d.token, body)
	if replay.Code != http.StatusOK || replay.Body.String() != stored.Body.String() ||
		strings.Contains(replay.Header().Get("Content-Type"), "event-stream") || len(d.model.prompts) != beforeModel {
		t.Fatalf("replayed POST differs or unexpectedly ran the model: %d %s", replay.Code, replay.Body)
	}
	newTrace := strings.TrimPrefix(traces.text(), beforeTrace)
	if strings.Contains(newTrace, `"msg":"tool_execution"`) || strings.Contains(newTrace, `"msg":"model_decision"`) {
		t.Fatalf("replay executed model/tool again: %s", newTrace)
	}
}

func stage1History(t *testing.T, d *dialogueRun, turn conversation.Turn, ref conversation.CardRef) {
	t.Helper()
	stage1HistoryWithText(t, d, turn, ref, stage1PriceMessage)
}

func stage1HistoryWithText(t *testing.T, d *dialogueRun, turn conversation.Turn, ref conversation.CardRef, text string) {
	t.Helper()
	history := d.request("GET", "conversations/"+d.conv+"/messages", d.token, "")
	var page conversation.HistoryPage
	if history.Code != http.StatusOK || json.Unmarshal(history.Body.Bytes(), &page) != nil {
		t.Fatalf("history: %d %s", history.Code, history.Body)
	}
	var result struct{ Text string }
	if err := json.Unmarshal(turn.Result, &result); err != nil {
		t.Fatal(err)
	}
	var user, assistant *conversation.Message
	for i := range page.Items {
		message := &page.Items[i]
		switch message.ID {
		case turn.UserMessage:
			user = message
		case turn.AssistantMessage:
			assistant = message
		}
	}
	if user == nil || user.CardRef == nil || *user.CardRef != ref || user.Text != text ||
		assistant == nil || string(assistant.Result) != string(turn.Result) || assistant.Text != result.Text {
		t.Fatalf("history lost the bound reference or saved result: %s", history.Body)
	}
}

func TestStage1CardPriceHTTP(t *testing.T) {
	t.Run("price_history_and_replay", func(t *testing.T) {
		d, ref := stage1Source(t)
		traces := stage1Capture(t)
		d.sql(`UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',20) WHERE id='r4'`)
		body := stage1Body(t, "stage1-normal", ref)
		stream, stored, turn := stage1Submit(t, d, "stage1-normal", body, stage1ToolReply())
		stage1Terminal(t, stream, turn, "completed")
		if saved := string(turn.Result); !strings.Contains(saved, "20.00 元") || !strings.Contains(saved, "禾香档") ||
			strings.Contains(saved, "14.00 元") || strings.Contains(saved, "sensitive-script-argument") {
			t.Fatalf("expected current price for exact card: %s", saved)
		}
		stage1History(t, d, turn, ref)
		d.sql(`UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',29) WHERE id='r4'`)
		stage1Replay(t, d, traces, body, stored)
		stage1CheckTrace(t, traces, turn, "model", "priced", "committed", "result", 2000)
		for _, private := range []string{stage1PriceMessage, d.token, "sensitive-script-argument"} {
			if strings.Contains(traces.text(), private) {
				t.Fatal("trace exposed a user message, credential, or raw model argument")
			}
		}
	})

	t.Run("go_fallback_without_sdk_call_id", func(t *testing.T) {
		d, ref := stage1Source(t)
		traces := stage1Capture(t)
		d.sql(`UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',20) WHERE id='r4'`)
		stream, _, turn := stage1Submit(t, d, "stage1-fallback", stage1Body(t, "stage1-fallback", ref),
			say(`{"kind":"clarification","text":"你指哪一道？"}`))
		stage1Terminal(t, stream, turn, "completed")
		if !strings.Contains(string(turn.Result), "20.00 元") || len(d.model.prompts) != 1 {
			t.Fatalf("Go fallback should verify the price once: %s", stream.Body)
		}
		stage1CheckTrace(t, traces, turn, "go_fallback", "priced", "committed", "result", 2000)
	})

	t.Run("all_variant_prices_remain_on_the_existing_path", func(t *testing.T) {
		d, ref := stage1Source(t)
		ref.VariantID = ""
		traces := stage1Capture(t)
		d.sql(`UPDATE food SET variants_json=json_insert(variants_json,'$[#]',
			json('{"variant_id":"r4-extra","name":"大份","price_yuan":21,"active":true}')) WHERE id='r4'`)
		body := stage1BodyWithText(t, "stage1-list-variants", "有哪些规格和价格？", ref)
		stream, _, turn := stage1Submit(t, d, "stage1-list-variants", body, askTool("lookup_fact", `{"kind":"dish"}`))
		stage1Terminal(t, stream, turn, "completed")
		if !strings.Contains(string(turn.Result), "标准份 14.00 元") || !strings.Contains(string(turn.Result), "大份 21.00 元") ||
			strings.Contains(traces.text(), `"msg":"tool_execution"`) {
			t.Fatalf("multi-variant lookup must retain the existing result: %s", stream.Body)
		}
	})

	t.Run("menu_preview_food_only_price_stays_at_original_restaurant", func(t *testing.T) {
		d := newDialogueRunWithClock(t, func() time.Time { return time.Date(2026, 11, 24, 4, 0, 0, 0, time.UTC) })
		d.seedMenu()
		d.sql("UPDATE food SET active=0 WHERE restaurant_id='n' AND id <> 'n1'")
		d.send("stage1-menu", "我想看看北面馆有什么菜品", "answer", askTool("lookup_fact", `{"kind":"restaurant_menu","name":"北面馆"}`))
		path := "conversations/" + d.conv
		source := d.request("GET", path+"/requests/stage1-menu", d.token, "")
		var sourceTurn conversation.Turn
		if source.Code != http.StatusOK || json.Unmarshal(source.Body.Bytes(), &sourceTurn) != nil || sourceTurn.AssistantMessage == "" {
			t.Fatalf("expected saved restaurant menu: %d %s", source.Code, source.Body)
		}
		ref := conversation.CardRef{MessageID: sourceTurn.AssistantMessage, RestaurantID: "n", FoodID: "n1"}
		const question = "这个多少钱？"
		tool := askTool("lookup_fact", `{"kind":"dish"}`)
		t.Run("listed_food_price", func(t *testing.T) {
			body := stage1BodyWithText(t, "stage1-menu-price", question, ref)
			stream, _, turn := stage1Submit(t, d, "stage1-menu-price", body, tool)
			stage1Terminal(t, stream, turn, "completed")
			if result := string(turn.Result); !strings.Contains(result, "15.00 元") || !strings.Contains(result, "番茄面") {
				t.Fatalf("menu preview should list the price of its food: %s", result)
			}
		})
		t.Run("food_relocated_after_admission", func(t *testing.T) {
			traces := stage1Capture(t)
			d.model.scripts <- func(ctx context.Context, _ *model.Request) (model.Message, error) {
				_, err := d.db.ExecContext(ctx, `UPDATE food SET restaurant_id='r',
					variants_json=json_set(variants_json,'$[0].price_yuan',47.89) WHERE id='n1'`)
				return tool, err
			}
			body := stage1BodyWithText(t, "stage1-menu-relocated", question, ref)
			stream := d.request("POST", path+"/messages", d.token, body)
			stored := d.request("GET", path+"/requests/stage1-menu-relocated", d.token, "")
			var turn conversation.Turn
			if stream.Code != http.StatusOK || stored.Code != http.StatusOK || json.Unmarshal(stored.Body.Bytes(), &turn) != nil {
				t.Fatalf("admitted menu card query failed: POST %d %s / GET %d %s", stream.Code, stream.Body, stored.Code, stored.Body)
			}
			var restaurantID string
			if err := d.db.QueryRowContext(t.Context(), `SELECT restaurant_id FROM food WHERE id='n1'`).Scan(&restaurantID); err != nil || restaurantID != "r" {
				t.Fatalf("model script did not relocate the food: restaurant=%q err=%v", restaurantID, err)
			}
			stage1Terminal(t, stream, turn, "completed")
			if result := stream.Body.String(); strings.Contains(result, "47.89") || strings.Contains(result, "禾香档") || strings.Contains(result, "hours-r") || strings.Contains(result, "15.00") {
				t.Fatalf("original menu preview exposed a relocated or stale price: %s", result)
			}
			if result := string(turn.Result); !strings.Contains(result, `"kind":"no_results"`) || !strings.Contains(result, "当前菜单已找不到这张卡片对应的菜品") {
				t.Fatalf("expected no matching food at the original restaurant: %s", result)
			}
			stage1HistoryWithText(t, d, turn, ref, question)
			stage1Replay(t, d, traces, body, stored)
		})
	})

	t.Run("missing_variant_does_not_read_relocated_price", func(t *testing.T) {
		d, ref := stage1Source(t)
		traces := stage1Capture(t)
		ref.VariantID = ""
		d.sql(`UPDATE food SET restaurant_id='n',variants_json=json_set(variants_json,'$[0].price_yuan',45.67) WHERE id='r4'`)
		body := stage1Body(t, "stage1-missing-variant", ref)
		stream, stored, turn := stage1Submit(t, d, "stage1-missing-variant", body, stage1ToolReply())
		if strings.Contains(stream.Body.String(), "45.67") || strings.Contains(stream.Body.String(), "北面馆") ||
			!strings.Contains(string(turn.Result), `"kind":"clarification"`) {
			t.Fatalf("incomplete card reference did not fail safely: %s", stream.Body)
		}
		stage1Terminal(t, stream, turn, "completed")
		stage1History(t, d, turn, ref)
		stage1Replay(t, d, traces, body, stored)
		stage1CheckTrace(t, traces, turn, "model", "invalid_reference", "committed", "result", 0)
	})

	t.Run("reject_other_conversation", func(t *testing.T) {
		d, ref := stage1Source(t)
		traces := stage1Capture(t)
		d.newConversation()
		path := "conversations/" + d.conv
		result := d.request("POST", path+"/messages", d.token, stage1Body(t, "stage1-foreign", ref))
		if result.Code != http.StatusNotFound || !strings.Contains(result.Body.String(), "not_found") ||
			strings.Contains(result.Body.String(), "禾香档") || strings.Contains(result.Body.String(), ref.MessageID) {
			t.Fatalf("foreign source leaked or was admitted: %d %s", result.Code, result.Body)
		}
		lookup := d.request("GET", path+"/requests/stage1-foreign", d.token, "")
		if lookup.Code != http.StatusNotFound || len(d.model.prompts) != 0 || strings.Contains(traces.text(), `"msg":"tool_execution"`) {
			t.Fatalf("foreign card reached the agent or created a turn: %d %s", lookup.Code, lookup.Body)
		}
	})

	t.Run("relocated_food", func(t *testing.T) {
		d, ref := stage1Source(t)
		traces := stage1Capture(t)
		d.sql(`UPDATE food SET restaurant_id='n',variants_json=json_set(variants_json,'$[0].price_yuan',45.67) WHERE id='r4'`)
		for _, tc := range []struct{ client, text string }{
			{"stage1-relocated", stage1PriceMessage},
			{"stage1-relocated-variant", "这个规格现在多少钱？"},
		} {
			stream, _, turn := stage1Submit(t, d, tc.client, stage1BodyWithText(t, tc.client, tc.text, ref), stage1ToolReply())
			if strings.Contains(stream.Body.String(), "45.67") || strings.Contains(stream.Body.String(), "北面馆") {
				t.Fatalf("%q exposed destination venue or price: %s", tc.text, stream.Body)
			}
			stage1Terminal(t, stream, turn, "completed")
			stage1CheckTrace(t, traces, turn, "model", "reference_mismatch", "committed", "result", 0)
		}
	})

	t.Run("lookup_sql_failure", func(t *testing.T) {
		d, ref := stage1Source(t)
		traces := stage1Capture(t)
		d.sql("ALTER TABLE food RENAME TO stage1_hidden_food")
		stream, _, turn := stage1Submit(t, d, "stage1-query-fail", stage1Body(t, "stage1-query-fail", ref), stage1ToolReply())
		if !strings.Contains(string(turn.Error), "agent_unavailable") || strings.Contains(stream.Body.String(), "stage1_hidden_food") {
			t.Fatalf("lookup defect has incorrect or unsafe public failure: %s", stream.Body)
		}
		stage1Terminal(t, stream, turn, "failed")
		stage1CheckTrace(t, traces, turn, "model", "execution_error", "not_attempted", "error", 0)
	})

	t.Run("commit_failure_and_new_id_retry", func(t *testing.T) {
		d, ref := stage1Source(t)
		traces := stage1Capture(t)
		d.sql(`UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',20) WHERE id='r4'`)
		d.sql(`CREATE TRIGGER reject_stage1_commit BEFORE UPDATE OF status ON conversation_turn
			WHEN NEW.status='completed' BEGIN SELECT RAISE(ABORT,'stage1-injected'); END`)
		body := stage1Body(t, "stage1-commit-fail", ref)
		stream, stored, turn := stage1Submit(t, d, "stage1-commit-fail", body, stage1ToolReply())
		if strings.Contains(stream.Body.String(), "20.00 元") || !strings.Contains(string(turn.Error), "conversation_unavailable") {
			t.Fatalf("failed commit exposed success or wrong public error: %s", stream.Body)
		}
		stage1Terminal(t, stream, turn, "failed")
		stage1Replay(t, d, traces, body, stored)
		oldObservation := stage1CheckTrace(t, traces, turn, "model", "priced", "failed", "error", 2000)

		d.sql("DROP TRIGGER reject_stage1_commit")
		d.sql(`UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',30) WHERE id='r4'`)
		retry, _, newTurn := stage1Submit(t, d, "stage1-commit-retry", stage1Body(t, "stage1-commit-retry", ref), stage1ToolReply())
		if turn.RequestID == newTurn.RequestID || !strings.Contains(string(newTurn.Result), "30.00 元") || len(d.model.prompts) != 2 {
			t.Fatalf("new client ID did not run lookup for the updated price: %s", retry.Body)
		}
		stage1Terminal(t, retry, newTurn, "completed")
		if newObservation := stage1CheckTrace(t, traces, newTurn, "model", "priced", "committed", "result", 3000); newObservation == oldObservation {
			t.Fatal("new request reused the unsuccessful observation")
		}
	})
}
