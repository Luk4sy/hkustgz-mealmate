package runs

import (
	"context"
	"database/sql"
	"fmt"
)

const runtimeSchemaVersion = 2

const catalogRuntimeMigration = `
CREATE TABLE v2_catalog_observation (
 id TEXT PRIMARY KEY NOT NULL,
 run_id TEXT NOT NULL REFERENCES v2_run(id),
 model_no INTEGER NOT NULL,
 input_rev INTEGER NOT NULL CHECK (input_rev > 0),
 call_id TEXT NOT NULL,
 tool TEXT NOT NULL,
 args_sha256 TEXT NOT NULL CHECK (length(args_sha256)=64 AND args_sha256 NOT GLOB '*[^0-9a-f]*'),
 catalog_sha256 TEXT NOT NULL CHECK (length(catalog_sha256)=64 AND catalog_sha256 NOT GLOB '*[^0-9a-f]*'),
 constraint_version INTEGER NOT NULL CHECK (constraint_version >= 0),
 status TEXT NOT NULL CHECK (status IN ('ok','empty','insufficient_evidence')),
 data_json TEXT NOT NULL CHECK (json_type(data_json)='object'),
 warnings_json TEXT NOT NULL CHECK (json_type(warnings_json)='array'),
 scope_json TEXT NOT NULL CHECK (json_type(scope_json)='object'),
 next_cursor TEXT UNIQUE,
 cursor_key_json TEXT CHECK (json_type(cursor_key_json)='array'),
 CHECK ((next_cursor IS NULL) = (cursor_key_json IS NULL)),
 UNIQUE (run_id,call_id),
 FOREIGN KEY (run_id,model_no) REFERENCES v2_model(run_id,model_no)
);
CREATE TABLE v2_constraint_state (
 run_id TEXT PRIMARY KEY NOT NULL REFERENCES v2_run(id),
 version INTEGER NOT NULL CHECK (version > 0),
 updated_input_seq INTEGER NOT NULL,
 state_json TEXT NOT NULL CHECK (json_type(state_json)='object'),
 FOREIGN KEY (run_id,updated_input_seq) REFERENCES v2_input(run_id,seq)
);
CREATE TABLE v2_constraint_change_audit (
 run_id TEXT NOT NULL REFERENCES v2_run(id),
 version INTEGER NOT NULL CHECK (version > 0),
 input_rev INTEGER NOT NULL,
 changes_json TEXT NOT NULL CHECK (json_type(changes_json)='array'),
 PRIMARY KEY (run_id,version),
 FOREIGN KEY (run_id,input_rev) REFERENCES v2_input(run_id,seq)
);
CREATE TABLE v2_recommendation_result (
 run_id TEXT PRIMARY KEY NOT NULL REFERENCES v2_run(id),
 schema_version INTEGER NOT NULL CHECK (schema_version > 0),
 catalog_sha256 TEXT NOT NULL CHECK (length(catalog_sha256)=64 AND catalog_sha256 NOT GLOB '*[^0-9a-f]*'),
 input_rev INTEGER NOT NULL,
 proposal_sha256 TEXT NOT NULL CHECK (length(proposal_sha256)=64 AND proposal_sha256 NOT GLOB '*[^0-9a-f]*'),
 payload_json TEXT NOT NULL CHECK (json_type(payload_json)='object'),
 FOREIGN KEY (run_id,input_rev) REFERENCES v2_input(run_id,seq)
);
CREATE TRIGGER v2_recommendation_result_no_update
BEFORE UPDATE ON v2_recommendation_result
BEGIN
 SELECT RAISE(ABORT,'recommendation result is immutable');
END;
CREATE TRIGGER v2_recommendation_result_no_replace
BEFORE INSERT ON v2_recommendation_result
WHEN EXISTS (SELECT 1 FROM v2_recommendation_result WHERE run_id=NEW.run_id)
BEGIN
 SELECT RAISE(ABORT,'recommendation result already exists');
END;
`

// This private journal is separate from versioned task state and public
// Observations. Entries contain verified structured clauses, not user text.
const catalogPendingMigration = `
CREATE TABLE v2_catalog_pending_addition (
 run_id TEXT NOT NULL REFERENCES v2_run(id),
 input_seq INTEGER NOT NULL,
 kind TEXT NOT NULL,
 value TEXT NOT NULL,
 code TEXT NOT NULL,
 catalog_sha256 TEXT NOT NULL CHECK (length(catalog_sha256)=64 AND catalog_sha256 NOT GLOB '*[^0-9a-f]*'),
 PRIMARY KEY (run_id,kind,value),
 FOREIGN KEY (run_id,input_seq) REFERENCES v2_input(run_id,seq)
);
`

func migrateRuntime(ctx context.Context, db *sql.DB, fresh bool) error {
	return transaction(ctx, db, func(tx *sql.Tx) error {
		if fresh {
			_, err := tx.ExecContext(ctx, schema+fmt.Sprintf("PRAGMA application_id=%d;", applicationID))
			if err != nil {
				return err
			}
		}
		var version int
		if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		switch version {
		case runtimeSchemaVersion:
			return nil
		case 0:
			if _, err := tx.ExecContext(ctx, catalogRuntimeMigration); err != nil {
				return fmt.Errorf("migrate Runtime to version 1: %w", err)
			}
			fallthrough
		case 1:
			if _, err := tx.ExecContext(ctx, catalogPendingMigration); err != nil {
				return fmt.Errorf("migrate Runtime to version %d: %w", runtimeSchemaVersion, err)
			}
			_, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version=%d", runtimeSchemaVersion))
			return err
		default:
			return fmt.Errorf("unsupported Runtime schema version %d", version)
		}
	})
}
