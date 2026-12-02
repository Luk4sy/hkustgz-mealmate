package runs

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

type catalogObservation struct {
	RunID, Tool, ArgsSHA, Digest string
	Scope                        catalogScope
	Receipt                      catalogReceipt
}

const catalogObservationColumns = `
SELECT id,run_id,tool,args_sha256,catalog_sha256,input_rev,status,data_json,warnings_json,scope_json,next_cursor
FROM v2_catalog_observation`

func scanCatalogObservation(row *sql.Row) (*catalogObservation, error) {
	var o catalogObservation
	var data, warnings, scope string
	err := row.Scan(&o.Receipt.ID, &o.RunID, &o.Tool, &o.ArgsSHA, &o.Digest, &o.Receipt.InputRev,
		&o.Receipt.Status, &data, &warnings, &scope, &o.Receipt.NextCursor)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	o.Receipt.Data = json.RawMessage(data)
	if err := json.Unmarshal([]byte(warnings), &o.Receipt.Warnings); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(scope), &o.Scope); err != nil {
		return nil, err
	}
	return &o, nil
}

func (l *live) catalogObservationForCall(ctx context.Context, callID string) (*catalogObservation, error) {
	return scanCatalogObservation(l.m.db.QueryRowContext(ctx, catalogObservationColumns+" WHERE run_id=? AND call_id=?", l.id, callID))
}

func (l *live) catalogObservationForRef(ctx context.Context, obsID string) (*catalogObservation, error) {
	return scanCatalogObservation(l.m.db.QueryRowContext(ctx, catalogObservationColumns+" WHERE run_id=? AND id=?", l.id, obsID))
}

type catalogCursor struct {
	scope string
	key   json.RawMessage
}

func (l *live) readCatalogCursor(ctx context.Context, cursor string, call catalogToolCall, digest string, version int) (catalogCursor, error) {
	var runID, tool, priorDigest, scope, key string
	var rev, constraintVersion int
	err := l.m.db.QueryRowContext(ctx, `
SELECT run_id,tool,catalog_sha256,input_rev,constraint_version,scope_json,cursor_key_json
FROM v2_catalog_observation WHERE next_cursor=?`, cursor).
		Scan(&runID, &tool, &priorDigest, &rev, &constraintVersion, &scope, &key)
	if errors.Is(err, sql.ErrNoRows) {
		return catalogCursor{}, rejectCatalog("invalid_cursor")
	}
	if err != nil {
		return catalogCursor{}, err
	}
	if runID != l.id || tool != call.Name {
		return catalogCursor{}, rejectCatalog("invalid_cursor")
	}
	var tuple []json.RawMessage
	if json.Unmarshal([]byte(key), &tuple) != nil || len(tuple) == 0 {
		return catalogCursor{}, rejectCatalog("invalid_cursor")
	}
	if rev != call.Step.Rev || constraintVersion != version || priorDigest != digest {
		return catalogCursor{}, rejectCatalog("stale_cursor")
	}
	return catalogCursor{scope: scope, key: json.RawMessage(key)}, nil
}

func (cursor catalogCursor) apply(q *catalogQuery) error {
	effectiveScope, err := json.Marshal(q.Scope)
	if err != nil {
		return err
	}
	if len(q.Changes) != 0 || !bytes.Equal(effectiveScope, []byte(cursor.scope)) {
		return rejectCatalog("invalid_cursor")
	}
	q.After = cursor.key
	return nil
}

func (l *live) hasCatalogEmptyQuery(ctx context.Context, call catalogToolCall, digest string, want catalogScope) (bool, error) {
	rows, err := l.m.db.QueryContext(ctx, `
SELECT scope_json FROM v2_catalog_observation
 WHERE run_id=? AND tool=? AND catalog_sha256=? AND input_rev=? AND constraint_version=? AND status='empty'`,
		l.id, call.Name, digest, call.Step.Rev, want.Version)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return false, err
		}
		var scope catalogScope
		if err := json.Unmarshal(raw, &scope); err != nil {
			return false, err
		}
		if scope.Purpose != "recommend" {
			continue
		}
		scope.Purpose = want.Purpose
		scope.Limit = want.Limit
		left, err := json.Marshal(scope)
		if err != nil {
			return false, err
		}
		right, err := json.Marshal(want)
		if err != nil {
			return false, err
		}
		if bytes.Equal(left, right) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (l *live) persistCatalogObservation(ctx context.Context, call catalogToolCall, digest, argsSHA string,
	query catalogQuery, receipt catalogReceipt, key json.RawMessage) error {
	scope, err := json.Marshal(query.Scope)
	if err != nil {
		return err
	}
	warnings, err := json.Marshal(receipt.Warnings)
	if err != nil {
		return err
	}
	var nextKey any
	if len(key) != 0 {
		nextKey = string(key)
	}
	return transaction(ctx, l.m.db, func(tx *sql.Tx) error {
		if query.Source != 0 {
			if err := l.saveCatalogChanges(ctx, tx, query.State, call.Step.Rev, query.Source, query.Changes); err != nil {
				return err
			}
		}
		if query.ApplyBudget {
			if _, err := tx.ExecContext(ctx, "DELETE FROM v2_catalog_pending_addition WHERE run_id=? AND kind='budget'", l.id); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `
INSERT INTO v2_catalog_observation(id,run_id,model_no,input_rev,call_id,tool,args_sha256,catalog_sha256,constraint_version,
 status,data_json,warnings_json,scope_json,next_cursor,cursor_key_json) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
			receipt.ID, l.id, call.Step.ModelNo, call.Step.Rev, call.ID, call.Name, argsSHA, digest, query.Scope.Version,
			receipt.Status, string(receipt.Data), string(warnings), string(scope), receipt.NextCursor, nextKey)
		if err != nil {
			return err
		}
		if call.RequireIntent && (query.Purpose == "recommend" || query.Source != 0) {
			// A corrected search establishes the original scope only when its
			// committed conditions actually match the rejected declaration.
			if _, err := tx.ExecContext(ctx, `
DELETE FROM v2_catalog_pending_addition WHERE run_id=? AND input_seq=? AND kind=? AND code=?`,
				l.id, call.Step.Rev, catalogTaskBoundaryKind, catalogTaskScopeKey(query.State.Conditions)); err != nil {
				return err
			}
		}
		return emit(ctx, tx, l.id, "tool_activity", object{"tool": call.Name, "state": "executed", "input_rev": call.Step.Rev})
	})
}
