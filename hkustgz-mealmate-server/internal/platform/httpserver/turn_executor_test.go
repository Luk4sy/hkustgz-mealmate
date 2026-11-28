package httpserver

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/agent"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

const executorTestBody = `{"client_message_id":"turn","text":"午餐"}`

type interruptedPriceStream struct{ *httptest.ResponseRecorder }

func (interruptedPriceStream) FlushError() error { return io.ErrClosedPipe }

func TestPricePublicationAfterStreamEndsBeforeExecution(t *testing.T) {
	traces := stage1Capture(t)
	db := seedAccountsDB(t, filepath.Join(t.TempDir(), "price-publication.db"))
	release := make(chan struct{})
	const observationID = "price-observation-after-stream"
	h := NewHandlerWithRunner(db, func(ctx context.Context, in agent.Request) (json.RawMessage, error) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
		}
		in.PriceObservation(observationID, false)
		in.PriceObservation(observationID, true)
		return json.RawMessage(`{"text":"当前价格为20元"}`), nil
	})
	defer h.Close()
	_, token, id := executorTestConversation(t, h)
	source, fresh, err := conversation.Accept(t.Context(), db, "a", id, "price-source", "看看这道菜")
	if err != nil || !fresh {
		t.Fatalf("reserve source card: fresh=%v err=%v", fresh, err)
	}
	if err := conversation.Complete(t.Context(), db, source.RequestID, json.RawMessage(
		`{"text":"14元","cards":[{"restaurant_id":"r","food_id":"r4","variant_id":"r4-v"}]}`,
	)); err != nil {
		t.Fatal(err)
	}
	ref := conversation.CardRef{MessageID: source.AssistantMessage, RestaurantID: "r", FoodID: "r4", VariantID: "r4-v"}
	const client = "price-disconnected"
	req := httptest.NewRequest("POST", "/api/v1/conversations/"+id+"/messages", strings.NewReader(stage1Body(t, client, ref)))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := interruptedPriceStream{httptest.NewRecorder()}
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "event: accepted") || strings.Contains(rec.Body.String(), "event: result") || strings.Contains(traces.text(), observationID) {
		t.Fatalf("unexpected publication before worker started: SSE %s, logs %s", rec.Body, traces.text())
	}

	close(release)
	h.turns.workers.Wait()
	turn, err := conversation.LookupTurn(t.Context(), db, "a", id, client)
	if err != nil || turn.Status != "completed" || !strings.Contains(string(turn.Result), "20元") {
		t.Fatalf("detached worker did not commit: %+v, %v", turn, err)
	}
	var matched []map[string]any
	for _, line := range strings.Split(traces.text(), "\n") {
		var event map[string]any
		if json.Unmarshal([]byte(line), &event) == nil && event["msg"] == "result_publication" && event["request_id"] == turn.RequestID {
			matched = append(matched, event)
		}
	}
	if len(matched) != 1 {
		t.Fatalf("want one detached publication event, got %v", matched)
	}
	event := matched[0]
	if event["adopted_observation_id"] != observationID || event["assistant_message_id"] != turn.AssistantMessage ||
		event["persisted_status"] != "completed" || event["commit_result"] != "committed" ||
		event["sse_terminal_attempted"] != false || event["sse_terminal_written"] != false ||
		event["sse_done_attempted"] != false || event["sse_done_written"] != false {
		t.Fatalf("unexpected detached publication: %v", event)
	}
}

func executorTestConversation(t *testing.T, h *Handler) (apiRequest, string, string) {
	t.Helper()
	request, login := testClient(t, h)
	token := login("a")
	created := request("POST", "conversations", token, "")
	var conv conversation.Summary
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &conv) != nil || conv.ID == "" {
		t.Fatal(created.Body)
	}
	return request, token, conv.ID
}

func executorTestState(ctx context.Context, in agent.Request) (json.RawMessage, error) {
	in.MealSearchChange.Set(&conversation.MealSearch{
		Meal: "lunch", At: time.Date(2026, 11, 26, 4, 0, 0, 0, time.UTC),
		Seen: map[string]bool{},
	})
	in.Emit = nil
	return agent.FixedReply(ctx, in)
}

