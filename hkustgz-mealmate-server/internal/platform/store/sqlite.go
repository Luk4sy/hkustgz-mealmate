// Package store opens the migrated MealMate SQLite database.
package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	_ "github.com/mattn/go-sqlite3"
)

// Open returns a shared pool owned by the caller. The database must already exist.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("MEALMATE_DB_PATH is required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	location := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=rw&_foreign_keys=on"}
	db, err := sql.Open("sqlite3", location.String())
	if err != nil {
		return nil, fmt.Errorf("open SQLite %q: %w", path, err)
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("open SQLite %q: %w", path, err)
	}
	for _, name := range []string{"restaurant", "food", "app_user", "user_profile", "conversation", "conversation_turn", "message", "food_feedback", "meal_choice", "meal_search", "pending_meal", "turn_card_reference"} {
		var exists bool
		err := db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name=?)`, name).Scan(&exists)
		if err != nil {
			db.Close()
			return nil, fmt.Errorf("inspect SQLite %q: %w", path, err)
		}
		if !exists {
			db.Close()
			return nil, fmt.Errorf("SQLite %q is missing table %s; apply the migrations first", path, name)
		}
	}
	return db, nil
}
