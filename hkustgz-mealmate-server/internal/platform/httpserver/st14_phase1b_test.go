package httpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	sdkagent "trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

const st14MealRequest = "午饭最多15元，选一道"

func st14Dialogue(t *testing.T) *phaseDialogue {
	t.Helper()
	d := startPhaseDialogue(t)
	d.sql("UPDATE food SET active=0 WHERE id NOT IN ('n1','n2')")
	attachPhase1B(d)
	return d
}

func st14Search() dialogueScript {
	return func(_ context.Context, req *model.Request) (model.Message, error) {
		in, err := phase1BInput(req)
		args := fmt.Sprintf(`{"scope":"new_meal","patches":[
			{"field":"meal","op":"set","value":"lunch","source":{"user_message_id":%[1]q,"quote":"午饭"}},
			{"field":"max_budget_yuan","op":"set","value":"15","source":{"user_message_id":%[1]q,"quote":"最多15元"}},
			{"field":"target_count","op":"set","value":1,"source":{"user_message_id":%[1]q,"quote":"选一道"}}
		]}`, in.MessageID)
		return phase1BCall("search_menu", "query", args), err
	}
}

func st14SearchResult(raw json.RawMessage, status string, ids ...string) (phaseMenuResult, error) {
	var got phaseMenuResult
	if err := json.Unmarshal(raw, &got); err != nil || got.Status != status || got.Data == nil || got.Data.ID == "" {
		return got, fmt.Errorf("expected %s with query ID: %s", status, raw)
	}
	var actual []string
	for _, candidate := range got.Data.Candidates {
		actual = append(actual, candidate.ID)
	}
	if !slices.Equal(actual, ids) {
		return got, fmt.Errorf("expected candidates %v: %s", ids, raw)
	}
	return got, nil
}

func st14Proposal(id, action, queryID string, variants ...string) model.Message {
	return phase1BCall("finalize_turn", id, phase1BFinalize(action, &queryID, variants, nil, nil, queryID))
}

type st14Outcome struct {
	turn       conversation.Turn
	result     dialogueResult
	invocation string
	calls      int
	runnerErr  error
}

type st14StreamRecorder struct {
	*httptest.ResponseRecorder
	offset int
	check  func()
}

func (w *st14StreamRecorder) Flush() {
	frame := w.Body.String()[w.offset:]
	w.offset = w.Body.Len()
	if strings.Contains(frame, "event: text_delta\n") || strings.Contains(frame, "event: result\n") {
		w.check()
	}
	w.ResponseRecorder.Flush()
}