// AF-AT21 exercises the real shutdown path while a separate HTTP submission
// holds the admission lock and waits for a SQLite connection.
func TestHandlerCloseCancelsBlockedAdmission(t *testing.T) {
	db := seedAccountsDB(t, filepath.Join(t.TempDir(), "shutdown-admission.db"))
	db.SetMaxOpenConns(1)
	running := make(chan struct{})
	canceled := make(chan struct{})
	var calls atomic.Int32
	h := NewHandlerWithRunner(db, func(ctx context.Context, in agent.Request) (json.RawMessage, error) {
		if calls.Add(1) != 1 {
			return agent.FixedReply(ctx, in)
		}
		close(running)
		<-ctx.Done()
		close(canceled)
		return nil, ctx.Err()
	})
	defer h.Close()
	request, token, first := executorTestConversation(t, h)
	created := request("POST", "conversations", token, "")
	var second conversation.Summary
	if created.Code != http.StatusCreated || json.Unmarshal(created.Body.Bytes(), &second) != nil || second.ID == "" {
		t.Fatal(created.Body)
	}
	firstPath := "conversations/" + first + "/messages"
	secondPath := "conversations/" + second.ID + "/messages"
	firstReply := make(chan *httptest.ResponseRecorder, 1)
	go func() { firstReply <- request("POST", firstPath, token, executorTestBody) }()
	select {
	case <-running:
	case <-time.After(5 * time.Second):
		t.Fatal("first worker did not start")
	}

	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	waitCount := db.Stats().WaitCount
	secondReply := make(chan *httptest.ResponseRecorder, 1)
	go func() { secondReply <- request("POST", secondPath, token, executorTestBody) }()
	waitCtx, stopWaiting := context.WithTimeout(t.Context(), 5*time.Second)
	defer stopWaiting()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for db.Stats().WaitCount == waitCount {
		select {
		case <-tick.C:
		case <-waitCtx.Done():
			t.Fatal("second submission did not enter SQLite connection pool wait")
		}
	}

	closed := make(chan struct{})
	go func() {
		h.Close()
		close(closed)
	}()
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Error("Handler.Close did not cancel the first worker while SQLite was occupied")
	}
	var rejected *httptest.ResponseRecorder
	select {
	case rejected = <-secondReply:
	case <-time.After(time.Second):
		t.Error("second submission was still waiting for SQLite after shutdown")
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if rejected == nil {
		select {
		case rejected = <-secondReply:
		case <-time.After(5 * time.Second):
			t.Fatal("second submission did not exit")
		}
	}
	if rejected.Code != http.StatusServiceUnavailable || !strings.Contains(rejected.Body.String(), `"code":"conversation_unavailable"`) {
		t.Errorf("second submission returned HTTP %d: %s", rejected.Code, rejected.Body)
	}
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Handler.Close did not join the first worker")
	}
	select {
	case reply := <-firstReply:
		body := reply.Body.String()
		if reply.Code != http.StatusOK || !strings.Contains(body, "event: accepted") ||
			!strings.Contains(body, "event: error") || !strings.Contains(body, "event: done") ||
			!strings.Contains(body, `"code":"server_interrupted"`) || strings.Contains(body, "event: result") {
			t.Errorf("first submission returned HTTP %d: %s", reply.Code, body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("first submission did not receive its terminal result")
	}
	saved, err := conversation.LookupTurn(t.Context(), db, "a", first, "turn")
	var failure conversation.Failure
	if err != nil || saved.Status != "failed" || json.Unmarshal(saved.Error, &failure) != nil || failure.Code != "server_interrupted" {
		t.Errorf("first turn after shutdown = %+v, err = %v", saved, err)
	}
	var count int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM conversation_turn WHERE conversation_id=?", second.ID).Scan(&count); err != nil || count != 0 {
		t.Errorf("second conversation has %d turn(s), err = %v", count, err)
	}
	if calls.Load() != 1 {
		t.Errorf("runner executed %d times, want only the first turn", calls.Load())
	}
}

