package httpserver

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestConversationRoutes(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, name := range []string{"002_users.sql", "004_conversations.sql"} {
		schema, err := os.ReadFile("../../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(string(schema)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = db.Exec("INSERT INTO app_user VALUES('a','a','hash','now'),('b','b','hash','now')"); err != nil {
		t.Fatal(err)
	}
	a := accounts{db: db}
	alice, _ := a.sessions.Issue("a", time.Now())
	bob, _ := a.sessions.Issue("b", time.Now())
	call := func(method, query, body, token string, code int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, "/api/v1/conversations"+query, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		a.conversations(w, r)
		if w.Code != code {
			t.Fatalf("%s %s: %d %s", method, query, w.Code, w.Body)
		}
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	call("POST", "", "", "", 401)
	call("POST", "", `{"user_id":"b"}`, alice, 400)
	first := call("POST", "", "", alice, 201)["conversation_id"].(string)
	second := call("POST", "", "{}", alice, 201)["conversation_id"].(string)
	page := call("GET", "?limit=1", "", alice, 200)
	if len(page["items"].([]any)) != 1 || page["items"].([]any)[0].(map[string]any)["conversation_id"] != second || page["next_cursor"] != second {
		t.Fatal(page)
	}
	page = call("GET", "?limit=1&cursor="+second, "", alice, 200)
	if page["items"].([]any)[0].(map[string]any)["conversation_id"] != first || page["next_cursor"] != nil {
		t.Fatal(page)
	}
	if page = call("GET", "", "", bob, 200); len(page["items"].([]any)) != 0 {
		t.Fatal(page)
	}
	call("GET", "?cursor="+second, "", bob, 400)
	call("GET", "?limit=0", "", alice, 400)
	call("GET", "?user_id=b", "", alice, 400)
}
