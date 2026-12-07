package httpserver

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/agent"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

type batchReply struct {
	Kind, Text string
	Partial    bool
	Warnings   []string
	Cards      []struct {
		FoodID string `json:"food_id"`
	}
}

func TestNextBatchChat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "meal.db")
	db := seedAccountsDB(t, path)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO user_profile VALUES('a','饭','无忌口','today'),('b','饭','无忌口','today');
 INSERT INTO restaurant(id,code,name,hours_json) VALUES('r','r','食堂','[{"weekdays":[1,2,3,4,5,6,7],"start_minute":1020,"end_minute":1200,"parse_status":"parsed"}]')`)
	add := func(i int, name string, price string, active bool) {
		id := fmt.Sprintf("f%02d", i)
		variants := fmt.Sprintf(`[{"variant_id":"%s:base","price_yuan":%s,"active":%t}]`, id, price, active)
		if i == 0 {
			variants = fmt.Sprintf(`[{"variant_id":"%s:a","price_yuan":9,"active":true},{"variant_id":"%s:b","price_yuan":11,"active":true}]`, id, id)
		}
		exec(`INSERT INTO food(id,code,name,restaurant_id,variants_json,source_csv_row,workbook_sha256,review_hold) VALUES(?,?,?,'r',?,?,lower(hex(zeroblob(32))),0)`, id, id, name, variants, i+1)
	}
	for i := 0; i < 7; i++ {
		add(i, "炒饭", "12", true)
	}
	add(7, "白米饭", "1", true)
	add(8, "盖饭", "null", true)
	add(9, "炒饭", "1", false)
	add(10, "炒饭", "12.01", true)
	var h *Handler
	var request apiRequest
	var token, bob string
	start := func() {
		h = NewHandlerWithRunner(db, agent.NewLocalMenu(db))
		var login func(string) string
		request, login = testClient(t, h)
		token = login("a")
		bob = login("b")
	}
	start()
	defer func() { h.Close() }()
	newConv := func(user string) string {
		t.Helper()
		w := request("POST", "conversations", user, "")
		var out struct {
			ID string `json:"conversation_id"`
		}
		if json.Unmarshal(w.Body.Bytes(), &out) != nil || out.ID == "" {
			t.Fatal(w.Body)
		}
		return "conversations/" + out.ID
	}
	conv := newConv(token)
	send := func(id, text string) batchReply {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"text": text, "client_message_id": id})
		w := request("POST", conv+"/messages", token, string(body))
		var turn conversation.Turn
		lookup := request("GET", conv+"/requests/"+id, token, "")
		if w.Code != 200 || json.Unmarshal(lookup.Body.Bytes(), &turn) != nil || turn.Status != "completed" {
			t.Fatalf("send %s: %d %s %s", id, w.Code, w.Body, lookup.Body)
		}
		if strings.Contains(w.Header().Get("Content-Type"), "text/event-stream") {
			if !strings.Contains(w.Body.String(), "event: result\ndata: "+string(turn.Result)) {
				t.Fatal("SSE and lookup differ")
			}
		} else {
			var replay conversation.Turn
			if json.Unmarshal(w.Body.Bytes(), &replay) != nil || !reflect.DeepEqual(replay, turn) {
				t.Fatal("replay differs")
			}
		}
		var out batchReply
		if json.Unmarshal(turn.Result, &out) != nil {
			t.Fatal(string(turn.Result))
		}
		return out
	}
	seen := map[string]bool{}
	check := func(out batchReply, n int) {
		t.Helper()
		if len(out.Cards) != n || (n > 0 && out.Kind != "recommendation") || (n == 0 && out.Kind != "no_results") || out.Partial != (n > 0 && n < 3) {
			t.Fatalf("%+v, want %d", out, n)
		}
		for _, card := range out.Cards {
			if seen[card.FoodID] {
				t.Fatalf("duplicate food %s", card.FoodID)
			}
			seen[card.FoodID] = true
		}
	}
	const first = "晚饭12元以内吃饭"
	for _, tc := range []struct{ name, followup, kind, next string }{
		{"clarify cheaper", "再便宜一点", "clarification", "换一批"},
		{"book recommendation is outside scope", "推荐一本小说", "answer", "换一批"},
		{"question about breakfast hours", "明天早餐几点营业", "clarification", "换一批"},
		{"stall hours after mentioning noodles", "明天早餐吃面的档口几点营业？", "clarification", "换一批"},
		{"stall hours with subject", "我明天早餐想吃牛肉面的那家店什么时候开门？", "clarification", "换一批"},
		{"interview is outside scope", "帮我准备明天的面试", "answer", "换一批"},
		{"unconfirmed meal-like wording", "便宜的是什么意思", "clarification", "换一批"},
		{"Chinese ellipsis", "", "", "换一批……"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previous := conv
			conv = newConv(token)
			defer func() { conv = previous }()
			readState := func() *conversation.MealSearch {
				t.Helper()
				state, err := conversation.ReadMealSearch(t.Context(), db, "a", strings.TrimPrefix(conv, "conversations/"))
				if err != nil || state == nil {
					t.Fatalf("missing saved search: %v", err)
				}
				return state
			}
			if firstBatch := send("first", first); len(firstBatch.Cards) != 3 {
				t.Fatal(firstBatch)
			}
			before := readState()
			if tc.followup != "" {
				if out := send("clarify", tc.followup); out.Kind != tc.kind || len(out.Cards) != 0 {
					t.Fatal(out)
				}
				if !reflect.DeepEqual(before, readState()) {
					t.Fatal("clarification changed saved search")
				}
			}
			next := send("more", tc.next)
			want := []string{"f03", "f04", "f05"}
			if next.Kind != "recommendation" || len(next.Cards) != len(want) {
				t.Fatalf("next batch: %+v", next)
			}
			for i, id := range want {
				if next.Cards[i].FoodID != id || before.Seen[id] {
					t.Fatalf("unexpected next batch: %+v", next.Cards)
				}
				before.Seen[id] = true
			}
			if !reflect.DeepEqual(before, readState()) {
				t.Fatal("expected only new food IDs to change")
			}
		})
	}
	check(send("one", first), 3)
	if send("where", "第二个在哪？").Kind != "answer" {
		t.Fatal("location")
	}
	// A fresh handler, connection pool and login must continue the committed search.
	h.Close()
	var err error
	db, err = sql.Open("sqlite3", path+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	start()
	b := send("two", " 换一批！ ")
	check(b, 3)
	var history conversation.HistoryPage
	response := request("GET", conv+"/messages", token, "")
	if err := json.Unmarshal(response.Body.Bytes(), &history); err != nil || len(history.Items) != 6 {
		t.Fatal(response.Body, err)
	}
	var stored batchReply
	if json.Unmarshal(history.Items[5].Result, &stored) != nil || !reflect.DeepEqual(stored, b) {
		t.Fatal("second batch differs in history")
	}
	if !reflect.DeepEqual(send("two", " 换一批！ "), b) {
		t.Fatal("different replay")
	}
	last := send("three", "换一批")
	check(last, 1)
	if len(last.Warnings) != 1 || !strings.Contains(last.Warnings[0], "只剩 1 道") {
		t.Fatal(last)
	}
	empty := send("four", "换一批")
	check(empty, 0)
	if !strings.Contains(empty.Text, "暂时没有其他") {
		t.Fatal(empty)
	}
	if !seen["f06"] || seen["f07"] || seen["f08"] || seen["f09"] || seen["f10"] {
		t.Fatal(seen)
	}
	add(11, "卤肉饭", "12", true)
	check(send("five", "换一批"), 1)
	original := conv
	conv = newConv(token)
	if send("none", "换一批").Kind != "clarification" {
		t.Fatal("other conversation")
	}
	conv = newConv(bob)
	alice := token
	token = bob
	if send("none", "换一批").Kind != "clarification" {
		t.Fatal("other user")
	}
	token = alice
	conv = original
	for _, nextMeal := range []string{
		"明天早餐吃什么", "请问明天早餐吃什么", "你好，请问，明天早餐吃什么？", "来一份面",
		"我明天早餐想吃牛肉面", "明天我早餐想吃牛肉面", "明天早餐我想吃牛肉面", "我打算明天早餐吃牛肉面",
		"明天早餐吃面，不要花生", "明天早餐想吃牛肉面", "明天早餐预算十五块，想吃牛肉面", "明天早餐不要花生，想吃牛肉面",
	} {
		t.Run(nextMeal, func(t *testing.T) {
			previous := conv
			conv = newConv(token)
			defer func() { conv = previous }()
			if out := send("first", first); len(out.Cards) != 3 {
				t.Fatal(out)
			}
			out := send("changed", nextMeal)
			if out.Kind != "clarification" || len(out.Cards) != 0 {
				t.Fatal(out)
			}
			if nextMeal == "来一份面" && !(strings.Contains(out.Text, "餐") && strings.Contains(out.Text, "面")) {
				t.Fatal("missing meal clarification", out)
			}
			state, err := conversation.ReadMealSearch(t.Context(), db, "a", strings.TrimPrefix(conv, "conversations/"))
			if err != nil || state != nil {
				t.Errorf("old dinner state survived: %+v, %v", state, err)
			}
			if out := send("after", "换一批"); out.Kind != "clarification" || len(out.Cards) != 0 {
				t.Fatal("reused dinner", out)
			}
		})
	}

	t.Run("owner, eligibility changes and transaction rollback", func(t *testing.T) {
		seen = map[string]bool{}
		check(send("again", first), 3)
		id := strings.TrimPrefix(conv, "conversations/")
		if state, err := conversation.ReadMealSearch(t.Context(), db, "b", id); state != nil || err != nil {
			t.Fatal(state, err)
		}
		exec(`UPDATE food SET variants_json=json_set(variants_json,'$[0].price_yuan',13) WHERE id='f03';
 INSERT INTO food_feedback(user_id,food_id,value,updated_at) VALUES('a','f04','disliked','now');
 UPDATE food SET variants_json=json_set(variants_json,'$[0].active',json('false')) WHERE id='f00';
 CREATE TRIGGER reject_search BEFORE UPDATE ON meal_search BEGIN SELECT RAISE(ABORT,'test rollback'); END;`)
		w := request("POST", conv+"/messages", token, `{"client_message_id":"fail","text":"换一批"}`)
		if !strings.Contains(w.Body.String(), "event: error") || !strings.Contains(w.Body.String(), "conversation_unavailable") {
			t.Fatal(w.Body)
		}
		state, err := conversation.ReadMealSearch(t.Context(), db, "a", id)
		if err != nil || state == nil || !reflect.DeepEqual(state.Seen, seen) {
			t.Fatal(state, err)
		}
		var failed conversation.Turn
		w = request("GET", conv+"/requests/fail", token, "")
		if json.Unmarshal(w.Body.Bytes(), &failed) != nil || failed.Status != "failed" || string(failed.Result) != "null" && len(failed.Result) != 0 {
			t.Fatal(w.Body)
		}
		exec(`DROP TRIGGER reject_search`)
		check(send("after-failure", "换一批"), 3)
		if !seen["f05"] || !seen["f06"] || !seen["f11"] {
			t.Fatal(seen)
		}
		add(12, "鱼饭", "9", true)
		exec(`UPDATE user_profile SET restrictions_text='花生过敏' WHERE user_id='a'`)
		out := send("diet", "换一批")
		if out.Kind != "no_results" || !strings.Contains(out.Text, "忌口") || len(out.Cards) != 0 {
			t.Fatal(out)
		}
		exec(`UPDATE user_profile SET restrictions_text='无忌口' WHERE user_id='a'`)
		check(send("diet-cleared", "换一批"), 1)
		exec(`UPDATE meal_search SET state_json=json_set(state_json,'$.at','2020-01-01T18:00:00+08:00') WHERE conversation_id=?`, id)
		if send("next-day", "换一批").Kind != "clarification" {
			t.Fatal("reused expired date")
		}
	})
	t.Run("fresh zero results, compound constraints and 36 item window", func(t *testing.T) {
		seen = map[string]bool{}
		check(send("before-compound", first), 3)
		if send("compound", "换一批，别放花生").Kind != "clarification" {
			t.Fatal("ignored new constraint")
		}
		check(send("zero-budget", "晚饭0元以内吃饭"), 0)
		check(send("still-zero", "换一批"), 0)
		add(13, "免费炒饭", "0", true)
		seen = map[string]bool{}
		check(send("free-only", "换一批"), 1)
		if !seen["f13"] {
			t.Fatal(seen)
		}
		seen = map[string]bool{}
		check(send("unlimited", "晚饭吃饭"), 3)
		check(send("still-unlimited", "换一批"), 3)
		if !seen["f03"] {
			t.Fatal("unbounded budget unexpectedly capped", seen)
		}
		for i := 20; i < 60; i++ {
			add(i, "砂锅饭", "10", true)
		}
		seen = map[string]bool{}
		check(send("many", first), 3)
		for i := 0; i < 12; i++ {
			check(send(fmt.Sprintf("more-%d", i), "换一批"), 3)
		}
		if len(seen) != 39 {
			t.Fatal(seen)
		}
	})
}
