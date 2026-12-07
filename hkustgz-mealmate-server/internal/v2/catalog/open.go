package catalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"

	"github.com/mattn/go-sqlite3"
)

// Keep these identifiers in sync with pipeline/init_v2.py.
const (
	applicationID = 0x4D4D4332
	schemaVersion = 1
)

// Open requires a published V2 seed. A Finalizer transaction reserves the
// SQLite writer before reading so the snapshot stays valid through commit.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	uri := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro"}
	check, err := sql.Open("sqlite3", uri.String())
	if err != nil {
		return nil, err
	}
	err = validateSeed(ctx, check)
	check.Close()
	if err != nil {
		return nil, err
	}

	uri.RawQuery = "mode=rw&_foreign_keys=on&_txlock=immediate&_busy_timeout=50"
	db, err := sql.Open("sqlite3", uri.String())
	if err != nil {
		return nil, err
	}
	if err := validateSeed(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// OpenReadOnly verifies the published file SHA-256 and opens a private snapshot.
// The caller owns the pool and removes the snapshot by closing it.
func OpenReadOnly(ctx context.Context, path, expectedSHA256 string) (*sql.DB, error) {
	return openReadOnly(ctx, path, expectedSHA256, &sqlite3.SQLiteDriver{})
}

func openReadOnly(ctx context.Context, path, expectedSHA256 string, sqliteDriver driver.Driver) (*sql.DB, error) {
	expected, err := hex.DecodeString(expectedSHA256)
	if err != nil || len(expected) != sha256.Size {
		return nil, errors.New("invalid catalog SHA-256: expected 64 hexadecimal digits")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	path, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("resolve catalog file: %w", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("stat catalog file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("catalog path is not a regular file: %s", path)
	}
	if err := rejectCatalogSidecars(path); err != nil {
		return nil, err
	}

	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open catalog file for hashing: %w", err)
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return nil, fmt.Errorf("stat opened catalog file: %w", err)
	}
	if !os.SameFile(info, opened) {
		return nil, fmt.Errorf("catalog file identity changed before hashing: %s", path)
	}
	dir, err := os.MkdirTemp("", "mealmate-catalog-")
	if err != nil {
		return nil, fmt.Errorf("create private catalog directory: %w", err)
	}
	ownedByPool := false
	defer func() {
		if !ownedByPool {
			_ = os.RemoveAll(dir)
		}
	}()
	snapshot := filepath.Join(dir, "catalog.sqlite")
	if err := copyVerifiedCatalog(file, snapshot, expected); err != nil {
		return nil, err
	}

	// SQLite opens the verified snapshot even after the pool replaces a
	// physical connection. A clean WAL-mode seed needs no live side files.
	uri := url.URL{Scheme: "file", Path: snapshot, RawQuery: "mode=ro&immutable=1&_foreign_keys=on"}
	db := sql.OpenDB(&catalogConnector{driver: sqliteDriver, dsn: uri.String(), snapshotDir: dir})
	ownedByPool = true
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := validateReadOnlyCatalog(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	if err := verifyFixedCatalogFile(path, opened); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func copyVerifiedCatalog(source *os.File, path string, expected []byte) error {
	snapshot, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("create catalog snapshot: %w", err)
	}
	hash := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(snapshot, hash), source)
	if err := errors.Join(copyErr, snapshot.Close()); err != nil {
		return fmt.Errorf("copy catalog snapshot: %w", err)
	}
	if actual := hash.Sum(nil); !bytes.Equal(actual, expected) {
		return fmt.Errorf("catalog file SHA-256 mismatch: got %x, want %x", actual, expected)
	}
	return nil
}

type catalogConnector struct {
	driver      driver.Driver
	dsn         string
	snapshotDir string
}

func (c *catalogConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.driver.Open(c.dsn)
}

func (c *catalogConnector) Driver() driver.Driver { return c.driver }

func (c *catalogConnector) Close() error { return os.RemoveAll(c.snapshotDir) }

func rejectCatalogSidecars(path string) error {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		_, err := os.Lstat(path + suffix)
		if err == nil {
			return fmt.Errorf("catalog has an SQLite side file: %s", path+suffix)
		}
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("check catalog side file: %w", err)
		}
	}
	return nil
}

func verifyFixedCatalogFile(path string, opened os.FileInfo) error {
	current, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("recheck catalog file: %w", err)
	}
	if !os.SameFile(opened, current) || opened.Size() != current.Size() || !opened.ModTime().Equal(current.ModTime()) {
		return fmt.Errorf("catalog file changed during startup: %s", path)
	}
	return rejectCatalogSidecars(path)
}

func validateReadOnlyCatalog(ctx context.Context, db *sql.DB) error {
	if err := validateSeed(ctx, db); err != nil {
		return err
	}
	// Required columns of the version 1 Catalog in pipeline/v2_catalog.sql.
	for _, table := range []struct{ name, columns string }{
		{"restaurant", "id, code, name, location, hours_raw, dayparts_raw, notes, collected_on, verified_on, hours_json, closed_weekdays_json, sources_json, active"},
		{"food", "id, code, restaurant_id, name, category, image_url, collector_notes, source_raw, aliases_json, sources_json, source_food_id, source_csv_row, workbook_sha256, meal_role, item_type, serving_scope, review_status, review_note, review_hold, active"},
		{"food_variants", "id, food_id, name, position, price_fen, price_basis, active, source_variant_id"},
		{"seed_manifest", "id, schema_version, source_db_sha256, source_inventory_sha256, inventory_sha256, approved_overlay_sha256, catalog_sha256, source_counts_json, target_counts_json"},
	} {
		var exists bool
		err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM sqlite_schema WHERE type='table' AND name=?)", table.name).Scan(&exists)
		if err != nil {
			return fmt.Errorf("inspect catalog table %s: %w", table.name, err)
		}
		if !exists {
			return fmt.Errorf("catalog schema is missing table %s", table.name)
		}
		stmt, err := db.PrepareContext(ctx, "SELECT "+table.columns+" FROM "+table.name+" LIMIT 0")
		if err != nil {
			return fmt.Errorf("invalid catalog schema for %s: %w", table.name, err)
		}
		if err := stmt.Close(); err != nil {
			return err
		}
	}
	return validateOptionalMenuLabels(ctx, db)
}

func validateSeed(ctx context.Context, db *sql.DB) error {
	var app, version, seed int
	if err := db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&app); err != nil {
		return err
	}
	if app != applicationID {
		return errors.New("file is not a MealMate V2 catalog")
	}
	if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if err := db.QueryRowContext(ctx, "SELECT schema_version FROM seed_manifest WHERE id = 1").Scan(&seed); err != nil {
		return fmt.Errorf("catalog seed manifest: %w", err)
	}
	if version != schemaVersion || seed != schemaVersion {
		return fmt.Errorf("unsupported catalog schema version: database %d, seed %d", version, seed)
	}
	return nil
}
