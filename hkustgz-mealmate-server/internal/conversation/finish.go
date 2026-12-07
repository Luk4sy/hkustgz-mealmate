package conversation

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mattn/go-sqlite3"
)

var ErrNotPending = errors.New("turn already ended")

// VerificationReader is the read side of the transaction reserved for a turn.
type VerificationReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// TurnVerification builds the final result and related writes from one snapshot.
// A non-nil error rolls back the reservation without writing a success terminal.
type TurnVerification func(context.Context, VerificationReader) (json.RawMessage, MealSearchChange, error)

// TurnCommitError means the caller must resolve the original persisted turn
// before deciding whether to write a failure terminal.
type TurnCommitError struct{ Err error }

func (e *TurnCommitError) Error() string { return "could not confirm turn commit: " + e.Err.Error() }
func (e *TurnCommitError) Unwrap() error { return e.Err }

// Complete publishes the assistant text and its result snapshot atomically.
func Complete(ctx context.Context, db *sql.DB, id string, result json.RawMessage) error {
	return CompleteWithMealSearch(ctx, db, id, result, MealSearchChange{})
}

func CompleteWithMealSearch(ctx context.Context, db *sql.DB, id string, result json.RawMessage, change MealSearchChange) error {
	text, err := replyText(result)
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := completeTurn(ctx, tx, id, result, text, change); err != nil {
		return err
	}
	return tx.Commit()
}

// VerifyAndComplete reserves the writer before the first fact read. The
// verified result and related state are written and committed on that writer.
func VerifyAndComplete(ctx context.Context, db *sql.DB, owner, conversationID, requestID string, verify TurnVerification) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var busyMS int
	if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&busyMS); err != nil {
		return err
	}
	// sqlite3_interrupt does not interrupt its native busy handler. Use
	// immediate lock attempts on this connection and let Go wait for the
	// writer, so a deadline or shutdown stops waiting. COMMIT also cannot
	// wait natively (the driver does not pass a context into it).
	if busyMS > 0 {
		defer restoreBusyTimeout(conn, busyMS)
		if _, err := conn.ExecContext(ctx, "PRAGMA busy_timeout=0"); err != nil {
			return err
		}
	}
	tx, err := reserveVerificationWriter(ctx, conn, owner, conversationID, requestID, time.Duration(busyMS)*time.Millisecond)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, change, err := verify(ctx, tx)
	if err != nil {
		return err
	}
	text, err := replyText(result)
	if err != nil {
		return err
	}
	if err := completeTurn(ctx, tx, requestID, result, text, change); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return &TurnCommitError{Err: err}
	}
	return nil
}

func restoreBusyTimeout(conn *sql.Conn, ms int) {
	// This pragma is connection-local and does not acquire a SQLite file lock.
	// A discarded connection is already gone. If reset fails on a live one,
	// discard it so other users of the pool cannot inherit the temporary value.
	if _, err := conn.ExecContext(context.Background(), fmt.Sprintf("PRAGMA busy_timeout=%d", ms)); err != nil {
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	}
}

func reserveVerificationWriter(ctx context.Context, conn *sql.Conn, owner, conversationID, requestID string, wait time.Duration) (*sql.Tx, error) {
	retryUntil := time.Now().Add(wait)
	for {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		// A deferred transaction must reserve the writer before any fact read.
		// The write also checks that this exact turn still belongs to the caller.
		var reserved string
		err = tx.QueryRowContext(ctx, `UPDATE conversation_turn SET status=status
 WHERE request_id=? AND conversation_id=? AND status='pending'
   AND EXISTS(SELECT 1 FROM conversation WHERE id=? AND user_id=?)
 RETURNING request_id`, requestID, conversationID, conversationID, owner).Scan(&reserved)
		if err == nil {
			return tx, nil
		}
		_ = tx.Rollback()
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotPending
		}
		var sqliteErr sqlite3.Error
		remaining := time.Until(retryUntil)
		if !errors.As(err, &sqliteErr) || sqliteErr.Code != sqlite3.ErrBusy || remaining <= 0 {
			return nil, err
		}
		timer := time.NewTimer(min(10*time.Millisecond, remaining))
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

func replyText(result json.RawMessage) (string, error) {
	var reply struct {
		Text *string `json:"text"`
	}
	if err := json.Unmarshal(result, &reply); err != nil {
		return "", err
	}
	if reply.Text == nil {
		return "", errors.New("missing reply text")
	}
	return *reply.Text, nil
}

func completeTurn(ctx context.Context, tx *sql.Tx, id string, result json.RawMessage, text string, change MealSearchChange) error {
	var conversationID, updated string
	err := tx.QueryRowContext(ctx, `UPDATE conversation_turn SET status='completed',result_json=?
 WHERE request_id=? AND status='pending' RETURNING conversation_id`, string(result), id).Scan(&conversationID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotPending
	}
	if err != nil {
		return err
	}
	if change.choice != nil {
		text, err = change.choice.save(ctx, tx, conversationID, id, text)
		if err != nil {
			return err
		}
	}
	err = tx.QueryRowContext(ctx, `UPDATE message SET text=? WHERE request_id=? AND role='assistant' RETURNING id`, text, id).Scan(&updated)
	if err != nil {
		return err
	}
	return change.apply(ctx, tx, conversationID)
}

// StatusByRequestID is used by the worker to resolve an uncertain commit
// using its own server-issued request ID.
func StatusByRequestID(ctx context.Context, db *sql.DB, id string) (string, error) {
	var status string
	err := db.QueryRowContext(ctx, `SELECT status FROM conversation_turn WHERE request_id=?`, id).Scan(&status)
	return status, err
}

type Failure struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

func Fail(ctx context.Context, db *sql.DB, id string, f Failure) error {
	failure, err := json.Marshal(f)
	if err != nil {
		return err
	}
	var updated string
	err = db.QueryRowContext(ctx, `UPDATE conversation_turn SET status='failed',error_json=?
 WHERE request_id=? AND status='pending' RETURNING request_id`, string(failure), id).Scan(&updated)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotPending
	}
	return err
}

// InterruptPending is called once before serving in the single-instance deployment.
func InterruptPending(ctx context.Context, db *sql.DB) error {
	failure, err := json.Marshal(Failure{"server_interrupted", "服务重启，本轮已中断，可重新提交", true})
	if err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `UPDATE conversation_turn SET status='failed',error_json=? WHERE status='pending'`, string(failure))
	return err
}
