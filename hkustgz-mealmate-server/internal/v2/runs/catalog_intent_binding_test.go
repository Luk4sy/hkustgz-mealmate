package runs

import (
	"database/sql"
	"strings"
	"testing"
)

// Technical executor faults end the SDK invocation. Exercise the same live
// executor directly to prove a failed write or read also discards its staged Intent.
func TestCatalogIntentExecutorFaultDiscardsBinding(t *testing.T) {
	for _, tc := range []struct {
		name, fault, errorText string
	}{
		{"catalog_unavailable", "", "catalog_unavailable"},
		{"observation_insert", `CREATE TRIGGER reject_test_observation BEFORE INSERT ON v2_catalog_observation
BEGIN SELECT RAISE(ABORT, 'test observation insert failed'); END;`, "test observation insert failed"},
		{"observation_commit", `CREATE TABLE test_observation_parent (id INTEGER PRIMARY KEY);
CREATE TABLE test_observation_child (id INTEGER REFERENCES test_observation_parent(id) DEFERRABLE INITIALLY DEFERRED);
CREATE TRIGGER reject_test_observation AFTER INSERT ON v2_catalog_observation
BEGIN INSERT INTO test_observation_child VALUES(1); END;`, "FOREIGN KEY constraint failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCatalogFixture(t)
			run := f.newRun(t, "owner")
			run.inputs[0].Text = "上次预算16元，这次请推荐北面馆15元以内的正餐。"
			sqlExec(t, f.manager.db, "UPDATE v2_input SET text=? WHERE run_id=? AND seq=1", run.inputs[0].Text, run.worker.id)
			first := run.proposal(t, "search_dishes", `{"purpose":"recommend","intent":{"kind":"recommend",
"source_input_seq":1,"clauses":[],"budget":{"op":"lte","amount_fen":1600,"quote":"上次预算16元"}}}`)
			first.RequireIntent = true
			menu := f.menu
			if tc.fault != "" {
				sqlExec(t, f.manager.db, tc.fault)
			} else {
				var err error
				menu, err = sql.Open("sqlite3", ":memory:")
				if err != nil {
					t.Fatal(err)
				}
				if err := menu.Close(); err != nil {
					t.Fatal(err)
				}
			}
			wire, err := run.worker.executeCatalogTool(t.Context(), menu, f.digest, first)
			if len(wire) != 0 || err == nil || !strings.Contains(err.Error(), tc.errorText) {
				t.Fatalf("expected the injected %s fault and no receipt: wire=%s err=%v", tc.name, wire, err)
			}
			var observations, states, audits int
			err = f.manager.db.QueryRowContext(t.Context(), `
SELECT (SELECT count(*) FROM v2_catalog_observation WHERE run_id=?1),
       (SELECT count(*) FROM v2_constraint_state WHERE run_id=?1),
       (SELECT count(*) FROM v2_constraint_change_audit WHERE run_id=?1)`, run.worker.id).Scan(&observations, &states, &audits)
			if err != nil || observations != 0 || states != 0 || audits != 0 {
				t.Fatalf("fault left persisted data: observation=%d state=%d audit=%d err=%v", observations, states, audits, err)
			}
			if tc.fault != "" {
				sqlExec(t, f.manager.db, "DROP TRIGGER reject_test_observation")
			}

			corrected := run.proposal(t, "search_dishes", `{"purpose":"recommend","intent":{"kind":"recommend",
"source_input_seq":1,"clauses":[{"kind":"restaurant","value":"r1","strength":"hard","quote":"北面馆"}],
"budget":{"op":"lte","amount_fen":1500,"quote":"15元以内"}}}`)
			corrected.RequireIntent = true
			got, err := run.execute(t, corrected)
			if err != nil {
				t.Fatal(err)
			}
			expectStatus(t, got, "ok", "")
			var cap int64
			var restaurant string
			err = f.manager.db.QueryRowContext(t.Context(), `
SELECT json_extract(state_json,'$.max_price_fen'),json_extract(state_json,'$.restaurant_id')
FROM v2_constraint_state WHERE run_id=? AND version=1`, run.worker.id).Scan(&cap, &restaurant)
			if err != nil || cap != 1500 || restaurant != "r1" {
				t.Fatalf("corrected call did not persist its own constraints: cap=%d restaurant=%q err=%v", cap, restaurant, err)
			}
		})
	}
}
