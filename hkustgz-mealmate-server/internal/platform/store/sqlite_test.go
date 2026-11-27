package store_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/platform/store"
)

func TestMissingDatabase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "typo.db")
	for _, input := range []string{"", path} {
		if db, err := store.Open(context.Background(), input); err == nil {
			db.Close()
			t.Fatalf("unexpected success for %q", input)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected missing file, got %v", err)
	}
}

func TestDatabaseWithMigrations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "menu #1.db")
	seed, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer seed.Close()
	ctx := context.Background()
	for _, name := range []string{"001_menu.sql", "002_users.sql", "003_profile_whitespace.sql", "004_conversations.sql", "005_turns_messages.sql", "006_food_feedback.sql", "007_meal_choice.sql", "008_meal_search.sql", "009_pending_meal.sql", "010_turn_card_reference.sql"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "..", "migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		if _, err = seed.Exec(string(data)); err != nil {
			t.Fatal(err)
		}
		missing := map[string]string{"001_menu.sql": "app_user", "006_food_feedback.sql": "meal_choice", "007_meal_choice.sql": "meal_search", "008_meal_search.sql": "pending_meal", "009_pending_meal.sql": "turn_card_reference"}[name]
		if missing != "" {
			if db, err := store.Open(ctx, path); err == nil {
				db.Close()
				t.Fatal("incomplete schema accepted")
			} else if !strings.Contains(err.Error(), missing) {
				t.Fatal(err)
			}
		}
	}
	db, err := store.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Keep both connections checked out to verify per-connection settings.
	for i := 0; i < 2; i++ {
		conn, err := db.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		var fk int
		if err := conn.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&fk); err != nil || fk != 1 {
			t.Fatalf("foreign_keys=%d, err=%v", fk, err)
		}
	}
	_, err = seed.Exec(`INSERT INTO restaurant(id,code,name) VALUES ('r','r','食堂');
        INSERT INTO food(id,code,restaurant_id,name,variants_json,source_csv_row,workbook_sha256,review_hold)
        VALUES ('f','f','r','粥','[{"variant_id":"f:base","price_yuan":3.5,"active":true}]',1,lower(hex(zeroblob(32))),0)`)
	if err != nil {
		t.Fatal(err)
	}
	detail, err := menu.ReadDetail(ctx, db, "f")
	if err != nil || detail.RestaurantName != "食堂" || len(detail.Variants) != 1 || detail.Variants[0].PriceYuan == nil || *detail.Variants[0].PriceYuan != 3.5 {
		t.Fatalf("detail=%+v err=%v", detail, err)
	}
}
