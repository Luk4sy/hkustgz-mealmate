package runs

import (
	"context"
	"database/sql"
	"errors"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
)

// Task boundaries record rejected, sourced scope changes. They are private
// replacement provenance and are never promoted as pending constraints.
const catalogTaskBoundaryKind = "task_boundary"

// checkpointCatalogPending runs under the Run gate, after the intent's source
// has been verified and before a rejected tool call is acknowledged. It never
// versions the task, applies a release, or records a query Observation.
func (l *live) checkpointCatalogPending(ctx context.Context, digest string, rev int, additions []catalogPendingClause) error {
	if len(additions) == 0 {
		return nil
	}
	err := admissionTransaction(ctx, l.m.db, func(tx *sql.Tx) error {
		var accepted bool
		if err := tx.QueryRowContext(ctx, `
SELECT EXISTS(SELECT 1 FROM v2_run r
 JOIN v2_conversation c ON c.id=r.conversation
 JOIN v2_input i ON i.run_id=r.id AND i.seq=r.applied_rev
 WHERE r.id=? AND c.owner=? AND r.status='running'
 AND r.accepted_rev=? AND r.applied_rev=? AND i.state='response_received')`,
			l.id, l.owner, rev, rev).Scan(&accepted); err != nil {
			return err
		}
		if !accepted {
			return rejectCatalog("input_changed")
		}
		for _, clause := range additions {
			if clause.RunID != l.id || clause.Seq != rev {
				return rejectCatalog("invalid_intent_source")
			}
			if _, err := tx.ExecContext(ctx, `
INSERT INTO v2_catalog_pending_addition(run_id,input_seq,kind,value,code,catalog_sha256)
VALUES(?,?,?,?,?,?) ON CONFLICT(run_id,kind,value) DO NOTHING`,
				l.id, rev, clause.Kind, clause.Value, clause.Code, digest); err != nil {
				return err
			}
		}
		return ctx.Err()
	})
	if !errors.Is(err, errCommitAck) {
		return err
	}

	// The same immutable keys prove an acknowledged checkpoint across a
	// lost COMMIT response. A rollback never becomes an in-memory addition.
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settlementAttemptTimeout)
	defer cancel()
	for _, clause := range additions {
		var confirmed bool
		if err := l.m.db.QueryRowContext(readCtx, `
SELECT EXISTS(SELECT 1 FROM v2_catalog_pending_addition
 WHERE run_id=? AND input_seq=? AND kind=? AND value=? AND code=? AND catalog_sha256=?)`,
			l.id, rev, clause.Kind, clause.Value, clause.Code, digest).Scan(&confirmed); err != nil || !confirmed {
			return rt.Fault("commit_failed")
		}
	}
	return nil
}

// Both normal settlement and startup crash recovery fold the same verified
// additions into the task snapshot as part of writing the terminal outcome.
func promoteCatalogPending(ctx context.Context, tx *sql.Tx, runID string) error {
	rows, err := tx.QueryContext(ctx, `
SELECT p.input_seq,p.kind,p.value,p.code,p.catalog_sha256,c.owner
FROM v2_catalog_pending_addition p
JOIN v2_run r ON r.id=p.run_id
JOIN v2_conversation c ON c.id=r.conversation
WHERE p.run_id=? AND p.kind<>? ORDER BY p.input_seq,p.rowid`, runID, catalogTaskBoundaryKind)
	if err != nil {
		return err
	}
	defer rows.Close()
	var additions []catalogPendingClause
	var digest, owner string
	var seq int
	for rows.Next() {
		clause := catalogPendingClause{RunID: runID}
		if err := rows.Scan(&clause.Seq, &clause.Kind, &clause.Value, &clause.Code, &digest, &owner); err != nil {
			return err
		}
		seq = clause.Seq
		additions = append(additions, clause)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(additions) == 0 {
		return nil
	}
	worker := live{id: runID, owner: owner}
	state, err := worker.readCatalogConstraints(ctx, tx, digest)
	if err != nil {
		return err
	}
	pending := mergeCatalogPending(state.Pending, additions)
	if len(pending) != len(state.Pending) {
		if err := worker.saveCatalogPending(ctx, tx, digest, state.Version, seq, &catalogStoredConditions{state.Conditions, pending}); err != nil {
			return err
		}
	}
	return clearCatalogPending(ctx, tx, runID)
}

func clearCatalogPending(ctx context.Context, tx *sql.Tx, runID string) error {
	_, err := tx.ExecContext(ctx, "DELETE FROM v2_catalog_pending_addition WHERE run_id=? AND kind<>?", runID, catalogTaskBoundaryKind)
	return err
}
