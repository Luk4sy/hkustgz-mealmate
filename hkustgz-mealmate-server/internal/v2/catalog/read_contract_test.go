package catalog_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/finalize"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runs"
	"github.com/mattn/go-sqlite3"
)

// The fixture contains the V2 read columns. The decoy is present only in
// cases that deliberately exercise a conflict between the two sources.
const fixtureSchema = `
CREATE TABLE restaurant (
    id TEXT PRIMARY KEY NOT NULL, name TEXT NOT NULL, active INTEGER NOT NULL,
    location TEXT, sources_json TEXT NOT NULL DEFAULT '[]',
    hours_json TEXT NOT NULL DEFAULT '[]', closed_weekdays_json TEXT NOT NULL DEFAULT '[]'
);
CREATE TABLE food (
    id TEXT PRIMARY KEY NOT NULL, restaurant_id TEXT NOT NULL REFERENCES restaurant(id),
    name TEXT NOT NULL, active INTEGER NOT NULL, review_hold INTEGER NOT NULL,
    category TEXT, image_url TEXT, tags_json TEXT NOT NULL DEFAULT '[]',
    sources_json TEXT NOT NULL DEFAULT '[]', aliases_json TEXT NOT NULL DEFAULT '[]',
    meal_role TEXT, item_type TEXT, serving_scope TEXT NOT NULL DEFAULT 'unknown',
    review_status TEXT NOT NULL DEFAULT 'pending'
);
CREATE TABLE food_variants (
    id TEXT PRIMARY KEY NOT NULL, food_id TEXT NOT NULL REFERENCES food(id),
    name TEXT, position INTEGER NOT NULL, price_fen INTEGER, price_basis TEXT, active INTEGER NOT NULL
);
INSERT INTO restaurant(id,name,active) VALUES ('r1','测试餐厅',1);
INSERT INTO food(id,restaurant_id,name,active,review_hold,meal_role,review_status)
VALUES ('f1','r1','测试餐',1,0,'main_meal','confirmed');
INSERT INTO food_variants VALUES ('f1:base','f1','标准份',0,1500,'listed',1);
`

func openFixture(t *testing.T, legacyJSON string) *sql.DB {
	t.Helper()
	path := filepath.Join(t.TempDir(), "catalog-fixture.sqlite")
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "_foreign_keys=on&_txlock=immediate&_busy_timeout=50"}
	db, err := sql.Open("sqlite3", uri.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(t.Context(), fixtureSchema); err != nil {
		t.Fatalf("create synthetic menu fixture: %v", err)
	}
	if legacyJSON != "" {
		if _, err := db.ExecContext(t.Context(), "ALTER TABLE food ADD COLUMN variants_json TEXT"); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), "UPDATE food SET variants_json=? WHERE id='f1'", legacyJSON); err != nil {
			t.Fatal(err)
		}
	}
	return db
}

type variantFacts struct {
	restaurantID string
	foodID       string
	variantID    string
	priceFen     sql.NullInt64
	active       bool
}

func asVariantFacts(v catalog.Variant) variantFacts {
	return variantFacts{
		restaurantID: v.RestaurantID, foodID: v.FoodID, variantID: v.VariantID,
		priceFen: v.PriceFen, active: v.VariantActive,
	}
}

// Route the original RED probes through the V2 discovery and finalization
// readers. Neither probe implements a variant query.
func catalogFacts(ctx context.Context, db *sql.DB) (variantFacts, error) {
	specs, err := catalog.Search(ctx, db, catalog.Filter{Keyword: "测试餐"})
	if err != nil {
		return variantFacts{}, err
	}
	if len(specs) != 1 {
		return variantFacts{}, fmt.Errorf("expected one visible specification, got %d", len(specs))
	}
	return asVariantFacts(specs[0]), nil
}

func finalizerFacts(ctx context.Context, tx *sql.Tx, foodID, variantID string) (variantFacts, error) {
	facts, err := finalize.ReadFacts(ctx, tx, catalog.Reference{RestaurantID: "r1", FoodID: foodID, VariantID: variantID})
	return asVariantFacts(facts), err
}

