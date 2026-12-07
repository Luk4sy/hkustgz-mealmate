package httpserver

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/platform/store"
)

func seedChoiceFoods(t *testing.T, db *sql.DB) {
	t.Helper()
	seedFeedbackFood(t, db)
	_, err := db.Exec(`UPDATE food SET variants_json='[{"variant_id":"f:v","active":false}]' WHERE id='f';
 INSERT INTO food(id,code,restaurant_id,name,variants_json,source_csv_row,workbook_sha256,review_hold)
 VALUES('g','g','r','面','[{"variant_id":"g:v","active":true}]',2,lower(hex(zeroblob(32))),0)`)
	if err != nil {
		t.Fatal(err)
	}
}

func TestMealChoiceRoutes(t *testing.T) {
	db, request, alice, bob := testAccountsAPI(t)
	seedChoiceFoods(t, db)
	const base = "me/meal-choices"
	const body = `{"client_choice_id":"try-1","food_id":"f","variant_id":"f:v"}`
	call := func(method, path, token, body string, status int, code string) map[string]any {
		t.Helper()
		w := request(method, path, token, body)
		if w.Code != status {
			t.Fatalf("%s %s: %d %s, want %d", method, path, w.Code, w.Body, status)
		}
		if status == 204 {
			if w.Body.Len() != 0 {
				t.Fatal("unexpected DELETE body")
			}
			return nil
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if code != "" {
			detail, _ := out["error"].(map[string]any)
			id, _ := out["request_id"].(string)
			msg, _ := detail["message"].(string)
			if detail["code"] != code || id == "" || msg == "" {
				t.Fatal(out)
			}
		}
		return out
	}
	for _, bad := range []string{"{}", `{"client_choice_id":"　","food_id":"f","variant_id":"f:v"}`, `{"client_choice_id":`, strings.Replace(body, "}", `,"user_id":"b"}`, 1)} {
		call("POST", base, alice, bad, 400, "invalid_input")
	}
	call("POST", base, alice, strings.Replace(body, `"f"`, `"unknown"`, 1), 404, "food_not_found")
	call("POST", base, alice, strings.Replace(body, "f:v", "missing", 1), 404, "variant_not_found")
	call("POST", base, alice, strings.Replace(body, "f:v", "g:v", 1), 400, "invalid_variant")
	call("POST", base, "", body, 401, "unauthorized")
	call("PUT", "me/food-feedback/f", alice, `{"value":"disliked"}`, 200, "")
	const n = 8
	var results [n]*httptest.ResponseRecorder
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() { <-start; results[i] = request("POST", base, alice, body) })
	}
	close(start)
	wg.Wait()
	created := 0
	var first map[string]any
	for _, w := range results {
		if w.Code == 201 {
			created++
		} else if w.Code != 200 {
			t.Fatalf("concurrent POST: %d %s", w.Code, w.Body)
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = out
		} else if !reflect.DeepEqual(first, out) {
			t.Fatal(first, out)
		}
	}
	id, _ := first["choice_id"].(string)
	stamp, _ := first["created_at"].(string)
	if _, err := time.Parse(time.RFC3339Nano, stamp); err != nil || created != 1 || id == "" || first["food_id"] != "f" || first["variant_id"] != "f:v" || first["client_choice_id"] != "try-1" {
		t.Fatal(created, first)
	}
	path := base + "/" + id
	other := call("POST", base, bob, body, 201, "")
	if other["choice_id"] == id {
		t.Fatal("shared choice ID")
	}
	for _, method := range []string{"GET", "DELETE"} {
		call(method, path, "", "", 401, "unauthorized")
		call(method, path, bob, "", 404, "choice_not_found")
		call(method, base+"/missing", alice, "", 404, "choice_not_found")
	}
	// Previously accepted requests must still replay after a menu refresh.
	if _, err := db.Exec("UPDATE food SET variants_json='[]' WHERE id='f'"); err != nil {
		t.Fatal(err)
	}
	for _, out := range []map[string]any{call("POST", base, alice, body, 200, ""), call("GET", path, alice, "", 200, "")} {
		if !reflect.DeepEqual(out, first) {
			t.Fatal(out, first)
		}
	}
	conflict := strings.Replace(body, "f:v", "absent", 1)
	call("POST", base, alice, conflict, 409, "idempotency_conflict")
	call("DELETE", path, alice, "", 204, "")
	call("DELETE", path, alice, "", 204, "")
	call("GET", path, alice, "", 404, "choice_not_found")
	call("POST", base, alice, body, 409, "choice_deleted")
	call("POST", base, alice, conflict, 409, "choice_deleted")
	if out := call("GET", base+"/"+other["choice_id"].(string), bob, "", 200, ""); !reflect.DeepEqual(out, other) {
		t.Fatal(out)
	}
	if out := call("GET", "me/food-feedback?food_id=f", alice, "", 200, ""); out["value"] != "disliked" {
		t.Fatal(out)
	}
	fresh := `{"client_choice_id":"try-2","food_id":"g","variant_id":"g:v"}`
	call("POST", base, alice, fresh, 201, "")
	db.Close()
	call("POST", base, alice, fresh, 503, "choice_unavailable")
	call("GET", path, alice, "", 503, "choice_unavailable")
	call("DELETE", path, alice, "", 503, "choice_unavailable")
}

