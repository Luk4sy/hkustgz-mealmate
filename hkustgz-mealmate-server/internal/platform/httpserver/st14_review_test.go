package httpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/agent"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/platform/store"
	sdkagent "trpc.group/trpc-go/trpc-agent-go/agent"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

// AF-AT34/44: switching the tool scope without authorization cannot clear
// conditions bound to the original user message.
func TestST14ReviewNewMealRequeryKeepsBoundBudget(t *testing.T) {
	d := st14Dialogue(t)
	d.sql("UPDATE food SET active=1 WHERE id='expensive'")
	var previousID string
	o := st14Send(t, d, st14MealRequest, st14Search(),
		afterPhase1BTool("search_menu", "query", func(raw json.RawMessage) (model.Message, error) {
			got, err := st14SearchResult(raw, "success", "n1-v", "n2-v")
			if err != nil {
				return model.Message{}, err
			}
			previousID = got.Data.ID
			return phase1BCall("search_menu", "repeat", "{\"scope\":\"new_meal\"}"), nil
		}),
		afterPhase1BTool("search_menu", "repeat", func(raw json.RawMessage) (model.Message, error) {
			got, err := st14SearchResult(raw, "success", "n1-v", "n2-v")
			if err != nil || got.Data.ID == previousID || got.Data.Criteria.Budget == nil ||
				*got.Data.Criteria.Budget != "15" || got.Data.Criteria.Meal == nil || *got.Data.Criteria.Meal != "lunch" {
				return model.Message{}, fmt.Errorf("new_meal must preserve this turn's conditions: %s", raw)
			}
			return st14Proposal("finish", "recommend", got.Data.ID, "n1-v"), nil
		}))
	o.want(t, "completed", "recommendation", 3)
	checkST14Card(t, o.result, "n1-v", 15)
	state := d.searchState()
	if state == nil || state.Phase1B == nil || state.Phase1B.BudgetYuan == nil || *state.Phase1B.BudgetYuan != 15 {
		t.Fatalf("wrong committed budget: %+v", state)
	}
}

