package menu

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/feedback"
	_ "github.com/mattn/go-sqlite3"
)

func seedOpenMenu(t *testing.T) (*sql.DB, func(string, ...any)) {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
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
	return db, exec
}

func TestOpenMenuSearch(t *testing.T) {
	db, exec := seedOpenMenu(t)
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
	exec(`UPDATE food SET variants_json='[{"variant_id":"unknown","active":true,"price_yuan":null},{"variant_id":"free","active":true,"price_yuan":0},{"variant_id":"paid","active":true,"price_yuan":15},{"variant_id":"off","active":false}]'`)
	withoutLimit, err := SearchOpen(t.Context(), db, "饭", fri, nil)
	if err != nil || len(withoutLimit) != 1 {
		t.Fatalf("no budget: %v %v", withoutLimit, err)
	}
	variants := withoutLimit[0].Variants
	if len(variants) != 3 || variants[0].ID != "unknown" || variants[0].PriceYuan != nil || variants[1].ID != "free" || variants[2].ID != "paid" {
		t.Fatal(variants)
	}
	zero := 0.0
	onlyFree, err := SearchOpen(t.Context(), db, "饭", fri, &zero)
	if err != nil || len(onlyFree) != 1 || len(onlyFree[0].Variants) != 1 || onlyFree[0].Variants[0].ID != "free" {
		t.Fatal(onlyFree, err)
	}
	closed, err := SearchOpen(t.Context(), db, "饭", fri.AddDate(0, 0, 2), nil)
	if err != nil || len(closed) != 0 {
		t.Fatal(closed, err)
	}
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

func TestDislikedCandidatesAreScopedToOwner(t *testing.T) {
	db, exec := seedOpenMenu(t)
	for _, f := range []string{"002_users.sql", "006_food_feedback.sql"} {
		migration, err := os.ReadFile("../../migrations/" + f)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(migration))
	}
	exec("INSERT INTO app_user VALUES('a','alice','test','now'),('b','bob','test','now')")
	fri := time.Date(2026, 11, 20, 4, 0, 0, 0, time.UTC)
	budget := 14.0
	check := func(owner string, limit *float64, wantVariants int) {
		t.Helper()
		selection, err := SearchOpenForUser(t.Context(), db, owner, "饭", fri, limit)
		if err != nil || selection.Status != CandidatesReady {
			t.Fatalf("candidates: %+v %v", selection, err)
		}
		got := selection.Items
		if wantVariants == 0 {
			if len(got) != 0 {
				t.Fatal(got)
			}
			return
		}
		if len(got) != 1 || got[0].ID != "f" || len(got[0].Variants) != wantVariants {
			t.Fatal(got)
		}
	}
	set := func(owner string, v *string) {
		t.Helper()
		if _, err := feedback.Set(t.Context(), db, owner, "f", v); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := SearchOpenForUser(t.Context(), db, "", "饭", fri, nil); err == nil {
		t.Fatal("missing owner accepted")
	}
	checkBlocked := func(want CandidateStatus, raw string) {
		t.Helper()
		got, err := SearchOpenForUser(t.Context(), db, "a", "饭", fri, nil)
		if err != nil || got.Status != want || got.RestrictionsText != raw || got.Items == nil || len(got.Items) != 0 {
			t.Fatalf("blocked: %+v %v", got, err)
		}
	}
	checkBlocked(ProfileRequired, "")
	exec("INSERT INTO user_profile VALUES('a','饭','不吃花生','now'),('b','饭','无忌口','now')")
	checkBlocked(RestrictionCheckRequired, "不吃花生")
	check("b", nil, 2)
	for _, raw := range []string{" 无忌口，但花生过敏 ", "别放那个", "无忌口吗？"} {
		exec("UPDATE user_profile SET restrictions_text=? WHERE user_id='a'", raw)
		checkBlocked(RestrictionCheckRequired, raw)
	}
	exec("UPDATE user_profile SET restrictions_text='　无忌口　' WHERE user_id='a'")
	check("a", nil, 2)
	dislike, like := "disliked", "liked"
	set("a", &dislike)
	set("b", &like)
	check("a", nil, 0)
	check("a", &budget, 0)
	check("b", nil, 2)
	check("b", &budget, 1)
	public, err := SearchOpenWithinBudget(t.Context(), db, "饭", fri, budget)
	if err != nil || len(public) != 1 {
		t.Fatal(public, err)
	}
	set("b", &dislike)
	set("a", nil)
	check("a", nil, 2)
	check("b", nil, 0)
	set("b", &like)
	check("b", &budget, 1)
	exec("DROP TABLE food_feedback")
	if _, err := SearchOpenForUser(t.Context(), db, "a", "饭", fri, nil); err == nil {
		t.Fatal("personalized search ignored unreadable feedback")
	}
}

func TestSingleMealExclusionsLeavePublicMenuAccessible(t *testing.T) {
	db, exec := seedOpenMenu(t)
	for _, file := range []string{"002_users.sql", "006_food_feedback.sql"} {
		migration, err := os.ReadFile("../../migrations/" + file)
		if err != nil {
			t.Fatal(err)
		}
		exec(string(migration))
	}
	exec("INSERT INTO app_user VALUES('a','alice','test','now')")
	exec("INSERT INTO user_profile VALUES('a','面','无忌口','now')")
	exec(`UPDATE food SET variants_json='[{"variant_id":"v","price_yuan":5,"active":true}]'`)
	noon := time.Date(2026, 11, 20, 4, 0, 0, 0, time.UTC)
	budget := 5.0
	for _, tc := range []struct {
		name, keyword string
		category      any
		wantMeals     int
	}{
		{"加拉面", "面", "加面", 0}, {"加料牛肉面", "面", "加料", 0}, {"另加面条", "面", "另加类", 0},
		{"加料牛肉面", "面", "面食", 1}, {"清汤面", "面", nil, 1},
		{"白米饭", "饭", "米饭飘香", 0}, {"原盅蒸饭", "饭", "营养主食", 0},
		{"火山岩石板米饭", "饭", "中华面食", 0}, {"米饭", "饭", nil, 0}, {"白饭", "饭", nil, 0},
		{"扬州炒饭", "饭", "炒粉面饭类", 1}, {"番茄炒蛋盖饭", "饭", "盖浇饭类", 1},
		{"冬菇鸡腿肉饭（单点）", "饭", "原盅蒸饭", 1}, {"白米饭配卤牛肉套餐", "饭", "米饭飘香", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec("UPDATE food SET name=?,category=? WHERE id='f'", tc.name, tc.category)
			public, err := SearchOpenWithinBudget(t.Context(), db, tc.keyword, noon, budget)
			if err != nil || len(public) != 1 || public[0].ID != "f" {
				t.Fatalf("public search: %+v, %v", public, err)
			}
			detail, err := ReadDetail(t.Context(), db, "f")
			if err != nil || detail.ID != "f" || detail.Name != tc.name {
				t.Fatalf("detail: %+v, %v", detail, err)
			}
			got, err := SearchOpenForUser(t.Context(), db, "a", tc.keyword, noon, &budget)
			if err != nil || got.Status != CandidatesReady || len(got.Items) != tc.wantMeals {
				t.Fatalf("single-meal candidates: got %d, want %d, status %s, error %v", len(got.Items), tc.wantMeals, got.Status, err)
			}
		})
	}
}