// Exercise the real SDK and public routes. Compare all delivery surfaces even
// on RED, before the test asserts the expected successful outcome.
func st14Send(t *testing.T, d *phaseDialogue, input string, scripts ...dialogueScript) st14Outcome {
	t.Helper()
	var o st14Outcome
	for _, script := range scripts {
		d.model.scripts <- func(ctx context.Context, req *model.Request) (model.Message, error) {
			run, ok := sdkagent.InvocationFromContext(ctx)
			if !ok || run.InvocationID == "" || o.invocation != "" && o.invocation != run.InvocationID {
				return model.Message{}, fmt.Errorf("expected one SDK invocation, had %s", o.invocation)
			}
			o.invocation = run.InvocationID
			return script(ctx, req)
		}
	}
	path := "conversations/" + d.conv
	body, _ := json.Marshal(map[string]string{"client_message_id": "st14", "text": input})
	request := httptest.NewRequestWithContext(t.Context(), "POST", "/api/v1/"+path+"/messages", strings.NewReader(string(body)))
	request.Header.Set("Authorization", "Bearer "+d.token)
	stream := &st14StreamRecorder{ResponseRecorder: httptest.NewRecorder(), check: func() {
		saved, err := conversation.LookupTurn(t.Context(), d.db, "a", d.conv, "st14")
		if err != nil || saved.Status != "completed" {
			t.Errorf("SSE content flushed before SQLite completion: status=%s err=%v", saved.Status, err)
		}
	}}
	d.handler.ServeHTTP(stream, request)
	o.runnerErr = <-d.runnerErrors
	o.calls = len(d.model.prompts)
	locate := d.request("GET", path+"/requests/st14", d.token, "")
	if stream.Code != http.StatusOK || locate.Code != http.StatusOK ||
		json.Unmarshal(locate.Body.Bytes(), &o.turn) != nil || o.turn.RequestID == "" {
		t.Fatalf("stream %d %s; request lookup %d %s", stream.Code, stream.Body, locate.Code, locate.Body)
	}
	if d.handler.turns.ctx.Err() != nil {
		attachPhase1B(d)
	}
	replay := d.request("POST", path+"/messages", d.token, string(body))
	var repeated conversation.Turn
	if replay.Code != http.StatusOK || json.Unmarshal(replay.Body.Bytes(), &repeated) != nil ||
		!reflect.DeepEqual(repeated, o.turn) || len(d.model.prompts) != o.calls {
		t.Fatalf("same-number replay changed outcome or invoked model: %d %s", replay.Code, replay.Body)
	}
	history := d.request("GET", path+"/messages", d.token, "")
	var page conversation.HistoryPage
	if history.Code != http.StatusOK || json.Unmarshal(history.Body.Bytes(), &page) != nil {
		t.Fatalf("history %d %s", history.Code, history.Body)
	}
	index := slices.IndexFunc(page.Items, func(m conversation.Message) bool { return m.ID == o.turn.AssistantMessage })
	if index < 0 {
		t.Fatal("missing assistant history for original request")
	}
	assistant := page.Items[index]
	if assistant.Status != o.turn.Status || string(assistant.Result) != string(o.turn.Result) {
		t.Fatalf("assistant history differs from request lookup: %+v vs %+v", assistant, o.turn)
	}
	var count int
	if err := d.db.QueryRowContext(t.Context(), "SELECT count(*) FROM conversation_turn WHERE conversation_id=?", d.conv).Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected one persisted turn after replay: count=%d err=%v", count, err)
	}

	var text strings.Builder
	var order []string
	for _, frame := range strings.Split(strings.TrimSpace(stream.Body.String()), "\n\n") {
		name, data, ok := strings.Cut(frame, "\ndata: ")
		if !ok {
			t.Fatalf("malformed SSE frame %q", frame)
		}
		event := strings.TrimPrefix(name, "event: ")
		order = append(order, event)
		switch event {
		case "text_delta":
			var delta struct{ Text string }
			if json.Unmarshal([]byte(data), &delta) != nil {
				t.Fatalf("invalid SSE text %s", data)
			}
			text.WriteString(delta.Text)
		case "result":
			if data != string(o.turn.Result) {
				t.Fatalf("SSE result differs from stored result: %s", data)
			}
		case "done":
			if data != fmt.Sprintf(`{"status":%q}`, o.turn.Status) {
				t.Fatalf("SSE terminal differs from stored status: %s", data)
			}
		}
	}
	if o.turn.Status == "completed" {
		if json.Unmarshal(o.turn.Result, &o.result) != nil || o.result.Text == "" ||
			assistant.Text != o.result.Text || text.String() != o.result.Text ||
			slices.Index(order, "text_delta") > slices.Index(order, "result") ||
			!slices.Equal(slices.DeleteFunc(order, func(e string) bool { return e == "progress" || e == "text_delta" }),
				[]string{"accepted", "result", "done"}) {
			t.Fatalf("inconsistent committed publication: events=%v delta=%q assistant=%+v", order, text.String(), assistant)
		}
	} else {
		if text.Len() != 0 || slices.Contains(order, "result") || assistant.Text != "" || string(o.turn.Result) != "null" {
			t.Fatalf("uncommitted content escaped: SSE=%s history=%+v", stream.Body, assistant)
		}
		if o.turn.Status == "failed" && !slices.Equal(slices.DeleteFunc(order, func(e string) bool { return e == "progress" }),
			[]string{"accepted", "error", "done"}) {
			t.Fatalf("unexpected failure SSE: %s", stream.Body)
		}
		if d.searchState() != nil {
			t.Fatal("uncommitted turn left a partial meal state")
		}
	}
	return o
}

func (o st14Outcome) want(t *testing.T, status, kind string, calls int) {
	t.Helper()
	if o.turn.Status != status || o.result.Kind != kind || o.calls != calls {
		t.Fatalf("want status=%s kind=%s model_calls=%d; got status=%s kind=%s model_calls=%d runner=%v",
			status, kind, calls, o.turn.Status, o.result.Kind, o.calls, o.runnerErr)
	}
}

func st14ChangedQuery(raw json.RawMessage, previousID string, ids ...string) (phaseMenuResult, error) {
	// The replacement is a normal tool receipt in the original SDK invocation.
	var got phaseMenuResult
	if err := json.Unmarshal(raw, &got); err != nil {
		return got, err
	}
	if got.Status != "success" && got.Status != "partial" && got.Status != "no_results" && got.Status != "constraint_conflict" {
		return got, fmt.Errorf("expected recoverable final verification receipt: %s", raw)
	}
	got, err := st14SearchResult(raw, got.Status, ids...)
	if err == nil && got.Data.ID == previousID {
		err = fmt.Errorf("replacement reused the invalid query ID: %s", raw)
	}
	return got, err
}

