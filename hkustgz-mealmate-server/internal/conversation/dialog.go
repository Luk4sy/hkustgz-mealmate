package conversation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
)

// Field origins point to complete user utterances in this conversation.
func (m *MealSearchChange) SetOrigins(origins map[string]string) {
	if m != nil && m.state != nil {
		m.state.Origins = origins
	}
}

type PendingMeal struct {
	RequestID  string     `json:"request_id"`
	Conditions MealSearch `json:"conditions"`
	Unresolved string     `json:"unresolved,omitempty"`
	Question   string     `json:"question,omitempty"`
}

func (m *MealSearchChange) SetPending(p *PendingMeal) {
	if m != nil {
		m.pendingChanged, m.pending = true, p
	}
}

func writePendingMeal(ctx context.Context, tx *sql.Tx, id string, p *PendingMeal) error {
	if p == nil {
		_, err := tx.ExecContext(ctx, "DELETE FROM pending_meal WHERE conversation_id=?", id)
		return err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO pending_meal(conversation_id,request_id,conditions_json) VALUES(?,?,?)
  ON CONFLICT(conversation_id) DO UPDATE SET request_id=excluded.request_id,conditions_json=excluded.conditions_json`, id, p.RequestID, string(raw))
	return err
}

func ReadPendingMeal(ctx context.Context, db *sql.DB, owner, id string) (*PendingMeal, error) {
	var raw, question string
	err := db.QueryRowContext(ctx, `SELECT p.conditions_json,a.text FROM pending_meal p
 JOIN conversation c ON c.id=p.conversation_id JOIN conversation_turn t ON t.request_id=p.request_id AND t.conversation_id=c.id
 JOIN message a ON a.request_id=t.request_id AND a.role='assistant'
 WHERE c.user_id=? AND c.id=? AND t.status='completed'`, owner, id).Scan(&raw, &question)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var p PendingMeal
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, err
	}
	p.Question = question
	return &p, nil
}

type DialogTurn struct {
	RequestID        string `json:"request_id"`
	User             string `json:"user"`
	Reply            string `json:"reply"`
	Kind             string `json:"kind"`
	CreatedAt        string `json:"-"`
	CompleteUserText bool   `json:"-"`
	HasSources       bool   `json:"-"`
}

func RecentDialog(ctx context.Context, db *sql.DB, owner, id string, limit int) ([]DialogTurn, error) {
	rows, err := db.QueryContext(ctx, `SELECT t.request_id,substr(u.text,1,400),substr(a.text,1,400),json_extract(t.result_json,'$.kind'),u.created_at,length(u.text)<=400,coalesce(json_array_length(t.result_json,'$.sources'),0)>0
 FROM conversation c JOIN conversation_turn t ON t.conversation_id=c.id
 JOIN message u ON u.request_id=t.request_id AND u.role='user'
 JOIN message a ON a.request_id=t.request_id AND a.role='assistant'
 WHERE c.user_id=? AND c.id=? AND t.status='completed' ORDER BY a.seq DESC LIMIT ?`, owner, id, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var turns []DialogTurn
	for rows.Next() {
		var t DialogTurn
		if err := rows.Scan(&t.RequestID, &t.User, &t.Reply, &t.Kind, &t.CreatedAt, &t.CompleteUserText, &t.HasSources); err != nil {
			return nil, err
		}
		turns = append(turns, t)
	}
	slices.Reverse(turns)
	return turns, rows.Err()
}
