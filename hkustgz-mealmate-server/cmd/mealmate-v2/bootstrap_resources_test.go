package main

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runs"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"github.com/mattn/go-sqlite3"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func bootstrapTestProvider(name, baseURL string) model.Model {
	return rt.NewProvider(name, "local-test", baseURL, &http.Client{}, 0)
}

// P3-AT03: inspect the two actual pools owned by the service entry.
func TestDevelopmentBootstrapOwnsIndependentDatabases(t *testing.T) {
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	sourcePath := filepath.Join(t.TempDir(), "published.sqlite")
	createBootstrapCatalog(t, sourcePath, "")
	sourceSHA := bootstrapSHA(t, sourcePath)
	realDir := t.TempDir()
	alias := filepath.Join(t.TempDir(), "runtime-dir-alias")
	if err := os.Symlink(realDir, alias); err != nil {
		t.Fatal(err)
	}
	runtimePath := filepath.Join(alias, "runtime.db")
	args := appendCatalogArgs(bootstrapArgs(runtimePath, "127.0.0.1:0", "http://127.0.0.1:1/v1"), sourcePath, sourceSHA)
	s, err := openDevelopmentService(t.Context(), args, bootstrapTestProvider)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
		assertBootstrapTempEmpty(t, temp)
		assertBootstrapUnlocked(t, filepath.Join(realDir, "runtime.db"))
		if got := bootstrapSHA(t, sourcePath); got != sourceSHA {
			t.Error("Catalog source changed")
		}
	}()
	if s.catalogDB == nil || s.runtimeDB == nil || s.catalogDB == s.runtimeDB {
		t.Fatal("expected separate live Catalog and Runtime pools")
	}
	identity := func(db *sql.DB) (string, os.FileInfo) {
		t.Helper()
		var file string
		if err := db.QueryRowContext(t.Context(), "SELECT file FROM pragma_database_list WHERE name='main'").Scan(&file); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		return file, info
	}
	snapshot, catalogInfo := identity(s.catalogDB)
	_, runtimeInfo := identity(s.runtimeDB)
	runtimeSource, err := os.Stat(filepath.Join(realDir, "runtime.db"))
	if err != nil || !os.SameFile(runtimeInfo, runtimeSource) || os.SameFile(runtimeInfo, catalogInfo) {
		t.Fatalf("Runtime identity is incorrect or shared with Catalog: %v", err)
	}
	if got := bootstrapSHA(t, snapshot); got != sourceSHA {
		t.Fatalf("SQLite's Catalog file has SHA %s, want %s", got, sourceSHA)
	}
	assertBootstrapCatalogPrice(t, s.catalogDB)
	if _, err := s.catalogDB.ExecContext(t.Context(), "PRAGMA query_only=OFF"); err != nil {
		t.Fatal(err)
	}
	_, err = s.catalogDB.ExecContext(t.Context(), "UPDATE food_variants SET price_fen=2425")
	var sqliteErr sqlite3.Error
	if !errors.As(err, &sqliteErr) || sqliteErr.Code != sqlite3.ErrReadonly {
		t.Fatalf("Catalog write = %v, want SQLITE_READONLY", err)
	}
	if _, err := s.runtimeDB.ExecContext(t.Context(), "INSERT INTO v2_conversation VALUES('bootstrap','fixture')"); err != nil {
		t.Fatalf("Runtime is not writable: %v", err)
	}
	if got := bootstrapSHA(t, snapshot); got != sourceSHA {
		t.Error("Catalog snapshot changed")
	}
}

func assertBootstrapCatalogPrice(t *testing.T, db *sql.DB) {
	t.Helper()
	ref := catalog.Reference{RestaurantID: "r1", FoodID: "f1", VariantID: "f1:base"}
	fact, err := catalog.ReadVariant(t.Context(), db, ref)
	if err != nil || fact.Reference != ref || fact.PriceFen != (sql.NullInt64{Int64: 1500, Valid: true}) {
		t.Fatalf("verified Catalog fact = %+v, %v", fact, err)
	}
}