func TestMealChoiceConflictingConcurrentRequests(t *testing.T) {
	db, request, token, _ := testAccountsAPI(t)
	seedChoiceFoods(t, db)
	foods := []string{"f", "g"}
	const writers = 8
	var results [writers]*httptest.ResponseRecorder
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range writers {
		wg.Go(func() {
			food := foods[i%len(foods)]
			body := `{"client_choice_id":"shared","food_id":"` + food + `","variant_id":"` + food + `:v"}`
			<-start
			results[i] = request("POST", "me/meal-choices", token, body)
		})
	}
	close(start)
	wg.Wait()

	var rows int
	var id, food, variant, stamp string
	err := db.QueryRow(`SELECT count(*) OVER(), id,food_id,variant_id,created_at
 FROM meal_choice WHERE user_id='a' AND client_choice_id='shared'`).Scan(&rows, &id, &food, &variant, &stamp)
	if err != nil || rows != 1 || id == "" || stamp == "" || (food != "f" && food != "g") || variant != food+":v" {
		t.Fatalf("stored choice: %d %s %s %s %s, err=%v", rows, id, food, variant, stamp, err)
	}
	want := map[string]string{"client_choice_id": "shared", "choice_id": id, "food_id": food, "variant_id": variant, "created_at": stamp}
	created := 0
	for i, w := range results {
		if foods[i%len(foods)] == food {
			if w.Code == 201 {
				created++
			} else if w.Code != 200 {
				t.Fatalf("winner got %d %s", w.Code, w.Body)
			}
			var got map[string]string
			if json.Unmarshal(w.Body.Bytes(), &got) != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("winning response %s, want %v", w.Body, want)
			}
			continue
		}
		var out struct{ Error struct{ Code string } }
		if w.Code != 409 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Error.Code != "idempotency_conflict" {
			t.Fatalf("loser got %d %s", w.Code, w.Body)
		}
	}
	if created != 1 {
		t.Fatalf("got %d created responses, want one", created)
	}
}

func TestMealChoiceReplayAfterReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recovery.db")
	db := seedAccountsDB(t, path)
	seedChoiceFoods(t, db)
	request, login := newTestAPI(t, db)
	const route = "me/meal-choices"
	const body = `{"client_choice_id":"recover","food_id":"f","variant_id":"f:v"}`
	if w := request("POST", route, login("a"), body); w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	// Ignore the first response body; only the original client request survives.
	var id, stamp string
	if err := db.QueryRow("SELECT id,created_at FROM meal_choice WHERE user_id='a' AND client_choice_id='recover'").Scan(&id, &stamp); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	request, login = newTestAPI(t, reopened)
	w := request("POST", route, login("a"), body)
	var got map[string]string
	want := map[string]string{"client_choice_id": "recover", "choice_id": id, "food_id": "f", "variant_id": "f:v", "created_at": stamp}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || !reflect.DeepEqual(want, got) {
		t.Fatalf("replay: %d %s, want %v", w.Code, w.Body, want)
	}
	var rows int
	if err := reopened.QueryRow("SELECT count(*) FROM meal_choice").Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("rows after replay: %d, err=%v", rows, err)
	}
}

func TestChoiceListAcrossDevices(t *testing.T) {
	db, request, alice, bob := testAccountsAPI(t)
	seedChoiceFoods(t, db)
	const path = "me/meal-choices"
	_, err := db.Exec(`INSERT INTO meal_choice VALUES
 ('a1','a','one','f','f:v','2026-11-23T12:00:00Z',NULL),
 ('a2','a','two','g','g:v','2026-11-23T12:00:00.1Z',NULL),
 ('a3','a','three','g','g:v','2026-11-23T12:00:00.1Z',NULL),
 ('b1','b','one','f','f:v','2026-11-23T12:00:00Z',NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	list := func(token, suffix string) ([]map[string]any, *string) {
		t.Helper()
		w := request("GET", path+suffix, token, "")
		var page struct {
			Items []map[string]any
			Next  *string `json:"next_cursor"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || page.Items == nil {
			t.Fatal(w.Code, w.Body)
		}
		return page.Items, page.Next
	}
	rows, next := list(alice, "?limit=1")
	if len(rows) != 1 || rows[0]["choice_id"] != "a3" || rows[0]["food_name"] != "面" || next == nil || *next != "a3" {
		t.Fatal(rows, next)
	}
	if w := request("DELETE", path+"/a3", alice, ""); w.Code != 204 {
		t.Fatal(w.Code)
	}
	rows, next = list(alice, "?cursor=a3")
	if len(rows) != 2 || rows[0]["choice_id"] != "a2" || rows[1]["choice_id"] != "a1" || next != nil {
		t.Fatal(rows, next)
	}
	rows, _ = list(bob, "")
	if len(rows) != 1 || rows[0]["choice_id"] != "b1" {
		t.Fatal(rows)
	}
	for _, suffix := range []string{"?cursor=a3", "?limit=0", "?user_id=a", "?limit=1&limit=2"} {
		if w := request("GET", path+suffix, bob, ""); w.Code != 400 {
			t.Fatal(suffix, w.Code)
		}
	}
	if w := request("GET", path, "", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
}
