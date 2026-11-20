package httpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/agent"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

// Reject just the successful terminal write, after the turn was accepted.
// The client must never receive a result that history cannot reproduce.
func TestFailedResultWrite(t *testing.T) {
	db, request, token, _ := testAccountsAPI(t)
	_, err := db.Exec(`CREATE TRIGGER fail_result BEFORE UPDATE OF status ON conversation_turn
 WHEN NEW.status='completed' BEGIN SELECT RAISE(ABORT,'injected'); END`)
	if err != nil {
		t.Fatal(err)
	}
	created := request("POST", "conversations", token, "")
	var c struct {
		ID string `json:"conversation_id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &c); err != nil || c.ID == "" {
		t.Fatal(created.Body)
	}
	path := "conversations/" + c.ID
	body := `{"client_message_id":"test","text":"test"}`
	w := request("POST", path+"/messages", token, body)
	stream := w.Body.String()
	if w.Code != 200 || strings.Contains(stream, "event: result") || !strings.Contains(stream, "event: error") || !strings.Contains(stream, `"status":"failed"`) {
		t.Fatal(stream)
	}
	w = request("GET", path+"/requests/test", token, "")
	var turn struct {
		Status string
		Error  struct {
			Code      string
			Retryable bool
		}
	}
	if json.Unmarshal(w.Body.Bytes(), &turn) != nil || turn.Status != "failed" || turn.Error.Code != "conversation_unavailable" || !turn.Error.Retryable {
		t.Fatal(w.Body)
	}
}

func TestDisconnectDuringExecution(t *testing.T) {
	db := seedAccountsDB(t, filepath.Join(t.TempDir(), "agent.db"))
	release := make(chan struct{})
	var calls atomic.Int32
	entered := make(chan struct{}, 1)
	run := func(ctx context.Context, in agent.Request) (json.RawMessage, error) {
		calls.Add(1)
		in.Emit(agent.Update{Name: agent.Progress, Text: "正在核对测试数据"})
		in.Emit(agent.Update{Name: agent.TextDelta, Text: "测试回复："})
		select {
		case entered <- struct{}{}:
		default:
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return agent.FixedReply(ctx, in)
		}
	}
	mux := NewHandlerWithRunner(db, run)
	streamClosed := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(streamClosed)
		mux.ServeHTTP(w, r)
	}))
	defer srv.Close()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	request, login := testClient(t, mux)
	token := login("a")
	created := request("POST", "conversations", token, "")
	var c struct {
		ID string `json:"conversation_id"`
	}
	if json.Unmarshal(created.Body.Bytes(), &c) != nil || c.ID == "" {
		t.Fatal(created.Body)
	}
	path := "conversations/" + c.ID
	const body = `{"client_message_id":"pause","text":"午餐"}`
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", srv.URL+"/api/v1/"+path+"/messages", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(resp.Body)
	defer resp.Body.Close()
	for _, name := range []string{"accepted", "progress", "text_delta"} {
		line, err := reader.ReadString('\n')
		if err != nil || line != "event: "+name+"\n" {
			t.Fatalf("expected live %s before runner release, got %q (%v)", name, line, err)
		}
		if _, err = reader.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
		if _, err = reader.ReadString('\n'); err != nil {
			t.Fatal(err)
		}
	}
	resp.Body.Close()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("runner did not start")
	}
	lookup := func(method, part, body string) conversation.Turn {
		t.Helper()
		w := request(method, path+part, token, body)
		var turn conversation.Turn
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &turn) != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return turn
	}
	select {
	case <-streamClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("HTTP handler still running after disconnect while runner is blocked")
	}
	pending := lookup("POST", "/messages", body)
	if pending.Status != "pending" || pending.RequestID == "" {
		t.Fatal(pending)
	}
	for _, input := range []string{strings.Replace(body, "pause", "new", 1), strings.Replace(body, "午餐", "晚餐", 1)} {
		if w := request("POST", path+"/messages", token, input); w.Code != 409 {
			t.Fatal(w.Code, w.Body)
		}
	}
	unblock()
	for {
		got := lookup("GET", "/requests/pause", "")
		if got.Status == "completed" && got.RequestID == pending.RequestID {
			break
		}
		if got.Status != "pending" {
			t.Fatal(got)
		}
		select {
		case <-time.After(time.Millisecond * 5):
		case <-ctx.Done():
			t.Fatal("disconnected turn never completed")
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("runner called %d times", calls.Load())
	}
}

func TestInterruptedTurnCannotBeOverwritten(t *testing.T) {
	db, request, token, _ := testAccountsAPI(t)
	w := request("POST", "conversations", token, "")
	var c struct {
		ID string `json:"conversation_id"`
	}
	if json.Unmarshal(w.Body.Bytes(), &c) != nil || c.ID == "" {
		t.Fatal(w.Body)
	}
	ctx := t.Context()
	turn, fresh, err := conversation.Accept(ctx, db, "a", c.ID, "lost", "午餐")
	if err != nil || !fresh {
		t.Fatal(err, fresh)
	}
	if err := conversation.InterruptPending(ctx, db); err != nil {
		t.Fatal(err)
	}
	result, _ := agent.FixedReply(ctx, agent.Request{})
	if err := conversation.Complete(ctx, db, turn.RequestID, result); !errors.Is(err, conversation.ErrNotPending) {
		t.Fatal(err)
	}
	old, fresh, err := conversation.Accept(ctx, db, "a", c.ID, "lost", "午餐")
	var f conversation.Failure
	if err != nil || fresh || old.Status != "failed" || json.Unmarshal(old.Error, &f) != nil || f.Code != "server_interrupted" || !f.Retryable {
		t.Fatal(old, fresh, err)
	}
	if _, fresh, err := conversation.Accept(ctx, db, "a", c.ID, "manual-retry", "午餐"); err != nil || !fresh {
		t.Fatal(err, fresh)
	}
}

func TestExecutionTimeoutIsReplayable(t *testing.T) {
	db := seedAccountsDB(t, filepath.Join(t.TempDir(), "timeout.db"))
	var calls int
	mux := NewHandlerWithRunner(db, func(context.Context, agent.Request) (json.RawMessage, error) {
		calls++
		return nil, context.DeadlineExceeded
	})
	request, login := testClient(t, mux)
	token := login("a")
	w := request("POST", "conversations", token, "")
	var c struct {
		ID string `json:"conversation_id"`
	}
	if json.Unmarshal(w.Body.Bytes(), &c) != nil || c.ID == "" {
		t.Fatal(w.Body)
	}
	path := "conversations/" + c.ID + "/messages"
	const body = `{"client_message_id":"one","text":"午餐"}`
	first := request("POST", path, token, body)
	replay := request("POST", path, token, body)
	var turn conversation.Turn
	var f conversation.Failure
	if !strings.Contains(first.Body.String(), "event: error") || !strings.Contains(first.Body.String(), "event: done") ||
		json.Unmarshal(replay.Body.Bytes(), &turn) != nil || turn.Status != "failed" || json.Unmarshal(turn.Error, &f) != nil || f.Code != "model_timeout" || !f.Retryable || calls != 1 {
		t.Fatal(first.Body, replay.Body, calls)
	}
}

func TestExecutorStopsAndJoinsWorkers(t *testing.T) {
	db, request, token, _ := testAccountsAPI(t)
	created := request("POST", "conversations", token, "")
	var conv struct {
		ID string `json:"conversation_id"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &conv); err != nil || conv.ID == "" {
		t.Fatal(created.Body)
	}
	turns := newTurnExecutor(db, func(ctx context.Context, _ agent.Request) (json.RawMessage, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	})
	_, finished, err := turns.submit(t.Context(), "a", conv.ID, "first", "午餐")
	if err != nil || finished == nil {
		t.Fatal("submit", err)
	}
	turns.close()
	select {
	case <-finished:
	default:
		t.Fatal("worker still active after shutdown")
	}
	saved, err := conversation.LookupTurn(t.Context(), db, "a", conv.ID, "first")
	var f conversation.Failure
	if err != nil || saved.Status != "failed" || json.Unmarshal(saved.Error, &f) != nil || f.Code != "server_interrupted" || !f.Retryable {
		t.Fatal(saved, err)
	}
	if _, _, err := turns.submit(t.Context(), "a", conv.ID, "late", "午餐"); err == nil {
		t.Fatal("admitted after shutdown")
	}
}

func TestRunnerPanicIsStored(t *testing.T) {
	db := seedAccountsDB(t, filepath.Join(t.TempDir(), "panic.db"))
	h := NewHandlerWithRunner(db, func(context.Context, agent.Request) (json.RawMessage, error) { panic("runner failed") })
	defer h.Close()
	request, login := testClient(t, h)
	token := login("a")
	created := request("POST", "conversations", token, "")
	var conv struct {
		ID string `json:"conversation_id"`
	}
	if json.Unmarshal(created.Body.Bytes(), &conv) != nil || conv.ID == "" {
		t.Fatal(created.Body)
	}
	path := "conversations/" + conv.ID
	w := request("POST", path+"/messages", token, `{"client_message_id":"panic","text":"午餐"}`)
	saved := request("GET", path+"/requests/panic", token, "")
	var turn conversation.Turn
	var f conversation.Failure
	if !strings.Contains(w.Body.String(), "event: error") || saved.Code != 200 || json.Unmarshal(saved.Body.Bytes(), &turn) != nil || turn.Status != "failed" || json.Unmarshal(turn.Error, &f) != nil || f.Code != "agent_unavailable" {
		t.Fatal(w.Body, saved.Body)
	}
}