// AF-AT35/36/48: the explicit reference determines the restaurant, including
// on the exact receipt rechecked inside the final transaction.
func TestST14ReviewHoursUseClickedCard(t *testing.T) {
	for _, tc := range []struct {
		name, correctedArgs string
		conflict            bool
	}{
		{"conflict_then_correct", "{\"kind\":\"hours\",\"restaurant_id\":\"n\"}", true},
		{"omitted_restaurant", "{\"kind\":\"hours\"}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := st14Dialogue(t)
			first := st14Send(t, d, st14MealRequest, st14Search(),
				afterPhase1BTool("search_menu", "query", func(raw json.RawMessage) (model.Message, error) {
					got, err := st14SearchResult(raw, "success", "n1-v", "n2-v")
					if err != nil {
						return model.Message{}, err
					}
					return st14Proposal("finish", "recommend", got.Data.ID, "n1-v"), nil
				}))
			first.want(t, "completed", "recommendation", 2)
			for range first.calls {
				<-d.model.prompts
			}
			var invocation string
			add := func(script dialogueScript) {
				d.model.scripts <- func(ctx context.Context, req *model.Request) (model.Message, error) {
					run, ok := sdkagent.InvocationFromContext(ctx)
					if !ok || run.InvocationID == "" || (invocation != "" && invocation != run.InvocationID) {
						return model.Message{}, fmt.Errorf("hours correction must stay in one SDK invocation")
					}
					invocation = run.InvocationID
					return script(ctx, req)
				}
			}
			toolID, calls := "lookup", 2
			if tc.conflict {
				calls++
				add(modelCalls("lookup_fact", "{\"kind\":\"hours\",\"restaurant_id\":\"r\"}"))
				add(afterPhase1BTool("lookup_fact", "lookup", func(raw json.RawMessage) (model.Message, error) {
					var got phaseMenuResult
					if json.Unmarshal(raw, &got) != nil || got.Status != "constraint_conflict" || got.Data != nil ||
						len(got.Issues) != 1 || got.Issues[0].Code != "card_reference_conflict" ||
						strings.Contains(string(raw), "fact_id") {
						return model.Message{}, fmt.Errorf("wrong restaurant should have no fact_id: %s", raw)
					}
					return phase1BCall("lookup_fact", "corrected", tc.correctedArgs), nil
				}))
				toolID = "corrected"
			} else {
				add(modelCalls("lookup_fact", tc.correctedArgs))
			}
			add(afterPhase1BTool("lookup_fact", toolID, func(raw json.RawMessage) (model.Message, error) {
				id, err := st14FactID(raw)
				if err != nil || !strings.Contains(string(raw), "hours-n") || strings.Contains(string(raw), "hours-r") {
					return model.Message{}, fmt.Errorf("expected only the card's hours fact: %s", raw)
				}
				return st14FactProposal("finish", id), nil
			}))

			path := "conversations/" + d.conv
			body := fmt.Sprintf("{\"client_message_id\":\"hours\",\"text\":\"这家几点营业？\",\"card_ref\":{\"message_id\":%q,\"restaurant_id\":\"n\",\"food_id\":\"n1\",\"variant_id\":\"n1-v\"}}", first.turn.AssistantMessage)
			stream := d.request("POST", path+"/messages", d.token, body)
			runErr := <-d.runnerErrors
			locate := d.request("GET", path+"/requests/hours", d.token, "")
			var saved, repeated conversation.Turn
			var got dialogueResult
			if runErr != nil || stream.Code != 200 || locate.Code != 200 || json.Unmarshal(locate.Body.Bytes(), &saved) != nil ||
				saved.Status != "completed" || json.Unmarshal(saved.Result, &got) != nil || got.Kind != "answer" ||
				!strings.Contains(got.Text, "北面馆") || !strings.Contains(got.Text, "11:00–13:45") ||
				!strings.Contains(string(saved.Result), "hours-n") || strings.Contains(string(saved.Result), "hours-r") ||
				!strings.Contains(stream.Body.String(), "event: result\ndata: "+string(saved.Result)) {
				t.Fatalf("hours did not publish only the card's restaurant: locate=%s SSE=%s err=%v", locate.Body, stream.Body, runErr)
			}
			history := d.request("GET", path+"/messages", d.token, "")
			var page conversation.HistoryPage
			replay := d.request("POST", path+"/messages", d.token, body)
			if history.Code != 200 || json.Unmarshal(history.Body.Bytes(), &page) != nil || replay.Code != 200 ||
				json.Unmarshal(replay.Body.Bytes(), &repeated) != nil || !reflect.DeepEqual(saved, repeated) || len(d.model.prompts) != calls {
				t.Fatalf("unexpected history, replay or model call count: %s, %s, %d", history.Body, replay.Body, len(d.model.prompts))
			}
			for _, entry := range page.Items {
				if entry.ID == saved.AssistantMessage && entry.Text == got.Text && string(entry.Result) == string(saved.Result) {
					return
				}
			}
			t.Fatalf("history does not contain the committed hours reply: %s", history.Body)
		})
	}
}

func TestST14ReviewHistoricalCardMissingLocation(t *testing.T) {
	d := st14Dialogue(t)
	d.sql("UPDATE restaurant SET location=NULL WHERE id='n'")
	_, err := d.turn("recommend", "帮我看看有什么能吃", "completed", 2,
		modelCalls("search_menu", "{}"),
		afterPhase1BTool("search_menu", "lookup", func(raw json.RawMessage) (model.Message, error) {
			got, err := st14SearchResult(raw, "partial", "n1-v", "n2-v")
			if err != nil {
				return model.Message{}, err
			}
			return st14Proposal("finish", "recommend", got.Data.ID, "n1-v", "n2-v"), nil
		}))
	if err != nil {
		t.Fatal(err)
	}
	turn, err := d.turn("location", "第二个在哪？", "completed", 2,
		modelCalls("lookup_fact", "{\"kind\":\"snapshot\",\"positions\":[2]}"),
		afterPhase1BTool("lookup_fact", "lookup", func(raw json.RawMessage) (model.Message, error) {
			id, err := st14FactID(raw)
			return st14FactProposal("finish", id), err
		}))
	var got dialogueResult
	if err != nil || json.Unmarshal(turn.Result, &got) != nil || got.Kind != "answer" ||
		!strings.Contains(got.Text, "北面馆的「海带面」（标准份）") ||
		!strings.Contains(got.Text, "位置暂未收录") || strings.Contains(got.Text, "番茄面") {
		t.Fatalf("expected the second card and an honest location gap: %s, %v", turn.Result, err)
	}
}

