package httpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/agent"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/platform/store"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/feedback"
)

func TestChooseDisplayedCard(t *testing.T) {
	d := followupMenu(t)
	d.sql("UPDATE food SET active=0 WHERE id='r4'")
	r := d.send("pick", "就吃第二个", "answer", askTool("choose_card", "{}"))
	if !strings.Contains(r.Text, "禾香档") || !strings.Contains(r.Text, "牛肉面") {
		t.Fatal(r.Text)
	}
	path := "conversations/" + d.conv
	saved := d.request("GET", path+"/requests/pick", d.token, "")
	var turn conversation.Turn
	var result struct {
		Choice feedback.Choice `json:"choice"`
	}
	if json.Unmarshal(saved.Body.Bytes(), &turn) != nil || json.Unmarshal(turn.Result, &result) != nil || result.Choice.ID == "" || result.Choice.VariantID != "r4-v" || result.Choice.FoodID != "r4" {
		t.Fatal(saved.Body)
	}
	url := "me/meal-choices/" + result.Choice.ID
	if w := d.request("GET", url, d.login("b"), ""); w.Code != 404 {
		t.Fatal(w.Code, w.Body)
	}
	if w := d.request("DELETE", url, d.token, ""); w.Code != 204 {
		t.Fatal(w.Code, w.Body)
	}
	if w := d.request("POST", path+"/messages", d.token, `{"client_message_id":"pick","text":"就吃第二个"}`); w.Body.String() != saved.Body.String() {
		t.Fatal(w.Body)
	}
	if w := d.request("GET", url, d.token, ""); w.Code != 404 {
		t.Fatal(w.Body)
	}
	d.newConversation()
	d.send("pick", "就吃第二个", "clarification", askTool("choose_card", "{}"))
}

func TestChooseDisplayedCardRollback(t *testing.T) {
	d := followupMenu(t)
	d.sql("CREATE TRIGGER fail_choice_text BEFORE UPDATE OF text ON message BEGIN SELECT RAISE(ABORT,'test'); END")
	r := d.send("pick", "就吃第二个", "failed", askTool("choose_card", "{}"))
	var n int
	if err := d.db.QueryRow("SELECT count(*) FROM meal_choice").Scan(&n); err != nil || n != 0 || strings.Contains(r.stream, "已保存") {
		t.Fatal(n, err, r.stream)
	}
}

func TestChoiceNeverFallsBackAcrossAlternativeCards(t *testing.T) {
	d := followupMenu(t)
	newer, _, err := conversation.Accept(t.Context(), d.db, "a", d.conv, "newer", "换个预算")
	if err != nil {
		t.Fatal(err)
	}
	if err = conversation.Complete(t.Context(), d.db, newer.RequestID, json.RawMessage(`{"kind":"no_results","text":"只有备选","cards":[],"alternatives":[{"food_id":"r1","variant_id":"r1-v"},{"food_id":"r2","variant_id":"r2-v"}]}`)); err != nil {
		t.Fatal(err)
	}
	d.send("choose", "就吃第二个", "clarification", askTool("choose_card", "{}"))
}

// Disconnect after acceptance, hold the real agent while a retry arrives,
// then reopen SQLite and check that the same receipt can still be recovered.
func TestChoiceDisconnectAndRestart(t *testing.T) {
	d := followupMenu(t)
	release := make(chan struct{})
	resume := sync.OnceFunc(func() { close(release) })
	run := agent.NewDialogue(d.db, d.clock, d.model)
	h := NewHandlerWithRunner(d.db, func(ctx context.Context, in agent.Request) (json.RawMessage, error) {
		select {
		case <-release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		return run(ctx, in)
	})
	defer h.Close()
	srv := httptest.NewServer(h)
	defer srv.Close()
	defer resume()
	request, login := testClient(t, h)
	token := login("a")
	path := "conversations/" + d.conv + "/messages"
	const body = `{"client_message_id":"pick","text":"就吃第二个"}`
	d.model.replies <- askTool("choose_card", "{}")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", srv.URL+"/api/v1/"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	resp.Body.Close()
	if err != nil || line != "event: accepted\n" {
		t.Fatal(line, err)
	}
	pending := request("POST", path, token, body)
	var turn conversation.Turn
	if json.Unmarshal(pending.Body.Bytes(), &turn) != nil || turn.Status != "pending" {
		t.Fatal(pending.Body)
	}
	resume()
	for {
		saved, err := conversation.LookupTurn(ctx, d.db, "a", d.conv, "pick")
		if err != nil {
			t.Fatal(err)
		}
		if saved.Status != "pending" {
			if saved.Status != "completed" || saved.RequestID != turn.RequestID {
				t.Fatal(saved)
			}
			turn = saved
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(5 * time.Millisecond):
		}
	}
	h.Close()
	d.handler.Close()
	if err = d.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(t.Context(), d.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { reopened.Close() })
	d.db = reopened
	d.start()
	replay := d.request("POST", path, d.token, body)
	var again conversation.Turn
	if json.Unmarshal(replay.Body.Bytes(), &again) != nil || again.RequestID != turn.RequestID || string(again.Result) != string(turn.Result) {
		t.Fatal(replay.Body)
	}
	var n int
	if err := d.db.QueryRow("SELECT count(*) FROM meal_choice WHERE user_id='a' AND variant_id='r4-v'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

func TestChoiceRemovedVariantClarifies(t *testing.T) {
	d := followupMenu(t)
	d.sql("UPDATE food SET variants_json='[]' WHERE id='r4'")
	r := d.send("pick", "就吃第二个", "clarification", askTool("choose_card", "{}"))
	if strings.Contains(r.stream, "已将") || !strings.Contains(r.Text, "规格已变更") {
		t.Fatal(r.stream)
	}
}