// AF-AT21 covers the context that reaches the success transaction, including an
// HTTP-only cancellation that must not cancel that transaction.
func TestTurnCancelledBeforeCommit(t *testing.T) {
	for _, tc := range []struct {
		name, status, failure string
	}{
		{"service shutdown", "failed", "server_interrupted"},
		{"worker deadline", "failed", "model_timeout"},
		{"HTTP cancellation", "completed", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := seedAccountsDB(t, filepath.Join(t.TempDir(), "commit-context.db"))
			var runContext context.Context
			var calls atomic.Int32
			h := NewHandlerWithRunner(db, func(ctx context.Context, in agent.Request) (json.RawMessage, error) {
				runContext = ctx
				calls.Add(1)
				if in.Budget == nil {
					t.Error("missing per-turn budget")
				}
				return executorTestState(ctx, in)
			})
			defer h.Close()
			if tc.name == "worker deadline" {
				h.turns.timeout = 50 * time.Millisecond
			}
			httpCtx, disconnect := context.WithCancel(t.Context())
			defer disconnect()
			h.turns.commit = func(ctx context.Context, db *sql.DB, id string, result json.RawMessage, change conversation.MealSearchChange) error {
				if ctx != runContext || ctx.Err() != nil {
					t.Errorf("success write received a detached or canceled context: %v", ctx.Err())
				}
				switch tc.name {
				case "service shutdown":
					h.turns.stop()
				case "worker deadline":
					select {
					case <-ctx.Done():
					case <-time.After(time.Second):
						t.Error("deadline did not reach the success write")
					}
				case "HTTP cancellation":
					disconnect()
					if ctx.Err() != nil {
						t.Error("HTTP cancellation reached the success write")
					}
				}
				return conversation.CompleteWithMealSearch(ctx, db, id, result, change)
			}
			request, token, id := executorTestConversation(t, h)
			path := "conversations/" + id
			r := httptest.NewRequestWithContext(httpCtx, "POST", "/api/v1/"+path+"/messages", strings.NewReader(executorTestBody))
			r.Header.Set("Authorization", "Bearer "+token)
			stream := httptest.NewRecorder()
			h.ServeHTTP(stream, r)
			if tc.name == "HTTP cancellation" {
				h.turns.workers.Wait()
			}
			saved, err := conversation.LookupTurn(t.Context(), db, "a", id, "turn")
			if err != nil || saved.Status != tc.status {
				t.Fatalf("saved = %+v, err = %v, stream = %s", saved, err, stream.Body)
			}
			if tc.failure != "" {
				var failure conversation.Failure
				if json.Unmarshal(saved.Error, &failure) != nil || failure.Code != tc.failure ||
					strings.Contains(stream.Body.String(), "event: result") || !strings.Contains(stream.Body.String(), "event: error") {
					t.Fatalf("error = %s, stream = %s", saved.Error, stream.Body)
				}
			}
			assertExecutorCommitState(t, db, id, saved)
			if tc.name != "service shutdown" {
				assertExecutorReplay(t, request, token, path, saved, calls.Load)
			}
		})
	}
}

