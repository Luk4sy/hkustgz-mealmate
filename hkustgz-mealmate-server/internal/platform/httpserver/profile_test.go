package httpserver

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Python hashlib fixture compatible with scripts/init_demo_accounts.py.
const demoTestPasswordHash = "pbkdf2_sha256$600000$000102030405060708090a0b0c0d0e0f$c2d29ad7a55b35de05c478c901b3f3a7dba0b937d2cc297afc3fea949fee9f9c"

func TestAccountProfileLifecycle(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, name := range []string{"002_users.sql", "003_profile_whitespace.sql"} {
		b, err := os.ReadFile("../../../migrations/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(string(b)); err != nil {
			t.Fatal(err)
		}
	}

	for _, name := range []string{"a", "b"} {
		if _, err = db.Exec("INSERT INTO app_user VALUES(?,?,?,'now')", name, name, demoTestPasswordHash); err != nil {
			t.Fatal(err)
		}
	}
	h := NewHandler(db)
	call := func(method, path, body, token string, status int) map[string]any {
		t.Helper()
		r := httptest.NewRequest(method, "/api/v1/"+path, strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s = %d, want %d", method, path, w.Code, status)
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	login := func(name string) string {
		t.Helper()
		out := call(http.MethodPost, "auth/login", `{"username":"`+name+`","password":"demo"}`, "", 200)
		tok, _ := out["access_token"].(string)
		if tok == "" {
			t.Fatal("missing token")
		}
		return tok
	}
	const profile = "me/profile"
	call("GET", profile, "", "", 401)
	call("POST", "auth/login", `{"username":"a","password":"bad"}`, "", 401)
	a, b := login("a"), login("b")
	if call("GET", profile, "", a, 200)["profile_complete"] != false {
		t.Fatal("expected empty profile")
	}
	first := call("PUT", profile, `{"preferences_text":" 面食 ","restrictions_text":"无忌口"}`, a, 200)
	if first["preferences_text"] != " 面食 " || first["profile_complete"] != true {
		t.Fatal(first)
	}
	for _, body := range []string{`{"preferences_text":"　","restrictions_text":"无"}`, `{"preferences_text":"米饭"}`, `{"user_id":"b","preferences_text":"米饭","restrictions_text":"无"}`} {
		call("PUT", profile, body, a, 400)
	}
	call("PUT", profile, `{"preferences_text":"\u0000abc","restrictions_text":"无"}`, a, 400)
	call("PUT", profile, `{"preferences_text":"`+strings.Repeat("饭", 2001)+`","restrictions_text":"无"}`, a, 400)
	saved := call("GET", profile, "", a, 200)
	if saved["updated_at"] != first["updated_at"] || saved["preferences_text"] != " 面食 " {
		t.Fatal(saved)
	}
	call("PUT", profile, `{"preferences_text":"米饭","restrictions_text":"无忌口"}`, a, 200)
	if call("GET", profile, "", b, 200)["updated_at"] != nil {
		t.Fatal("profile leaked")
	}
	h = NewHandler(db)
	call("GET", profile, "", a, 401)
	if call("GET", profile, "", login("a"), 200)["preferences_text"] != "米饭" {
		t.Fatal("lost profile")
	}
}
