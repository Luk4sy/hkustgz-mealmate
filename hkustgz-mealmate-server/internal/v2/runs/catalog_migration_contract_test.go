package runs

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
)

const (
	legacyOwner               = "calculator-owner"
	legacyConversationID      = "legacy-calculator-conversation"
	legacyRunID               = "legacy-calculator-run"
	legacyMessageID           = "legacy-calculator-message"
	wantCatalogRuntimeVersion = 2
)

// Frozen Slice 1 DDL. The fixture must remain pre-migration when Open changes.
const sliceOneRuntimeSchema = `
CREATE TABLE v2_conversation(id TEXT PRIMARY KEY,owner TEXT NOT NULL);
CREATE TABLE v2_run(id TEXT PRIMARY KEY,conversation TEXT NOT NULL REFERENCES v2_conversation(id),client_id TEXT NOT NULL,
 status TEXT NOT NULL CHECK(status IN ('running','completed','cancelled','failed')),
 accepted_rev INTEGER NOT NULL DEFAULT 1,applied_rev INTEGER NOT NULL DEFAULT 0,models INTEGER NOT NULL DEFAULT 0,proposals INTEGER NOT NULL DEFAULT 0,
 value REAL,message_id TEXT NOT NULL DEFAULT '',text TEXT NOT NULL DEFAULT '',error_code TEXT NOT NULL DEFAULT '',UNIQUE(conversation,client_id));
CREATE UNIQUE INDEX v2_one_active ON v2_run(conversation) WHERE status='running';
CREATE TABLE v2_input(run_id TEXT NOT NULL REFERENCES v2_run(id),seq INTEGER NOT NULL,client_id TEXT NOT NULL,ticket TEXT NOT NULL,text TEXT NOT NULL,
 state TEXT NOT NULL,PRIMARY KEY(run_id,seq),UNIQUE(run_id,client_id));
CREATE TABLE v2_model(run_id TEXT NOT NULL REFERENCES v2_run(id),model_no INTEGER NOT NULL,input_rev INTEGER NOT NULL,invocation_id TEXT NOT NULL,http_attempts INTEGER NOT NULL DEFAULT 0,PRIMARY KEY(run_id,model_no));
CREATE TABLE v2_call(run_id TEXT NOT NULL,model_no INTEGER NOT NULL,input_rev INTEGER NOT NULL,invocation_id TEXT NOT NULL,call_id TEXT NOT NULL,tool TEXT NOT NULL,
 FOREIGN KEY(run_id,model_no) REFERENCES v2_model(run_id,model_no));
CREATE TABLE v2_observation(id TEXT PRIMARY KEY,run_id TEXT NOT NULL REFERENCES v2_run(id),input_rev INTEGER NOT NULL,call_id TEXT NOT NULL,value REAL NOT NULL,UNIQUE(run_id,call_id));
CREATE TABLE v2_event(run_id TEXT NOT NULL REFERENCES v2_run(id),seq INTEGER NOT NULL,kind TEXT NOT NULL,data TEXT NOT NULL,PRIMARY KEY(run_id,seq));`

func seedSliceOneRuntime(t *testing.T, path string) map[string]string {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	sqlExec(t, db, "PRAGMA foreign_keys=ON; PRAGMA application_id=1296904753;"+sliceOneRuntimeSchema)
	sqlExec(t, db, "INSERT INTO v2_conversation VALUES(?,?)", legacyConversationID, legacyOwner)
	sqlExec(t, db, `
INSERT INTO v2_run(id,conversation,client_id,status,accepted_rev,applied_rev,models,proposals,value,message_id,text)
VALUES(?,?,'legacy-request','completed',1,1,2,2,42.5,?,'42.5')`, legacyRunID, legacyConversationID, legacyMessageID)
	sqlExec(t, db, "INSERT INTO v2_input VALUES(?,1,'legacy-request','first-ticket','40 + 2.5','response_received')", legacyRunID)
	sqlExec(t, db, "INSERT INTO v2_model VALUES(?,1,1,'legacy-invocation',1),(?,2,1,'legacy-invocation',1)", legacyRunID, legacyRunID)
	sqlExec(t, db, "INSERT INTO v2_call VALUES(?,1,1,'legacy-invocation','legacy-calc-call','calculator'),(?,2,1,'legacy-invocation','legacy-finish-call','finish')", legacyRunID, legacyRunID)
	sqlExec(t, db, "INSERT INTO v2_observation VALUES('legacy-numeric-observation',?,1,'legacy-calc-call',42.5)", legacyRunID)
	sqlExec(t, db, `INSERT INTO v2_event VALUES
(?,1,'result','{"kind":"calculation","value":42.5,"obs_id":"legacy-numeric-observation","message_id":"legacy-calculator-message","text":"42.5"}'),
(?,2,'done','{"status":"completed"}')`, legacyRunID, legacyRunID)

	if version := catalogRuntimeVersion(t, db); version != 0 {
		t.Fatalf("old fixture starts at Runtime version %d, want 0", version)
	}
	return catalogRuntimeLayout(t, db)
}

func catalogRuntimeVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var version int
	if err := db.QueryRowContext(t.Context(), "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	return version
}

func catalogRuntimeLayout(t *testing.T, db *sql.DB) map[string]string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), "SELECT name,rootpage,sql FROM sqlite_schema WHERE sql IS NOT NULL")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	layout := make(map[string]string)
	for rows.Next() {
		var name, ddl string
		var root int
		if err := rows.Scan(&name, &root, &ddl); err != nil {
			t.Fatal(err)
		}
		layout[name] = fmt.Sprintf("%d %s", root, ddl)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return layout
}

func requireCatalogRuntimeMigration(t *testing.T, db *sql.DB) {
	t.Helper()
	if got := catalogRuntimeVersion(t, db); got != wantCatalogRuntimeVersion {
		t.Fatalf("Runtime user_version=%d, want %d after additive Catalog migration", got, wantCatalogRuntimeVersion)
	}
	layout := catalogRuntimeLayout(t, db)
	for _, table := range []string{"v2_catalog_observation", "v2_constraint_state", "v2_constraint_change_audit", "v2_recommendation_result", "v2_catalog_pending_addition"} {
		if layout[table] == "" {
			t.Errorf("Runtime migration did not create %s", table)
		}
	}
	var violations int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM pragma_foreign_key_check").Scan(&violations); err != nil || violations != 0 {
		t.Fatalf("foreign key check: violations=%d err=%v", violations, err)
	}
}

func TestRuntimeCatalogMigrationIsAdditive(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy_%t", legacy), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "runtime.sqlite")
			var original map[string]string
			if legacy {
				original = seedSliceOneRuntime(t, path)
			}
			db, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			requireCatalogRuntimeMigration(t, db)
			migrated := catalogRuntimeLayout(t, db)
			for name, ddl := range original {
				if migrated[name] != ddl {
					t.Errorf("migration rebuilt or changed legacy %s: got %q, want %q", name, migrated[name], ddl)
				}
			}
			if err := db.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			requireCatalogRuntimeMigration(t, reopened)
			if !reflect.DeepEqual(catalogRuntimeLayout(t, reopened), migrated) {
				t.Fatal("reopening changed the migrated Runtime schema")
			}
		})
	}
}

func requireLegacyCalculatorResult(t *testing.T, db *sql.DB) {
	t.Helper()
	manager := &Manager{db: db}
	snapshot, err := manager.Locate(t.Context(), legacyOwner, legacyConversationID, "legacy-request")
	if err != nil || snapshot.ID != legacyRunID || snapshot.Status != "completed" || snapshot.Value == nil ||
		*snapshot.Value != 42.5 || snapshot.Text != "42.5" || snapshot.MessageID != legacyMessageID || snapshot.Models != 2 ||
		snapshot.Proposals != 2 || snapshot.HTTPAttempts != 2 {
		t.Fatalf("legacy Calculator Snapshot changed: %+v, %v", snapshot, err)
	}
	history, err := manager.History(t.Context(), legacyOwner, legacyConversationID)
	if err != nil || len(history) != 2 || history[1]["role"] != "assistant" || history[1]["id"] != legacyMessageID || history[1]["text"] != "42.5" {
		t.Fatalf("legacy Calculator history changed: %+v, %v", history, err)
	}
	events, err := manager.Events(t.Context(), legacyOwner, legacyRunID, 0)
	if err != nil || len(events) != 2 || events[0].Kind != "result" || events[1].Kind != "done" {
		t.Fatalf("legacy Calculator events changed: %+v, %v", events, err)
	}
	var result map[string]any
	decodeContractJSON(t, json.RawMessage(events[0].Data), &result)
	if result["kind"] != "calculation" || result["value"] != 42.5 || result["obs_id"] != "legacy-numeric-observation" || result["message_id"] != legacyMessageID {
		t.Fatalf("legacy scalar event changed: %s", events[0].Data)
	}
	var value float64
	var call string
	var rev int
	if err := db.QueryRowContext(t.Context(), "SELECT value,call_id,input_rev FROM v2_observation WHERE id=? AND run_id=?",
		"legacy-numeric-observation", legacyRunID).Scan(&value, &call, &rev); err != nil || value != 42.5 || call != "legacy-calc-call" || rev != 1 {
		t.Fatalf("legacy numeric observation changed: value=%v call=%q rev=%d err=%v", value, call, rev, err)
	}
}