// AF-AT18/21 check the durable outcome of an ambiguous completion. The
// injected error simulates what the executor sees, using real SQLite writes.
func TestTurnUncertainCommitReadback(t *testing.T) {
	for _, tc := range []struct {
		name, status, code string
	}{
		{"commit succeeded and worker canceled", "completed", ""},
		{"already failed", "failed", "server_interrupted"},
		{"commit did not persist", "failed", "conversation_unavailable"},
		{"readback unavailable", "pending", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := seedAccountsDB(t, filepath.Join(t.TempDir(), "uncertain.db"))
			var calls atomic.Int32
			h := NewHandlerWithRunner(db, func(ctx context.Context, in agent.Request) (json.RawMessage, error) {
				calls.Add(1)
				return executorTestState(ctx, in)
			})
			defer h.Close()
			request, token, id := executorTestConversation(t, h)
			path := "conversations/" + id
			var attemptedID, readID string
			h.turns.commit = func(ctx context.Context, db *sql.DB, requestID string, result json.RawMessage, change conversation.MealSearchChange) error {
				attemptedID = requestID
				switch tc.name {
				case "commit succeeded and worker canceled":
					if err := conversation.CompleteWithMealSearch(ctx, db, requestID, result, change); err != nil {
						t.Error(err)
						return err
					}
					h.turns.stop()
				case "already failed":
					if err := conversation.Fail(ctx, db, requestID, conversation.Failure{Code: tc.code, Message: "interrupted", Retryable: true}); err != nil {
						t.Error(err)
						return err
					}
				}
				return errors.New("injected COMMIT result error")
			}
			read := h.turns.readStatus
			h.turns.readStatus = func(ctx context.Context, db *sql.DB, requestID string) (string, error) {
				readID = requestID
				deadline, bounded := ctx.Deadline()
				if ctx.Err() != nil || !bounded || time.Until(deadline) > 5*time.Second {
					t.Error("readback should use a fresh bounded context")
				}
				if tc.name == "readback unavailable" {
					return "", errors.New("injected state read error")
				}
				return read(ctx, db, requestID)
			}
			stream := request("POST", path+"/messages", token, executorTestBody).Body.String()
			saved, err := conversation.LookupTurn(t.Context(), db, "a", id, "turn")
			if err != nil || saved.Status != tc.status || attemptedID != saved.RequestID || readID != saved.RequestID {
				t.Fatalf("saved = %+v, commit ID = %q, read ID = %q, error = %v", saved, attemptedID, readID, err)
			}
			switch tc.status {
			case "completed":
				if !strings.Contains(stream, "event: result\ndata: "+string(saved.Result)) || !strings.Contains(stream, "event: done") || strings.Contains(stream, "event: error") {
					t.Fatal(stream)
				}
			case "failed":
				var failure conversation.Failure
				if json.Unmarshal(saved.Error, &failure) != nil || failure.Code != tc.code || !strings.Contains(stream, "event: error") ||
					!strings.Contains(stream, "event: done") || strings.Contains(stream, "event: result") {
					t.Fatalf("error = %s, stream = %s", saved.Error, stream)
				}
			case "pending":
				if !strings.Contains(stream, "event: accepted") || strings.Contains(stream, "event: result") ||
					strings.Contains(stream, "event: error") || strings.Contains(stream, "event: done") {
					t.Fatal(stream)
				}
			}
			assertExecutorCommitState(t, db, id, saved)
			if tc.status == "completed" {
				// A replacement handler must read the committed result without
				// executing the runner again, even after the first one was stopped.
				restarted := NewHandlerWithRunner(db, func(context.Context, agent.Request) (json.RawMessage, error) {
					calls.Add(1)
					return nil, errors.New("unexpected restart execution")
				})
				defer restarted.Close()
				var login func(string) string
				request, login = testClient(t, restarted)
				token = login("a")
			}
			assertExecutorReplay(t, request, token, path, saved, calls.Load)
		})
	}
}

func assertExecutorCommitState(t *testing.T, db *sql.DB, id string, turn conversation.Turn) {
	t.Helper()
	state, err := conversation.ReadMealSearch(t.Context(), db, "a", id)
	if err != nil || (turn.Status == "completed") != (state != nil) {
		t.Fatalf("search state = %+v, error = %v", state, err)
	}
	var text string
	if err := db.QueryRowContext(t.Context(), "SELECT text FROM message WHERE id=?", turn.AssistantMessage).Scan(&text); err != nil {
		t.Fatal(err)
	}
	if turn.Status == "completed" {
		if state.Meal != "lunch" || text != "测试回复：你的消息已保存。" {
			t.Fatalf("saved state = %+v, assistant text = %q", state, text)
		}
	} else if text != "" {
		t.Fatalf("uncommitted assistant text: %q", text)
	}
}

func assertExecutorReplay(t *testing.T, request apiRequest, token, path string, saved conversation.Turn, calls func() int32) {
	t.Helper()
	replay := request("POST", path+"/messages", token, executorTestBody)
	var got conversation.Turn
	if replay.Code != http.StatusOK || json.Unmarshal(replay.Body.Bytes(), &got) != nil || !reflect.DeepEqual(got, saved) || calls() != 1 {
		t.Fatalf("replay = %d %s, runner calls = %d", replay.Code, replay.Body, calls())
	}
}
