package httpserver

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

type apiRequest func(method, path, token, body string) *httptest.ResponseRecorder

func testAccountsAPI(t *testing.T) (*sql.DB, apiRequest, string, string) {
	t.Helper()
	db := seedAccountsDB(t, filepath.Join(t.TempDir(), "test.db"))
	request, login := newTestAPI(t, db)
	return db, request, login("a"), login("b")
}

func seedAccountsDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", path+"?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	files, _ := filepath.Glob("../../../migrations/*.sql")
	for _, f := range files {
		b, e := os.ReadFile(f)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(string(b)); e != nil {
			t.Fatal(e)
		}
	}
	for _, name := range []string{"a", "b"} {
		if _, err := db.Exec("INSERT INTO app_user VALUES(?,?,?,'now')", name, name, demoTestPasswordHash); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func newTestAPI(t *testing.T, db *sql.DB) (apiRequest, func(string) string) {
	t.Helper()
	return testClient(t, NewHandler(db))
}

func testClient(t *testing.T, mux http.Handler) (apiRequest, func(string) string) {
	t.Helper()
	request := func(method, path, token, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	login := func(name string) string {
		t.Helper()
		w := request("POST", "auth/login", "", `{"username":"`+name+`","password":"demo"}`)
		var out struct {
			Token string `json:"access_token"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Token == "" {
			t.Fatalf("login %s: HTTP %d", name, w.Code)
		}
		return out.Token
	}
	return request, login
}

func TestFixedReplyRoundTrip(t *testing.T) {
	db, request, alice, bob := testAccountsAPI(t)
	created := request("POST", "conversations", alice, "")
	var conv struct {
		ID string `json:"conversation_id"`
	}
	if created.Code != 201 || json.Unmarshal(created.Body.Bytes(), &conv) != nil || conv.ID == "" {
		t.Fatal("create conversation", created.Code)
	}
	call := func(method, path, token, body string) *httptest.ResponseRecorder {
		return request(method, "conversations/"+conv.ID+"/"+path, token, body)
	}
	for _, id := range []string{".", ".."} {
		t.Run("invalid dot segment "+id, func(t *testing.T) {
			w := call("POST", "messages", alice, `{"client_message_id":"`+id+`","text":"米饭"}`)
			var response struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if w.Code != 400 || json.Unmarshal(w.Body.Bytes(), &response) != nil || response.Error.Code != "invalid_input" {
				t.Fatalf("id=%q: HTTP %d, want 400 invalid_input", id, w.Code)
			}
			for _, table := range []string{"conversation_turn", "message"} {
				var count int
				if err := db.QueryRow("SELECT count(*) FROM " + table).Scan(&count); err != nil || count != 0 {
					t.Fatalf("%s: count=%d, err=%v", table, count, err)
				}
			}
		})
	}
	const body = `{"client_message_id":"client.1","text":"15 元以内吃什么？"}`
	for _, tc := range []struct {
		token string
		code  int
	}{{"", 401}, {bob, 404}} {
		if w := call("POST", "messages", tc.token, body); w.Code != tc.code {
			t.Fatal(w.Code)
		}
	}
	var wg sync.WaitGroup
	results := make(chan *httptest.ResponseRecorder, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); results <- call("POST", "messages", alice, body) }()
	}
	wg.Wait()
	close(results)
	streams := 0
	var payloads []map[string]any
	for w := range results {
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
		if strings.HasPrefix(w.Header().Get("Content-Type"), "text/event-stream") {
			streams++
			frames := strings.Split(strings.TrimSuffix(w.Body.String(), "\n\n"), "\n\n")
			events := []string{"accepted", "progress", "text_delta", "text_delta", "result", "done"}
			if len(frames) != len(events) {
				t.Fatalf("SSE frames: %q", frames)
			}
			for i, frame := range frames {
				header, data, ok := strings.Cut(frame, "\ndata: ")
				var payload map[string]any
				if !ok || header != "event: "+events[i] || json.Unmarshal([]byte(data), &payload) != nil {
					t.Fatalf("unexpected SSE frame %d: %q", i, frame)
				}
				payloads = append(payloads, payload)
			}
		}
	}
	if streams != 1 {
		t.Fatalf("streams=%d", streams)
	}
	get := func(path string) map[string]any {
		t.Helper()
		w := call("GET", path, alice, "")
		var v map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatal(w.Code, w.Body)
		}
		return v
	}
	turn := get("requests/client.1")
	if turn["status"] != "completed" || turn["error"] != nil {
		t.Fatal(turn)
	}
	for _, key := range []string{"request_id", "user_message_id", "assistant_message_id"} {
		id, ok := payloads[0][key].(string)
		if !ok || id == "" || id != turn[key] {
			t.Fatalf("accepted %s differs from lookup", key)
		}
	}
	draft := ""
	for _, delta := range payloads[2:4] {
		fragment, ok := delta["text"].(string)
		if !ok || fragment == "" {
			t.Fatal(delta)
		}
		draft += fragment
	}
	if payloads[1]["text"] != "已记录这条消息，正在生成测试回复。" || draft != payloads[4]["text"] || !reflect.DeepEqual(payloads[4], turn["result"]) || payloads[5]["status"] != "completed" {
		t.Fatal("SSE result or terminal status differs from lookup")
	}
	retry := call("POST", "messages", alice, body)
	var replay map[string]any
	if err := json.Unmarshal(retry.Body.Bytes(), &replay); err != nil || replay["request_id"] != turn["request_id"] {
		t.Fatal(retry.Body)
	}
	if w := call("POST", "messages", alice, strings.Replace(body, "15", "20", 1)); w.Code != 409 {
		t.Fatal(w.Code)
	}
	page := get("messages?limit=1")
	userMsg := page["items"].([]any)[0].(map[string]any)
	if userMsg["role"] != "user" || userMsg["message_id"] != turn["user_message_id"] {
		t.Fatal(page)
	}
	page = get("messages?limit=1&cursor=" + page["next_cursor"].(string))
	msg := page["items"].([]any)[0].(map[string]any)
	if msg["message_id"] != turn["assistant_message_id"] || msg["result"].(map[string]any)["kind"] != "answer" || page["next_cursor"] != nil {
		t.Fatal(page)
	}
	// A failed second insert must roll back the request and user message as well.
	if _, err := db.Exec(`CREATE TRIGGER reject_reply BEFORE INSERT ON message WHEN NEW.role='assistant'
      BEGIN SELECT RAISE(ABORT,'test failure'); END`); err != nil {
		t.Fatal(err)
	}
	if w := call("POST", "messages", alice, strings.Replace(body, "client.1", "client-2", 1)); w.Code != 503 {
		t.Fatal(w.Code)
	}
	if w := call("GET", "requests/client-2", alice, ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
	if n := len(get("messages")["items"].([]any)); n != 2 {
		t.Fatalf("partial history: %d", n)
	}
	for _, path := range []string{"messages", "requests/client.1"} {
		if w := call("GET", path, bob, ""); w.Code != 404 {
			t.Fatal(w.Code)
		}
	}
}