// P3-AT03: a rejected Runtime path must leave the fixed Catalog usable.
func TestDevelopmentBootstrapProtectsCatalogSideFiles(t *testing.T) {
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	for _, tc := range []struct{ name, suffix string }{
		{"wal", "-wal"},
		{"shm", "-shm"},
		{"journal", "-journal"},
		{"case_alias", "-wal"},
		{"dangling_lock_alias", "-wal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			catalogPath := filepath.Join(dir, "catalog.sqlite")
			createBootstrapCatalog(t, catalogPath, "")
			digest := bootstrapSHA(t, catalogPath)
			temp := t.TempDir()
			t.Setenv("TMPDIR", temp)

			aliasDir := filepath.Join(t.TempDir(), "catalog-directory-alias")
			if err := os.Symlink(dir, aliasDir); err != nil {
				t.Fatal(err)
			}
			runtimePath := filepath.Join(aliasDir, filepath.Base(catalogPath)+tc.suffix)
			sideFile := catalogPath + tc.suffix
			want := "reserved Catalog side file"
			switch tc.name {
			case "case_alias":
				base := filepath.Join(aliasDir, "CATALOG.SQLITE")
				runtimePath = base + "-WAL"
				if _, err := os.Stat(base); errors.Is(err, os.ErrNotExist) {
					// On a case-sensitive filesystem this names a different file.
					want = ""
				} else if err != nil {
					t.Fatal(err)
				}
			case "dangling_lock_alias":
				runtimePath = filepath.Join(dir, "runtime.db")
				if err := os.Symlink(sideFile, runtimePath+".lock"); err != nil {
					t.Fatal(err)
				}
				want = "check Runtime side file"
			}
			args := func(path string) []string {
				return appendCatalogArgs(bootstrapArgs(path, "127.0.0.1:0", "http://127.0.0.1:1/v1"), catalogPath, digest)
			}
			var providers int
			s, err := openDevelopmentService(t.Context(), args(runtimePath), func(name, baseURL string) model.Model {
				providers++
				return bootstrapTestProvider(name, baseURL)
			})
			if s != nil {
				if err := s.close(); err != nil {
					t.Error(err)
				}
			}
			if want == "" {
				if s == nil || err != nil || providers != 1 {
					t.Fatalf("distinct Runtime path was rejected: error=%v, Providers=%d", err, providers)
				}
			} else {
				if s != nil || err == nil || !strings.Contains(err.Error(), want) || providers != 0 {
					t.Errorf("bootstrap error=%v, Providers=%d, want %q and zero Provider constructions", err, providers, want)
				}
				assertBootstrapMissing(t, runtimePath)
				if tc.name != "dangling_lock_alias" {
					assertBootstrapMissing(t, runtimePath+".lock")
				}
			}
			assertBootstrapMissing(t, sideFile)
			assertBootstrapTempEmpty(t, temp)
			if got := bootstrapSHA(t, catalogPath); got != digest {
				t.Error("Catalog source changed during startup")
			}

			good, err := openDevelopmentService(t.Context(), args(filepath.Join(t.TempDir(), "runtime.db")), bootstrapTestProvider)
			if err != nil {
				t.Fatalf("Catalog could not reopen with an independent Runtime: %v", err)
			}
			if err := good.close(); err != nil {
				t.Fatal(err)
			}
			assertBootstrapTempEmpty(t, temp)
		})
	}
}

