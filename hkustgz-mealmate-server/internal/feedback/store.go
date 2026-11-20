// Package feedback stores a user's current preference for each food.
package feedback

import (
	"context"
	"database/sql"
	"time"
)

type State struct {
	FoodID    string  `json:"food_id"`
	Value     *string `json:"value"`
	UpdatedAt *string `json:"updated_at"`
}

type rowReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Read returns sql.ErrNoRows only when the food itself does not exist.
func Read(ctx context.Context, db rowReader, owner, foodID string) (State, error) {
	var state State
	err := db.QueryRowContext(ctx, `SELECT f.id, p.value, p.updated_at FROM food AS f
 LEFT JOIN food_feedback AS p ON p.food_id=f.id AND p.user_id=?
 WHERE f.id=?`, owner, foodID).Scan(&state.FoodID, &state.Value, &state.UpdatedAt)
	return state, err
}

func Set(ctx context.Context, db *sql.DB, owner, foodID string, value *string) (State, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return State{}, err
	}
	defer tx.Rollback()
	// Write first so concurrent setters serialize before reading back their own state.
	if value == nil {
		_, err = tx.ExecContext(ctx, "DELETE FROM food_feedback WHERE user_id=? AND food_id=?", owner, foodID)
	} else {
		_, err = tx.ExecContext(ctx, `INSERT INTO food_feedback(user_id,food_id,value,updated_at)
 SELECT ?,id,?,? FROM food WHERE id=?
 ON CONFLICT(user_id,food_id) DO UPDATE SET value=excluded.value, updated_at=excluded.updated_at
 WHERE food_feedback.value <> excluded.value`, owner, *value, time.Now().UTC().Format(time.RFC3339Nano), foodID)
	}
	if err != nil {
		return State{}, err
	}
	state, err := Read(ctx, tx, owner, foodID)
	if err != nil {
		return State{}, err
	}
	return state, tx.Commit()
}