// AF-AT37/38/39: tool correction, one reselect, and the four-tool cap all use
// the actual SDK, with committed SQLite changes between model calls.
func TestST14ReselectInSameInvocation(t *testing.T) {
	for _, tc := range []struct {
		name, change, status, kind string
		secondChange, budgetLimit  bool
		calls                      int
	}{
		{"price_exceeds_budget", "UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',15.01) WHERE id='n1'", "completed", "recommendation", false, false, 3},
		{"variant_removed", "UPDATE food SET variants_json='[]' WHERE id='n1'", "completed", "recommendation", false, false, 3},
		{"feedback_changes", "INSERT INTO food_feedback(user_id,food_id,value,updated_at) VALUES('a','n1','disliked','later')", "completed", "recommendation", false, false, 3},
		{"replacement_changes_again", "UPDATE food SET active=0 WHERE id='n1'", "failed", "", true, false, 3},
		{"no_tool_slot_to_finalize", "UPDATE food SET active=0 WHERE id='n1'", "failed", "", false, true, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := st14Dialogue(t)
			var oldID string
			scripts := []dialogueScript{st14Search()}
			if tc.budgetLimit {
				scripts = append(scripts,
					afterPhase1BTool("search_menu", "query", func(raw json.RawMessage) (model.Message, error) {
						_, err := st14SearchResult(raw, "success", "n1-v", "n2-v")
						return phase1BCall("lookup_fact", "padding1", `{"kind":"restaurants"}`), err
					}),
					afterPhase1BTool("lookup_fact", "padding1", func(_ json.RawMessage) (model.Message, error) {
						return phase1BCall("search_menu", "repeat", `{}`), nil
					}))
			}
			queryTool := "query"
			if tc.budgetLimit {
				queryTool = "repeat"
			}
			scripts = append(scripts, afterPhase1BTool("search_menu", queryTool, func(raw json.RawMessage) (model.Message, error) {
				got, err := st14SearchResult(raw, "success", "n1-v", "n2-v")
				if err != nil {
					return model.Message{}, err
				}
				oldID = got.Data.ID
				if _, err := d.db.Exec(tc.change); err != nil {
					return model.Message{}, err
				}
				return st14Proposal("stale", "recommend", oldID, "n1-v"), nil
			}))
			if !tc.budgetLimit {
				scripts = append(scripts, afterPhase1BTool("finalize_turn", "stale", func(raw json.RawMessage) (model.Message, error) {
					got, err := st14ChangedQuery(raw, oldID, "n2-v")
					if err != nil {
						return model.Message{}, err
					}
					if tc.secondChange {
						if _, err := d.db.Exec("UPDATE food SET active=0 WHERE id='n2'"); err != nil {
							return model.Message{}, err
						}
					}
					return st14Proposal("select-again", "recommend", got.Data.ID, "n2-v"), nil
				}))
			}
			o := st14Send(t, d, st14MealRequest, scripts...)
			o.want(t, tc.status, tc.kind, tc.calls)
			if tc.secondChange && len(d.model.scripts) != 0 {
				t.Fatal("first stale proposal never returned a replacement to the model")
			}
			if tc.status == "failed" && o.runnerErr != nil && strings.Contains(o.runnerErr.Error(), "awaits final verification") {
				t.Fatalf("S-T14 never ran: %v", o.runnerErr)
			}
			if tc.kind == "recommendation" {
				state := d.searchState()
				if len(o.result.Cards) != 1 || o.result.Cards[0].ID != "n2-v" || state == nil ||
					state.Phase1B == nil || !state.Phase1B.Seen["n2"] || state.Phase1B.Seen["n1"] {
					t.Fatalf("replacement card and state disagree: %+v / %+v", o.result.Cards, state)
				}
			}
		})
	}
}