// P3-AT03/04: test real startup failures and count Provider construction at
// the assembly boundary, rather than inferring it from HTTP round trips.
func TestDevelopmentBootstrapReleasesResourcesOnFailure(t *testing.T) {
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	for _, tc := range []struct {
		name, want string
		providers  int
		hasRuntime bool
	}{
		{"wrong_sha_preserves_runtime", "SHA-256 mismatch", 0, true},
		{"schema_preserves_runtime", "food_variants", 0, true},
		{"invalid_port", "invalid listener address", 0, false},
		{"lock_conflict", "lock unavailable", 0, false},
		{"runtime_open", "not a Slice 1 database", 0, true},
		{"manager_open", "no such table: v2_run", 1, true},
		{"startup_cancelled", "context canceled", 0, false},
		{"cancel_during_bootstrap", "context canceled", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			catalogPath := filepath.Join(t.TempDir(), "catalog.sqlite")
			setup := ""
			if tc.name == "schema_preserves_runtime" {
				setup = "DROP TABLE food_variants"
			}
			createBootstrapCatalog(t, catalogPath, setup)
			catalogSHA := bootstrapSHA(t, catalogPath)
			runtimePath := filepath.Join(t.TempDir(), "runtime.db")
			var runtimeSHA string
			if tc.hasRuntime {
				if tc.name == "runtime_open" {
					if err := os.WriteFile(runtimePath, []byte("not a Runtime database"), 0600); err != nil {
						t.Fatal(err)
					}
				} else {
					db, err := runs.Open(runtimePath)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = db.Close() })
					if tc.name == "manager_open" {
						if _, err := db.ExecContext(t.Context(), "ALTER TABLE v2_run RENAME TO broken_runs"); err != nil {
							t.Fatal(err)
						}
					} else if _, err := db.ExecContext(t.Context(), `
INSERT INTO v2_conversation VALUES('prior','fixture');
INSERT INTO v2_run(id, conversation, client_id, status) VALUES('prior-run','prior','fixture','running');
`); err != nil {
						t.Fatal(err)
					}
					if err := db.Close(); err != nil {
						t.Fatal(err)
					}
				}
				runtimeSHA = bootstrapSHA(t, runtimePath)
			}
			if tc.name == "lock_conflict" {
				lock, err := lockDevDatabase(runtimePath)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = lock.Close() })
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if tc.name == "startup_cancelled" {
				cancel()
			}
			temp := t.TempDir()
			t.Setenv("TMPDIR", temp)
			addr := unusedBootstrapAddress(t)
			if tc.name == "invalid_port" {
				addr = "127.0.0.1:65536"
			}
			digest := catalogSHA
			if tc.name == "wrong_sha_preserves_runtime" {
				digest = strings.Repeat("0", 64)
			}
			args := appendCatalogArgs(bootstrapArgs(runtimePath, addr, "http://127.0.0.1:1/v1"), catalogPath, digest)
			var providers int
			s, err := openDevelopmentService(ctx, args, func(name, baseURL string) model.Model {
				providers++
				if tc.name == "cancel_during_bootstrap" {
					cancel()
				}
				return bootstrapTestProvider(name, baseURL)
			})
			if s != nil {
				_ = s.close()
				t.Fatal("unexpected service on bootstrap failure")
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) || providers != tc.providers {
				t.Errorf("error=%v, Provider constructions=%d; want %q and %d", err, providers, tc.want, tc.providers)
			}
			assertBootstrapTempEmpty(t, temp)
			if got := bootstrapSHA(t, catalogPath); got != catalogSHA {
				t.Error("Catalog changed during rejected startup")
			}
			if runtimeSHA != "" {
				if got := bootstrapSHA(t, runtimePath); got != runtimeSHA {
					t.Error("previous Runtime data changed during rejected startup")
				}
			} else if tc.name != "cancel_during_bootstrap" {
				assertBootstrapMissing(t, runtimePath)
			}
			switch tc.name {
			case "runtime_open", "manager_open", "cancel_during_bootstrap":
				assertBootstrapUnlocked(t, runtimePath)
			case "lock_conflict":
				if lock, err := lockDevDatabase(runtimePath); err == nil {
					_ = lock.Close()
					t.Error("rejected bootstrap released the first service's lock")
				}
			default:
				assertBootstrapMissing(t, runtimePath+".lock")
			}
		})
	}
}

