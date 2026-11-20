package menu

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

func TestOpenMenuSearch(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	schema, err := os.ReadFile("../../migrations/001_menu.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(schema))
	exec(`INSERT INTO restaurant(id,code,name,hours_json,closed_weekdays_json) VALUES('r','r','食堂','[{"weekdays":[1,2,3,4,5,6,7],"start_minute":660,"end_minute":840,"parse_status":"parsed"}]','[6,7]');
 INSERT INTO food(id,code,name,restaurant_id,aliases_json,tags_json,variants_json,source_csv_row,workbook_sha256,review_hold)
 VALUES('f','f','手撕鸡饭','r','["鸡肉饭"]','[{"tag":"午餐"},"清淡"]','[{"variant_id":"s","price_yuan":14.0,"active":true},{"variant_id":"l","price_yuan":16,"active":true}]',2,lower(hex(zeroblob(32))),0)`)
	fri := time.Date(2026, 11, 20, 4, 0, 0, 0, time.UTC) // Shanghai noon
	check := func(word string, when time.Time, budget float64, want int) {
		t.Helper()
		got, err := SearchOpenWithinBudget(context.Background(), db, word, when, budget)
		if err != nil || len(got) != want {
			t.Fatalf("%q %v: count %d, err %v", word, when, len(got), err)
		}
		if want == 1 && (got[0].ID != "f" || len(got[0].Variants) != 1 || got[0].Variants[0].ID != "s") {
			t.Fatal(got)
		}
	}
	for _, word := range []string{"饭", "鸡肉", "午餐", "清淡", ""} {
		check(word, fri, 14, 1)
	}
	check("%", fri, 15, 0)
	check("饭", fri, 13.99, 0)
	check("饭", fri.Add(2*time.Hour), 15, 0)
	check("饭", fri.AddDate(0, 0, 2), 15, 0)
	exec("UPDATE food SET review_hold=1")
	check("", fri, 15, 0)
	exec("UPDATE food SET review_hold=0")
	exec("UPDATE restaurant SET hours_json='[]'")
	check("", fri, 15, 0)
	db.Close()
	if _, err := SearchOpenWithinBudget(context.Background(), db, "", fri, 15); err == nil {
		t.Fatal("expected database error")
	}
}
