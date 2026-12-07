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

// Hold the runner after delivering its first delta. Changing the add-on while
// the browser can already read the location proves the second read is live.
func TestVerifiedFactStream(t *testing.T) {
	for _, fault := range []bool{false, true} {
		name := "updated price"
		if fault {
			name = "second lookup fails"
		}
		t.Run(name, func(t *testing.T) {
			d := followupMenu(t)
			release := make(chan struct{})
			resume := sync.OnceFunc(func() { close(release) })
			run := agent.NewDialogue(d.db, d.clock, d.model)
			h := NewHandlerWithRunner(d.db, func(ctx context.Context, in agent.Request) (json.RawMessage, error) {
				publish := in.Emit
				in.Emit = func(u agent.Update) {
					publish(u)
					if u.Name == agent.TextDelta {
						select {
						case <-release:
						case <-ctx.Done():
						}
					}
				}
				return run(ctx, in)
			})
			defer h.Close()
			srv := httptest.NewServer(h)
			defer srv.Close()
			defer resume()
			request, login := testClient(t, h)
			token := login("a")
			path := "conversations/" + d.conv
			const body = `{"client_message_id":"two-facts","text":"第一家在哪？第二个加蛋多少钱？"}`
			d.model.replies <- askTool("lookup_fact", `{"kind":"snapshot","positions":[1,2]}`)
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
			defer resp.Body.Close()
			scanner := bufio.NewScanner(resp.Body)
			var event, preview, terminal, done string
			var failed bool
			var count int
			for scanner.Scan() {
				line := scanner.Text()
				if e, ok := strings.CutPrefix(line, "event: "); ok {
					event = e
					continue
				}
				data, ok := strings.CutPrefix(line, "data: ")
				if !ok {
					continue
				}
				switch event {
				case "text_delta", "result":
					var part struct{ Text string }
					if err := json.Unmarshal([]byte(data), &part); err != nil {
						t.Fatal(err)
					}
					if event == "result" {
						terminal = part.Text
						continue
					}
					count++
					preview += part.Text
					if count == 1 {
						if !strings.Contains(part.Text, "学生活动中心二层") || strings.Contains(part.Text, "加蛋") {
							t.Fatalf("first live delta = %q", part.Text)
						}
						if fault {
							d.sql("ALTER TABLE food RENAME TO temporarily_missing_food")
						} else {
							d.sql("UPDATE food SET variants_json=json_remove(variants_json,'$[0].addons') WHERE id='r4'")
						}
						resume()
					}
				case "error":
					failed = true
				case "done":
					done = data
				}
			}
			if err := scanner.Err(); err != nil {
				t.Fatal(err)
			}
			replay := request("POST", path+"/messages", token, body)
			lookup := request("GET", path+"/requests/two-facts", token, "")
			if replay.Code != 200 || replay.Body.String() != lookup.Body.String() {
				t.Fatal(replay.Body, lookup.Body)
			}
			var saved conversation.Turn
			if err := json.Unmarshal(lookup.Body.Bytes(), &saved); err != nil {
				t.Fatal(err)
			}
			history := request("GET", path+"/messages", token, "")
			var page conversation.HistoryPage
			if history.Code != 200 || json.Unmarshal(history.Body.Bytes(), &page) != nil {
				t.Fatal(history.Body)
			}
			var found bool
			for _, msg := range page.Items {
				if msg.ID != saved.AssistantMessage {
					continue
				}
				found = true
				if msg.Status != saved.Status || string(msg.Result) != string(saved.Result) || (!fault && msg.Text != preview) || (fault && strings.Contains(msg.Text, preview)) {
					t.Fatal(msg)
				}
			}
			if !found {
				t.Fatal("assistant message missing from history")
			}

			if fault {
				if count != 1 || !failed || terminal != "" || !strings.Contains(done, "failed") || saved.Status != "failed" || string(saved.Result) != "null" && len(saved.Result) > 0 {
					t.Fatal(count, done, saved)
				}
			} else {
				var result struct{ Text string }
				if json.Unmarshal(saved.Result, &result) != nil || count != 2 || failed || !strings.Contains(done, "completed") || !strings.Contains(preview, "未记录") || preview != terminal || preview != result.Text {
					t.Fatal(count, preview, terminal, done)
				}
			}
		})
	}
}

// Do not drain the preview channel until after the turn commits.
func TestSlowSubscriberStillCommits(t *testing.T) {
	db := seedAccountsDB(t, filepath.Join(t.TempDir(), "slow.db"))
	c, err := conversation.Create(t.Context(), db, "a")
	if err != nil {
		t.Fatal(err)
	}
	turns := newTurnExecutor(db, func(ctx context.Context, in agent.Request) (json.RawMessage, error) {
		for range 200 {
			in.Emit(agent.Update{Name: agent.Progress, Text: "正在核对"})
		}
		return agent.FixedReply(ctx, in)
	})
	defer turns.close()
	_, updates, err := turns.submit(t.Context(), "a", c.ID, "slow", "午餐")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for {
		saved, err := conversation.LookupTurn(ctx, db, "a", c.ID, "slow")
		if err != nil {
			t.Fatal(err)
		}
		if saved.Status == "completed" {
			if !strings.Contains(string(saved.Result), "你的消息已保存") {
				t.Fatal(saved)
			}
			break
		}
		if saved.Status != "pending" {
			t.Fatal(saved)
		}
		select {
		case <-ctx.Done():
			t.Fatal("slow subscriber blocked terminal write")
		case <-time.After(5 * time.Millisecond):
		}
	}
	count := 0
	for range updates {
		count++
	}
	if count == 0 || count >= 200 {
		t.Fatalf("expected truncated preview, got %d events", count)
	}
}