func assertFacts(t *testing.T, got variantFacts, err error, fen int64, active bool) {
	t.Helper()
	if err != nil {
		t.Fatalf("read f1:base from food_variants: %v", err)
	}
	want := variantFacts{
		restaurantID: "r1", foodID: "f1", variantID: "f1:base",
		priceFen: sql.NullInt64{Int64: fen, Valid: true}, active: active,
	}
	if got != want {
		t.Fatalf("food_variants identity/price/state mismatch: got %+v, want %+v", got, want)
	}
}

func begin(t *testing.T, db *sql.DB) *sql.Tx {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	return tx
}

func TestCatalogAndFinalizerUseFoodVariants(t *testing.T) {
	for _, fixture := range []struct {
		name       string
		legacyJSON string
	}{
		{name: "normalized_schema_only"},
		{name: "legacy_price_conflicts", legacyJSON: `[{"variant_id":"f1:base","name":"标准份","active":true,"price_yuan":8.00}]`},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			db := openFixture(t, fixture.legacyJSON)
			t.Run("catalog", func(t *testing.T) {
				got, err := catalogFacts(t.Context(), db)
				assertFacts(t, got, err, 1500, true)
			})
			t.Run("finalizer_read", func(t *testing.T) {
				got, err := finalizerFacts(t.Context(), begin(t, db), "f1", "f1:base")
				assertFacts(t, got, err, 1500, true)
			})
		})
	}
}

func TestFinalizerRereadsPriceAndStatusInItsTransaction(t *testing.T) {
	db := openFixture(t, `[{"variant_id":"f1:base","name":"标准份","active":true,"price_yuan":15.00}]`)
	// This before-change read is a control. The old and new storage shapes
	// agree until the authoritative row is updated within the transaction.
	initial, err := catalogFacts(t.Context(), db)
	assertFacts(t, initial, err, 1500, true)

	tx := begin(t, db)
	if _, err := tx.ExecContext(t.Context(), "UPDATE food_variants SET price_fen=1501,active=0 WHERE id='f1:base'"); err != nil {
		t.Fatal(err)
	}
	got, err := finalizerFacts(t.Context(), tx, "f1", "f1:base")
	assertFacts(t, got, err, 1501, false)
}

// P3-AT01: a valid fixed Catalog supports repeated reads and a read transaction.
func TestOpenReadOnlyCatalogReadsFactsAndRejectsWrites(t *testing.T) {
	for _, tc := range []struct{ name, setup string }{
		{"delete_journal", ""},
		{"clean_wal", "PRAGMA journal_mode=WAL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := makeReadOnlyCatalogFixture(t, tc.setup)
			before := catalogFileSHA(t, path)
			ctx := t.Context()
			db, err := catalog.OpenReadOnly(ctx, path, before)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			for _, suffix := range []string{"-wal", "-shm", "-journal"} {
				if _, err := os.Lstat(path + suffix); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("opening the Catalog created or found %s: %v", suffix, err)
				}
			}

			got, err := catalogFacts(ctx, db)
			assertFacts(t, got, err, 1500, true)
			tx := begin(t, db)
			ref := catalog.Reference{RestaurantID: "r1", FoodID: "f1", VariantID: "f1:base"}
			row, err := catalog.ReadVariant(ctx, tx, ref)
			assertFacts(t, asVariantFacts(row), err, 1500, true)
			if row.RestaurantName != "测试餐厅" || row.FoodName != "测试餐" || row.VariantName.String != "标准份" {
				t.Errorf("unexpected Catalog labels: %+v", row)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}

			// The SQLite open mode must protect the file even without query_only.
			execSQL(t, db, "PRAGMA query_only=OFF")
			_, err = db.ExecContext(ctx, "UPDATE food_variants SET price_fen=1501 WHERE id='f1:base'")
			var sqliteErr sqlite3.Error
			if !errors.As(err, &sqliteErr) || sqliteErr.Code != sqlite3.ErrReadonly {
				t.Errorf("UPDATE error = %v, want SQLITE_READONLY", err)
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			if after := catalogFileSHA(t, path); after != before {
				t.Errorf("Catalog SHA-256 changed: %s -> %s", before, after)
			}
		})
	}
}