// AF-AT35/36/46: existing argument rejection must remain paired with the
// original tool call, and a corrected proposal must commit safe text only.
func TestST14PhraseCorrectionPublishesOnlySafeText(t *testing.T) {
	for _, tc := range []struct{ name, args, code string }{
		{"unknown_ID", phase1BFinalize("answer", nil, nil, []string{"price-is-1"}, nil), "constraint_conflict"},
		{"reversed_order", phase1BFinalize("answer", nil, nil, []string{"acknowledge", "greeting"}, nil), "constraint_conflict"},
		{"free_text", strings.TrimSuffix(phase1BFinalize("answer", nil, nil, []string{"greeting"}, nil), "}") + `,"text":"保证有库存"}`, "not_executed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := st14Dialogue(t)
			o := st14Send(t, d, "你好",
				modelCalls("finalize_turn", tc.args),
				afterPhase1BTool("finalize_turn", "lookup", func(raw json.RawMessage) (model.Message, error) {
					var got phaseMenuResult
					if json.Unmarshal(raw, &got) != nil || got.Status != tc.code || got.Data != nil {
						return model.Message{}, fmt.Errorf("unsafe proposal must be rejected: %s", raw)
					}
					t.Logf("unsafe proposal rejected: %s", got.Status)
					return phase1BCall("finalize_turn", "correct", phase1BFinalize("answer", nil, nil, []string{"greeting", "acknowledge"}, nil)), nil
				}))
			o.want(t, "completed", "answer", 2)
			if !strings.Contains(o.result.Text, "你好，我是 MealMate。") ||
				!strings.Contains(o.result.Text, "我可以帮你查校园菜单或选一餐。") ||
				strings.Contains(o.result.Text, "保证有库存") || len(o.result.Cards) != 0 || d.searchState() != nil {
				t.Fatalf("unexpected social publication: %+v", o.result)
			}
		})
	}
}

// AF-AT36/37/39: only an actually queried and verified empty set may be
// published as no_results. Missing evidence and nonexecuted tools clarify.
func TestST14EmptyMenuEvidence(t *testing.T) {
	for _, tc := range []struct{ name, change, receipt string }{
		{"real_empty", "UPDATE food SET active=0", "no_results"},
		{"empty_becomes_eligible", "UPDATE food SET active=0", "no_results"},
		{"missing_price", "UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',null)", "needs_clarification"},
		{"not_executed", "", "not_executed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := st14Dialogue(t)
			search := st14Search()
			if tc.change != "" {
				d.sql(tc.change)
			} else {
				search = func(_ context.Context, _ *model.Request) (model.Message, error) {
					return phase1BCall("search_menu", "query", `{"scope":"invalid"}`), nil
				}
			}
			var oldID string
			scripts := []dialogueScript{search, afterPhase1BTool("search_menu", "query", func(raw json.RawMessage) (model.Message, error) {
				var got phaseMenuResult
				if json.Unmarshal(raw, &got) != nil || got.Status != tc.receipt || (got.Data != nil) != (tc.receipt == "no_results") {
					return model.Message{}, fmt.Errorf("unexpected search receipt: %s", raw)
				}
				if got.Data == nil {
					return st14Proposal("unsupported-empty", "no_results", "not-a-real-query"), nil
				}
				oldID = got.Data.ID
				if tc.name == "empty_becomes_eligible" {
					if _, err := d.db.Exec("UPDATE food SET active=1 WHERE id='n2'"); err != nil {
						return model.Message{}, err
					}
				}
				return st14Proposal("empty", "no_results", oldID), nil
			})}
			kind := "no_results"
			switch tc.name {
			case "empty_becomes_eligible":
				kind = "recommendation"
				scripts = append(scripts, afterPhase1BTool("finalize_turn", "empty", func(raw json.RawMessage) (model.Message, error) {
					got, err := st14ChangedQuery(raw, oldID, "n2-v")
					if err != nil {
						return model.Message{}, err
					}
					return st14Proposal("found", "recommend", got.Data.ID, "n2-v"), nil
				}))
			case "missing_price", "not_executed":
				kind = "clarification"
				scripts = append(scripts, afterPhase1BTool("finalize_turn", "unsupported-empty", func(raw json.RawMessage) (model.Message, error) {
					var got phaseMenuResult
					if json.Unmarshal(raw, &got) != nil || got.Status != "constraint_conflict" {
						return model.Message{}, fmt.Errorf("unwitnessed empty proposal was accepted: %s", raw)
					}
					return phase1BCall("finalize_turn", "clarify", phase1BFinalize("clarify", nil, nil, nil, new("clarify_meal"))), nil
				}))
			}
			o := st14Send(t, d, st14MealRequest, scripts...)
			o.want(t, "completed", kind, len(scripts))
			if kind != "recommendation" && len(o.result.Cards) != 0 {
				t.Fatal("empty result or clarification has recommendation cards")
			}
		})
	}
}