func TestLegacyCalculatorSurvivesCatalogMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.sqlite")
	seedSliceOneRuntime(t, path)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	requireLegacyCalculatorResult(t, db)
	requireCatalogRuntimeMigration(t, db)
	config := rt.WithDevelopmentCalculator(rt.Config{}).Defaults()
	fixture := &catalogFixture{manager: &Manager{db: db, config: config}}
	r := fixture.newRun(t, legacyOwner)
	call := r.proposal(t, "calculator", `{"op":"add","a":40,"b":2}`)
	observed, err := config.Tools[0].Execute(t.Context(), r.worker, call.Step, call.ID, call.Args)
	if err != nil || observed.Status != "ok" || observed.Value == nil || *observed.Value != 42 {
		t.Fatalf("new numeric calculation failed after migration: %+v, %v", observed, err)
	}
	finish := r.proposal(t, "finish", fmt.Sprintf(`{"obs_id":%q}`, observed.ID))
	committed, err := config.Tools[1].Execute(t.Context(), r.worker, finish.Step, finish.ID, finish.Args)
	if err != nil || committed.Status != "committed" {
		t.Fatalf("new Calculator finish failed after migration: %+v, %v", committed, err)
	}
	snapshot, err := fixture.manager.Snapshot(t.Context(), legacyOwner, r.worker.id)
	if err != nil || snapshot.Value == nil || *snapshot.Value != 42 || snapshot.Status != "completed" {
		t.Fatalf("new scalar result was not persisted: %+v, %v", snapshot, err)
	}
	var results int
	if err := db.QueryRowContext(t.Context(), "SELECT count(*) FROM v2_recommendation_result").Scan(&results); err != nil || results != 0 {
		t.Fatalf("Calculator wrote a dining result: count=%d err=%v", results, err)
	}
	requireLegacyCalculatorResult(t, db)
}

func TestRuntimeCatalogMigrationRollsBackOnConflict(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.sqlite")
	seedSliceOneRuntime(t, path)
	raw, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	sqlExec(t, raw, "CREATE VIEW v2_recommendation_result AS SELECT id FROM v2_run")
	original := catalogRuntimeLayout(t, raw)

	db, err := Open(path)
	if err == nil {
		db.Close()
		t.Fatal("Runtime accepted a conflicting result object instead of rolling back migration")
	}
	if catalogRuntimeVersion(t, raw) != 0 || !reflect.DeepEqual(catalogRuntimeLayout(t, raw), original) {
		t.Fatal("failed migration left a version marker or partial DDL changes")
	}
	requireLegacyCalculatorResult(t, raw)
}

func TestRuntimePendingCheckpointUpgradesVersionOne(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime.sqlite")
	seedSliceOneRuntime(t, path)
	legacy, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	sqlExec(t, legacy, catalogRuntimeMigration+"PRAGMA user_version=1;")
	state := `{"max_price_fen":1500,"restaurant_id":"r1"}`
	if _, err := legacy.ExecContext(t.Context(),
		"INSERT INTO v2_constraint_state VALUES(?,1,1,?)", legacyRunID, state); err != nil {
		t.Fatal(err)
	}
	original := catalogRuntimeLayout(t, legacy)
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	requireCatalogRuntimeMigration(t, db)
	requireLegacyCalculatorResult(t, db)
	migrated := catalogRuntimeLayout(t, db)
	for name, ddl := range original {
		if got := migrated[name]; got != ddl {
			t.Fatalf("version one object %s changed: %s", name, got)
		}
	}
	var got string
	if err := db.QueryRowContext(t.Context(), "SELECT state_json FROM v2_constraint_state WHERE run_id=?", legacyRunID).Scan(&got); err != nil || got != state {
		t.Fatalf("previously committed task state changed: %q, %v", got, err)
	}
}
