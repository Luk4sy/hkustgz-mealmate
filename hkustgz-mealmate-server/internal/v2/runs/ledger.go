package runs

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

func (l *live) RecordHTTP(ctx context.Context, s rt.Step) error {
	_, err := l.m.db.ExecContext(ctx, "UPDATE v2_model SET http_attempts=http_attempts+1 WHERE run_id=? AND model_no=?", l.id, s.ModelNo)
	return err
}

func (l *live) RecordCalls(ctx context.Context, s rt.Step, calls []model.ToolCall) (used int, err error) {
	err = transaction(ctx, l.m.db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "UPDATE v2_run SET proposals=proposals+? WHERE id=? AND status='running' RETURNING proposals", len(calls), l.id).Scan(&used); err != nil {
			return err
		}
		for _, c := range calls {
			tool := c.Function.Name
			if tool != "calculator" && tool != "finish" {
				tool = "unknown"
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO v2_call VALUES(?,?,?,?,?,?)", l.id, s.ModelNo, s.Rev, s.Invocation, c.ID, tool); err != nil {
				return err
			}
		}
		return nil
	})
	return
}
func (l *live) Observe(ctx context.Context, s rt.Step, call string, value float64) (rt.Receipt, error) {
	oid := id()
	err := transaction(ctx, l.m.db, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `INSERT INTO v2_observation SELECT ?,id,?,?,? FROM v2_run WHERE id=? AND status='running'`, oid, s.Rev, call, value, l.id)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return rt.Fault("run_closed")
		}
		return emit(ctx, tx, l.id, "tool_activity", object{"tool": "calculator", "state": "executed", "input_rev": s.Rev})
	})
	return rt.Receipt{Status: "ok", ID: oid, Value: &value}, err
}
func (l *live) Finish(ctx context.Context, s rt.Step, oid string) (rt.Receipt, error) {
	l.gate.Lock()
	defer l.gate.Unlock()
	var result rt.Receipt
	err := transaction(ctx, l.m.db, func(tx *sql.Tx) error {
		var accepted, applied int
		err := tx.QueryRowContext(ctx, "SELECT accepted_rev,applied_rev FROM v2_run WHERE id=? AND status='running'", l.id).Scan(&accepted, &applied)
		if err != nil {
			return err
		}
		if accepted != s.Rev || applied != s.Rev {
			result = rt.Rejected("input_changed")
			return nil
		}
		var value float64
		err = tx.QueryRowContext(ctx, "SELECT value FROM v2_observation WHERE id=? AND run_id=? AND input_rev=?", oid, l.id, s.Rev).Scan(&value)
		if errors.Is(err, sql.ErrNoRows) {
			result = rt.Rejected("invalid_observation")
			return nil
		}
		if err != nil {
			return err
		}
		text, messageID := strconv.FormatFloat(value, 'g', -1, 64), id()
		if _, err := tx.ExecContext(ctx, "UPDATE v2_run SET status='completed',value=?,text=?,message_id=? WHERE id=? AND status='running'", value, text, messageID, l.id); err != nil {
			return err
		}
		if err := emit(ctx, tx, l.id, "result", object{"kind": "calculation", "value": value, "obs_id": oid, "message_id": messageID, "text": text}); err != nil {
			return err
		}
		if err := emit(ctx, tx, l.id, "done", object{"status": "completed"}); err != nil {
			return err
		}
		result = rt.Receipt{Status: "committed", ID: oid}
		return ctx.Err()
	})
	if err != nil {
		return rt.Receipt{}, rt.Fault("commit_failed")
	}
	return result, nil
}
