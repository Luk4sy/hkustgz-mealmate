package httpserver

import (
	"database/sql"
	"encoding/json"
	_ "github.com/mattn/go-sqlite3"
	"net/http/httptest"
	"os"
	"reflect"
	"testing"
)

func TestFoodDetailRoute(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	migration, err := os.ReadFile("../../../migrations/001_menu.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(string(migration)); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO restaurant(id,code,name) VALUES('r','r','食堂');
 INSERT INTO food(id,code,name,restaurant_id,variants_json,tags_json,sources_json,source_csv_row,workbook_sha256,review_hold)
 VALUES('f','f','粥','r','[{"variant_id":"a","active":true,"price_yuan":3.5},{"variant_id":"b","active":false}]','["早餐"]','[{"source_id":"s","scope":"food"}]',2,lower(hex(zeroblob(32))),0)`)
	if err != nil {
		t.Fatal(err)
	}
	h := NewHandler(db)
	get := func(id string, status int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/foods/"+id, nil))
		if w.Code != status {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	body := get("f", 200)
	variants := body["variants"].([]any)
	if len(variants) != 1 || variants[0].(map[string]any)["price_yuan"] != 3.5 || body["active"] != true || body["restaurant_id"] != "r" || body["tags"].([]any)[0] != "早餐" || len(body["sources"].([]any)) != 1 {
		t.Fatal(body)
	}
	for _, state := range []struct{ active, held bool }{{false, false}, {true, true}} {
		if _, err := db.Exec("UPDATE food SET active=?, review_hold=?", state.active, state.held); err != nil {
			t.Fatal(err)
		}
		b := get("f", 200)
		if b["active"] != state.active || b["review_hold"] != state.held {
			t.Fatal(b)
		}
	}
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`UPDATE restaurant SET sources_json='[{"scope":"restaurant","source_id":"r1"}]';
          UPDATE food SET variants_json='[{"variant_id":"free","price_yuan":0,"active":true,"sources":[{"scope":"variant","source_id":"v1"}]},{"variant_id":"unknown","active":true}]'`)
	body = get("f", 200)
	variants = body["variants"].([]any)
	free, unknown := variants[0].(map[string]any), variants[1].(map[string]any)
	if free["price_yuan"] != float64(0) {
		t.Fatal(free)
	}
	for key, obj := range map[string]map[string]any{"price_yuan": unknown, "name": unknown, "image_url": body} {
		if v, present := obj[key]; !present || v != nil {
			t.Fatalf("expected explicit null for %s: %v", key, obj)
		}
	}
	scopes := map[any]any{}
	for _, raw := range append(body["sources"].([]any), free["sources"].([]any)...) {
		source := raw.(map[string]any)
		scopes[source["source_id"]] = source["scope"]
	}
	if !reflect.DeepEqual(scopes, map[any]any{"s": "food", "r1": "restaurant", "v1": "variant"}) {
		t.Fatal(scopes)
	}
	exec(`UPDATE restaurant SET sources_json='[]'; UPDATE food SET sources_json='[]',tags_json='[]',variants_json='[{"variant_id":"disabled","active":false}]'`)
	body = get("f", 200)
	for _, key := range []string{"sources", "tags", "variants"} {
		if !reflect.DeepEqual(body[key], []any{}) {
			t.Fatalf("%s: %v", key, body[key])
		}
	}
	checkError := func(body map[string]any, code string) {
		t.Helper()
		id, ok := body["request_id"].(string)
		if !ok || id == "" || body["error"].(map[string]any)["code"] != code {
			t.Fatal(body)
		}
	}
	checkError(get("missing", 404), "food_not_found")
	db.Close()
	checkError(get("f", 503), "menu_unavailable")
}
