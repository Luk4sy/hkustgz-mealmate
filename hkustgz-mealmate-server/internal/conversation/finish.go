package conversation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

var ErrNotPending = errors.New("turn already ended")

// Complete publishes the assistant text and its result snapshot atomically.
func Complete(ctx context.Context, db *sql.DB, id string, result json.RawMessage) error {
	return CompleteWithMealSearch(ctx, db, id, result, MealSearchChange{})
}

func CompleteWithMealSearch(ctx context.Context, db *sql.DB, id string, result json.RawMessage, change MealSearchChange) error {
	var reply struct {
		Text *string `json:"text"`
	}
	if err := json.Unmarshal(result, &reply); err != nil {
		return err
	}
	if reply.Text == nil {
		return errors.New("missing reply text")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var conversationID, updated string
	err = tx.QueryRowContext(ctx, `UPDATE conversation_turn SET status='completed',result_json=?
 WHERE request_id=? AND status='pending' RETURNING conversation_id`, string(result), id).Scan(&conversationID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotPending
	}
	if err != nil {
		return err
	}
	if change.choice != nil {
		text, err := change.choice.save(ctx, tx, conversationID, id, *reply.Text)
		if err != nil {
			return err
		}
		reply.Text = &text
	}
	err = tx.QueryRowContext(ctx, `UPDATE message SET text=? WHERE request_id=? AND role='assistant' RETURNING id`, *reply.Text, id).Scan(&updated)
	if err != nil {
		return err
	}
	if err := change.apply(ctx, tx, conversationID); err != nil {
		return err
	}
	return tx.Commit()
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