// P3-AT02: schema faults have their own correct digest so the schema is checked.
func TestOpenReadOnlyCatalogRejectsInvalidSchema(t *testing.T) {
	for _, tc := range []struct{ name, setup, want string }{
		{"wrong_identity", "PRAGMA application_id=42", "not a MealMate V2 catalog"},
		{"wrong_user_version", "PRAGMA user_version=2", "schema version"},
		{"wrong_manifest_version", "UPDATE seed_manifest SET schema_version=2", "schema version"},
		{"missing_manifest", "DROP TABLE seed_manifest", "seed_manifest"},
		{"missing_table", "DROP TABLE food_variants", "food_variants"},
		{"view_instead_of_table", "ALTER TABLE food_variants RENAME TO saved_variants; CREATE VIEW food_variants AS SELECT * FROM saved_variants", "food_variants"},
		{"missing_read_column", "ALTER TABLE restaurant DROP COLUMN location", "location"},
		{"missing_source_column", "ALTER TABLE food_variants DROP COLUMN source_variant_id", "source_variant_id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := makeReadOnlyCatalogFixture(t, tc.setup)
			assertCatalogOpenRejected(t, path, catalogFileSHA(t, path), tc.want)
		})
	}
}

func TestOpenReadOnlyCatalogRejectsInvalidFileOrDigest(t *testing.T) {
	t.Run("wrong_sha", func(t *testing.T) {
		path := makeReadOnlyCatalogFixture(t, "")
		assertCatalogOpenRejected(t, path, strings.Repeat("0", 64), "SHA-256 mismatch")
	})
	t.Run("invalid_sha", func(t *testing.T) {
		path := makeReadOnlyCatalogFixture(t, "")
		assertCatalogOpenRejected(t, path, strings.Repeat("g", 64), "invalid catalog SHA-256")
	})
	t.Run("missing_file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "not-created.sqlite")
		db, err := catalog.OpenReadOnly(t.Context(), path, strings.Repeat("0", 64))
		if db != nil {
			_ = db.Close()
		}
		if db != nil || !errors.Is(err, os.ErrNotExist) {
			t.Errorf("opening a missing file: got db=%v err=%v, want file not found", db, err)
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("startup touched the missing file: %v", err)
		}
	})
	t.Run("runtime_database", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "runtime.sqlite")
		db, err := runs.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		assertCatalogOpenRejected(t, path, catalogFileSHA(t, path), "not a MealMate V2 catalog")
	})
}

func TestOpenReadOnlyCatalogRejectsSidecars(t *testing.T) {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		t.Run(suffix, func(t *testing.T) {
			path := makeReadOnlyCatalogFixture(t, "")
			before := catalogFileSHA(t, path)
			sidecar := path + suffix
			const marker = "startup must leave this side file alone"
			if err := os.WriteFile(sidecar, []byte(marker), 0600); err != nil {
				t.Fatal(err)
			}
			assertCatalogOpenRejected(t, path, before, suffix)
			data, err := os.ReadFile(sidecar)
			if err != nil || string(data) != marker {
				t.Errorf("startup touched %s: bytes=%q err=%v", suffix, data, err)
			}
			if after := catalogFileSHA(t, path); after != before {
				t.Errorf("rejected Catalog SHA-256 changed: %s -> %s", before, after)
			}
		})
	}
}