// An unstarted service releases resources in reverse acquisition order.
func TestDevelopmentBootstrapUnwindsInReverseOrder(t *testing.T) {
	runtimePath := filepath.Join(t.TempDir(), "runtime.db")
	lock, err := lockDevDatabase(runtimePath)
	if err != nil {
		t.Fatal(err)
	}
	var closed []string
	s := &developmentService{
		lock: lock,
		runtimeDB: sql.OpenDB(closeProbe(func() {
			closed = append(closed, "runtime")
			if _, err := lock.Stat(); err != nil {
				t.Error("Runtime lock was closed before the Runtime pool")
			}
		})),
		catalogDB: sql.OpenDB(closeProbe(func() {
			closed = append(closed, "catalog")
			probe, err := lockDevDatabase(runtimePath)
			if err != nil {
				t.Error("Runtime lock still held when failed startup released Catalog")
				return
			}
			_ = probe.Close()
		})),
	}
	if err := s.close(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(closed, []string{"runtime", "catalog"}) {
		t.Fatalf("pool close order = %v", closed)
	}
}

type closeProbe func()

func (p closeProbe) Connect(context.Context) (driver.Conn, error) {
	return nil, errors.New("close probe does not open connections")
}
func (p closeProbe) Driver() driver.Driver { return nil }
func (p closeProbe) Close() error          { p(); return nil }

// P3-AT04: pause the actual SQLite settlement transaction, after worker
// cancellation, to inspect resource lifetime before letting it commit.
func TestDevelopmentShutdownWaitsForRuntimeSettlement(t *testing.T) {
	t.Setenv("MEALMATE_DEV_TOKEN", bootstrapToken)
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	source := filepath.Join(t.TempDir(), "catalog.sqlite")
	createBootstrapCatalog(t, source, "")
	runtimePath := filepath.Join(t.TempDir(), "runtime.db")
	modelEntered, settlementEntered, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	provider := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(modelEntered)
		<-r.Context().Done()
	}))
	t.Cleanup(provider.Close)
	addr := unusedBootstrapAddress(t)
	args := appendCatalogArgs(bootstrapArgs(runtimePath, addr, provider.URL), source, bootstrapSHA(t, source))
	s, err := openDevelopmentService(t.Context(), args, bootstrapTestProvider)
	if err != nil {
		t.Fatal(err)
	}
	started := false
	defer func() {
		if !started {
			_ = s.close()
		}
	}()
	conn, err := s.runtimeDB.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.Raw(func(driverConn any) error {
		return driverConn.(*sqlite3.SQLiteConn).RegisterFunc("block_test_settlement", func() int {
			close(settlementEntered)
			<-release
			return 1
		}, false)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), `
CREATE TRIGGER wait_for_test BEFORE UPDATE OF status ON v2_run WHEN NEW.status='failed'
BEGIN SELECT block_test_settlement(); END;
`); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	started = true
	go func() {
		defer close(done)
		done <- s.run(ctx)
	}()
	released := false
	t.Cleanup(func() {
		if !released {
			close(release)
		}
		stop()
		waitBootstrapExit(t, done)
	})
	base := "http://" + addr + "/api/v2"
	c := waitBootstrapJSON(t, base+"/conversations", http.MethodPost, "{}", 201, func(_ map[string]any) bool { return true })
	run := waitBootstrapJSON(t, base+"/conversations/"+c["id"].(string)+"/runs", http.MethodPost,
		`{"client_message_id":"hold","text":"hold"}`, 202, func(_ map[string]any) bool { return true })
	waitBootstrapSignal(t, modelEntered, "model entry")
	stop()
	waitBootstrapSignal(t, settlementEntered, "Runtime settlement")
	if listener, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		listener.Close()
		t.Error("HTTP still accepts connections during worker settlement")
	}
	assertBootstrapCatalogPrice(t, s.catalogDB)
	if lock, err := lockDevDatabase(runtimePath); err == nil {
		lock.Close()
		t.Error("Runtime lock released before settlement")
	}
	if s.runtimeDB.Stats().InUse != 1 {
		t.Error("settlement is not using the live Runtime pool")
	}
	released = true
	close(release)
	waitBootstrapExit(t, done)
	if s.catalogDB.Ping() == nil || s.runtimeDB.Ping() == nil {
		t.Fatal("database pool leaked after shutdown")
	}
	assertBootstrapTempEmpty(t, temp)
	assertBootstrapUnlocked(t, runtimePath)
	db, err := runs.Open(runtimePath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var status, code, finalEvent string
	rid := run["run_id"].(string)
	if err := db.QueryRow("SELECT status,error_code FROM v2_run WHERE id=?", rid).Scan(&status, &code); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT kind FROM v2_event WHERE run_id=? ORDER BY seq DESC LIMIT 1", rid).Scan(&finalEvent); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || code != "service_stopped" || finalEvent != "done" {
		t.Fatalf("persisted shutdown outcome = %q %q %q", status, code, finalEvent)
	}
}
