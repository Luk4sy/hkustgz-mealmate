package httpserver

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"
)

func seedFeedbackFood(t *testing.T, db *sql.DB) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO restaurant(id,code,name) VALUES ('r','r','食堂');
 INSERT INTO food(id,code,restaurant_id,name,variants_json,source_csv_row,workbook_sha256,active,review_hold)
 VALUES ('f','f','r','粥','[]',1,lower(hex(zeroblob(32))),0,0)`)
	if err != nil {
		t.Fatal(err)
	}
}

func TestFoodFeedbackRoutes(t *testing.T) {
	db, request, alice, bob := testAccountsAPI(t)
	seedFeedbackFood(t, db)
	const base = "me/food-feedback"
	const get = base + "?food_id=f"
	const put = base + "/f"
	call := func(method, path, token, body string, status int) map[string]any {
		t.Helper()
		w := request(method, path, token, body)
		if w.Code != status {
			t.Fatalf("%s %s: HTTP %d, want %d: %s", method, path, w.Code, status, w.Body)
		}
		var out map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	check := func(got, want map[string]any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	checkError := func(method, path, token, body string, status int, code string) {
		t.Helper()
		out := call(method, path, token, body, status)
		id, _ := out["request_id"].(string)
		e, _ := out["error"].(map[string]any)
		msg, _ := e["message"].(string)
		if id == "" || msg == "" || e["code"] != code {
			t.Fatal(out)
		}
	}
	empty := map[string]any{"food_id": "f", "value": nil, "updated_at": nil}
	const like = `{"value":"liked"}`
	const dislike = `{"value":"disliked"}`
	const clear = `{"value":null}`
	check(call("GET", get, alice, "", 200), empty)
	saved := call("PUT", put, alice, like, 200)
	stamp, _ := saved["updated_at"].(string)
	if _, err := time.Parse(time.RFC3339Nano, stamp); err != nil || saved["value"] != "liked" || saved["food_id"] != "f" {
		t.Fatal(saved)
	}
	if head := request("HEAD", get, alice, ""); head.Code != 200 {
		t.Fatalf("HEAD feedback returned %d, want 200", head.Code)
	}
	check(call("GET", get, alice, "", 200), saved)
	check(call("PUT", put, alice, like, 200), saved)
	check(call("GET", get, bob, "", 200), empty)
	other := call("PUT", put, bob, like, 200)
	changed := call("PUT", put, alice, dislike, 200)
	if changed["value"] != "disliked" || changed["updated_at"] == stamp {
		t.Fatal(changed)
	}
	for _, body := range []string{`{}`, `null`, `{"value":true}`, `{"value":"like"}`, `{"value":null,"user_id":"b"}`} {
		checkError("PUT", put, alice, body, 400, "invalid_input")
	}
	for _, q := range []string{"", "?food_id=", "?food_id=f&food_id=g", "?food_id=f&user_id=b"} {
		checkError("GET", base+q, alice, "", 400, "invalid_input")
	}
	checkError("GET", get, "", "", 401, "unauthorized")
	checkError("PUT", put, "", clear, 401, "unauthorized")
	checkError("GET", base+"?food_id=missing", alice, "", 404, "food_not_found")
	for _, body := range []string{like, clear} {
		checkError("PUT", base+"/missing", alice, body, 404, "food_not_found")
	}
	check(call("GET", get, alice, "", 200), changed)
	for i := 0; i < 2; i++ {
		check(call("PUT", put, alice, clear, 200), empty)
	}
	check(call("GET", get, alice, "", 200), empty)
	check(call("GET", get, bob, "", 200), other)
	db.Close()
	checkError("GET", get, alice, "", 503, "feedback_unavailable")
	checkError("PUT", put, alice, like, 503, "feedback_unavailable")
}

func TestConcurrentFoodFeedback(t *testing.T) {
	db, request, alice, _ := testAccountsAPI(t)
	seedFeedbackFood(t, db)
	type state struct {
		FoodID    string `json:"food_id"`
		Value     string `json:"value"`
		UpdatedAt string `json:"updated_at"`
	}
	decode := func(w *httptest.ResponseRecorder) state {
		t.Helper()
		var s state
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &s) != nil || s.FoodID != "f" || s.UpdatedAt == "" {
			t.Fatalf("invalid feedback response: %d %s", w.Code, w.Body)
		}
		return s
	}
	for _, mixed := range []bool{false, true} {
		const writers = 16
		var values [writers]string
		var responses [writers]*httptest.ResponseRecorder
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range writers {
			values[i] = "liked"
			if mixed && i%2 == 1 {
				values[i] = "disliked"
			}
			wg.Go(func() {
				<-start
				responses[i] = request("PUT", "me/food-feedback/f", alice, `{"value":"`+values[i]+`"}`)
			})
		}
		close(start)
		wg.Wait()
		seen := make(map[state]bool)
		for i, w := range responses {
			s := decode(w)
			if s.Value != values[i] {
				t.Fatalf("writer %d sent %s, got %+v", i, values[i], s)
			}
			seen[s] = true
		}
		if !mixed && len(seen) != 1 {
			t.Fatalf("identical concurrent PUTs returned different states: %v", seen)
		}
		final := decode(request("GET", "me/food-feedback?food_id=f", alice, ""))
		var saved state
		var count int
		err := db.QueryRow(`SELECT food_id, value, updated_at, count(*) OVER ()
            FROM food_feedback WHERE user_id='a' AND food_id='f'`).Scan(&saved.FoodID, &saved.Value, &saved.UpdatedAt, &count)
		if err != nil || count != 1 || final != saved || !seen[final] {
			t.Fatalf("GET=%+v, saved=%+v, rows=%d, err=%v", final, saved, count, err)
		}
	}
}