// P3-AT01/02: an initial connection and a pool reconnect must both
// read the file image whose digest was approved at startup.
func TestOpenReadOnlyCatalogBindsDigestThroughSourceReplacement(t *testing.T) {
	for _, restore := range []bool{false, true} {
		name := "replacement_stays_in_place"
		if restore {
			name = "original_path_restored_after_sqlite_open"
		}
		t.Run(name, func(t *testing.T) {
			path := makeReadOnlyCatalogFixture(t, "")
			wantSHA := catalogFileSHA(t, path)
			replacement := makeReadOnlyCatalogFixture(t, "UPDATE food_variants SET price_fen=2425")
			scratch := t.TempDir()
			t.Setenv("TMPDIR", scratch)
			t.Setenv("TMP", scratch)
			t.Cleanup(func() {
				entries, err := os.ReadDir(scratch)
				if err != nil || len(entries) != 0 {
					t.Errorf("catalog snapshot was not cleaned up: %v, %v", entries, err)
				}
			})
			saved := path + ".original"
			var opens int
			sqliteDriver := &sqlite3.SQLiteDriver{}
			swapOnOpen := catalogOpenFunc(func(dsn string) (driver.Conn, error) {
				opens++
				if opens > 1 {
					return sqliteDriver.Open(dsn)
				}
				if err := os.Rename(path, saved); err != nil {
					return nil, err
				}
				if err := os.Rename(replacement, path); err != nil {
					return nil, err
				}
				conn, err := sqliteDriver.Open(dsn)
				if !restore {
					return conn, err
				}
				if restoreErr := os.Rename(path, replacement); restoreErr != nil {
					if conn != nil {
						_ = conn.Close()
					}
					return nil, errors.Join(err, restoreErr)
				}
				if restoreErr := os.Rename(saved, path); restoreErr != nil {
					if conn != nil {
						_ = conn.Close()
					}
					return nil, errors.Join(err, restoreErr)
				}
				return conn, err
			})
			db, err := catalog.OpenReadOnlyWithDriver(t.Context(), path, wantSHA, swapOnOpen)
			if db != nil {
				t.Cleanup(func() { _ = db.Close() })
			}
			if opens == 0 {
				t.Fatalf("test did not reach the SQLite open boundary: %v", err)
			}
			if !restore {
				if db != nil || err == nil || !strings.Contains(err.Error(), "changed during startup") {
					t.Fatalf("persistent replacement: db=%v err=%v, want startup rejection", db, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := catalogFileSHA(t, path); got != wantSHA {
				t.Fatalf("restored source digest = %s, want %s", got, wantSHA)
			}
			got, err := catalogFacts(t.Context(), db)
			assertFacts(t, got, err, 1500, true)

			// Evict the initial physical connection and leave a different
			// valid database at the configured path.
			db.SetMaxIdleConns(0)
			if err := os.Rename(path, saved); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(replacement, path); err != nil {
				t.Fatal(err)
			}
			tx := begin(t, db)
			got, err = finalizerFacts(t.Context(), tx, "f1", "f1:base")
			assertFacts(t, got, err, 1500, true)
			if opens < 2 {
				t.Fatal("expected the Finalizer to use a new physical connection")
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

type catalogOpenFunc func(string) (driver.Conn, error)

func (open catalogOpenFunc) Open(dsn string) (driver.Conn, error) { return open(dsn) }

func makeReadOnlyCatalogFixture(t *testing.T, setup string) string {
	t.Helper()
	schemaPath := filepath.Join("..", "..", "..", "..", "pipeline", "v2_catalog.sql")
	schema, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "catalog #1.sqlite")
	uri := url.URL{Scheme: "file", Path: path}
	db, err := sql.Open("sqlite3", uri.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	execSQL(t, db, string(schema))
	execSQL(t, db, `
PRAGMA application_id=1296909106;
PRAGMA user_version=1;
INSERT INTO restaurant(id,code,name) VALUES ('r1','r1','测试餐厅');
INSERT INTO food(id,code,restaurant_id,name,review_hold,meal_role,review_status)
VALUES ('f1','f1','r1','测试餐',0,'main_meal','confirmed');
INSERT INTO food_variants(id,food_id,name,position,price_fen,price_basis)
VALUES ('f1:base','f1','标准份',0,1500,'listed');
`)
	const counts = `{"restaurants":1,"foods":1,"variants":1,"review_hold":0}`
	if _, err := db.ExecContext(t.Context(), `
INSERT INTO seed_manifest VALUES (1,1,?1,?1,?1,?1,?1,?2,?2)`, strings.Repeat("0", 64), counts); err != nil {
		t.Fatal(err)
	}
	if setup != "" {
		execSQL(t, db, setup)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func catalogFileSHA(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

func assertCatalogOpenRejected(t *testing.T, path, digest, want string) {
	t.Helper()
	db, err := catalog.OpenReadOnly(t.Context(), path, digest)
	if db != nil {
		_ = db.Close()
	}
	if db != nil || err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("open Catalog: got db=%v err=%v, want rejection containing %q", db, err, want)
	}
}
