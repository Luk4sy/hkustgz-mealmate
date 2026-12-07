package httpserver

import (
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"testing"
)

func TestFoodSearchRoute(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	schema, err := os.ReadFile("../../../migrations/001_menu.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`insert into restaurant(id,code,name,hours_json,closed_weekdays_json) values('r','r','食堂','[{"weekdays":[1,2,3,4,5],"start_minute":660,"end_minute":840,"parse_status":"parsed"}]','[6,7]');
 insert into food(id,code,name,restaurant_id,variants_json,review_hold,source_csv_row,workbook_sha256)
 values('f','f','饭','r','[{"variant_id":"small","price_yuan":15,"active":true},{"variant_id":"large","price_yuan":16,"active":true}]',0,2,lower(hex(zeroblob(32))))`)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(db)
	query := func(params string, status int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/foods?"+params, nil))
		if w.Code != status {
			t.Fatalf("%s returned %d: %s", params, w.Code, w.Body)
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	args := url.Values{"q": {"饭"}, "budget_yuan": {"15.00"}, "at": {"2026-11-20T12:00:00+08:00"}}
	items := query(args.Encode(), 200)["items"].([]any)
	if len(items) != 1 {
		t.Fatal(items)
	}
	item := items[0].(map[string]any)
	variants := item["variants"].([]any)
	if item["food_id"] != "f" || len(variants) != 1 || variants[0].(map[string]any)["variant_id"] != "small" {
		t.Fatal(item)
	}
	// Only the empty keyword is a wildcard. Surrounding spaces are literal.
	for _, tc := range []struct {
		keyword string
		want    int
	}{{"", 1}, {" ", 0}, {" 饭", 0}, {"饭 ", 0}} {
		args.Set("q", tc.keyword)
		items := query(args.Encode(), 200)["items"].([]any)
		if len(items) != tc.want {
			t.Errorf("q=%q: got %d items, want %d", tc.keyword, len(items), tc.want)
		}
	}
	args.Set("q", "饭")
	for _, at := range []string{"2026-11-20T12:00:00.001+08:00", "2026-11-20T04:00:00.001Z"} {
		args.Set("at", at)
		if items := query(args.Encode(), 200)["items"].([]any); len(items) != 1 {
			t.Fatal(at, items)
		}
	}
	args.Set("at", "2026-11-22T04:00:00Z")
	if items := query(args.Encode(), 200)["items"].([]any); len(items) != 0 {
		t.Fatal(items)
	}
	checkError := func(body map[string]any, code string) {
		t.Helper()
		id, _ := body["request_id"].(string)
		details, _ := body["error"].(map[string]any)
		message, _ := details["message"].(string)
		if id == "" || message == "" || details["code"] != code {
			t.Fatalf("expected %s with request_id and message, got %v", code, body)
		}
	}
	db.Close() // Invalid inputs must still return 400 before any database read.
	for _, at := range []string{"2026-11-20T12:00:00+08:60", "2026-11-20T4:00:00Z", "2026-11-20T12:00:00-24:00", "2026-11-20T12:00:00,1Z"} {
		checkError(query("budget_yuan=15&at="+url.QueryEscape(at), 400), "invalid_query")
	}
	for _, args := range []string{"", "budget_yuan=-1", "budget_yuan=NaN", "budget_yuan=3.001", "budget_yuan=100000000000000000000", "budget_yuan=15&at=yesterday", "budget_yuan=15&at=", "budget_yuan=15&budget_yuan=20"} {
		checkError(query(args, 400), "invalid_query")
	}
	checkError(query("budget_yuan=15", 503), "menu_unavailable")
}