// AF-AT39/41: use the normal store, including the driver's five-second busy
// timeout. Time the finalization callback separately from failure persistence.
func TestST14ReviewSQLiteWriterWaitRespectsDeadline(t *testing.T) {
	d := st14Dialogue(t)
	db, err := store.Open(t.Context(), d.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	d.db = db
	attachPhase1B(d)
	t.Cleanup(d.handler.Close)
	writer, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	var busyMS int
	if err := writer.QueryRowContext(t.Context(), "PRAGMA busy_timeout").Scan(&busyMS); err != nil || busyMS != 5000 {
		t.Fatalf("production busy_timeout=%d, err=%v", busyMS, err)
	}

	type completion struct {
		duration time.Duration
		err      error
	}
	const deadline = 600 * time.Millisecond
	d.handler.turns.timeout = deadline
	finalized := make(chan completion, 1)
	unlocked := make(chan error, 1)
	run := d.handler.turns.runner
	d.handler.turns.runner = func(ctx context.Context, in agent.Request) (json.RawMessage, error) {
		finalize := in.FinalizeTurn
		in.FinalizeTurn = func(ctx context.Context, verify conversation.TurnVerification) error {
			started := time.Now()
			err := finalize(ctx, verify)
			finalized <- completion{time.Since(started), err}
			return err
		}
		return run(ctx, in)
	}
	o := st14Send(t, d, st14MealRequest, st14Search(),
		afterPhase1BTool("search_menu", "query", func(raw json.RawMessage) (model.Message, error) {
			got, err := st14SearchResult(raw, "success", "n1-v", "n2-v")
			if err != nil {
				return model.Message{}, err
			}
			if _, err = writer.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
				return model.Message{}, err
			}
			go func() {
				// Keep the competing writer locked past the accepted deadline.
				timer := time.NewTimer(1500 * time.Millisecond)
				defer timer.Stop()
				<-timer.C
				_, err := writer.ExecContext(t.Context(), "ROLLBACK")
				unlocked <- err
			}()
			return st14Proposal("finish", "recommend", got.Data.ID, "n1-v"), nil
		}))
	o.want(t, "failed", "", 2)
	if err := <-unlocked; err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-finalized:
		t.Logf("SQLite busy_timeout=%dms, turn deadline=%s, finalization returned after %s", busyMS, deadline, got.duration)
		if got.duration > deadline+200*time.Millisecond || !errors.Is(got.err, context.DeadlineExceeded) ||
			!strings.Contains(string(o.turn.Error), "model_timeout") {
			t.Fatalf("finalization ignored the turn deadline: %s, error=%v, terminal=%s", got.duration, got.err, o.turn.Error)
		}
	default:
		t.Fatal("finalization callback did not return")
	}
	// The writer reservation and SQLite pool must be reusable after rollback.
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.QueryRowContext(t.Context(), "PRAGMA busy_timeout").Scan(&busyMS); err != nil || busyMS != 5000 {
		t.Fatalf("busy timeout leaked from verification: %d, %v", busyMS, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), deadline)
	defer cancel()
	if _, err := conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatalf("could not reserve released writer: %v", err)
	}
	if _, err := conn.ExecContext(ctx, "ROLLBACK"); err != nil {
		t.Fatal(err)
	}
}
