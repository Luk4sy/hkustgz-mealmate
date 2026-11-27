package conversation

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrConflict = errors.New("client message id reused with different text")
	ErrBusy     = errors.New("conversation has a pending turn")
	ErrCursor   = errors.New("invalid message cursor")
)

type Turn struct {
	ClientID         string          `json:"client_message_id"`
	RequestID        string          `json:"request_id"`
	UserMessage      string          `json:"user_message_id"`
	AssistantMessage string          `json:"assistant_message_id"`
	Status           string          `json:"status"`
	Result           json.RawMessage `json:"result"`
	Error            json.RawMessage `json:"error"`
}

type reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func findTurn(ctx context.Context, db reader, owner, id, client string) (Turn, string, error) {
	var t Turn
	var text, result, failure string
	err := db.QueryRowContext(ctx, `SELECT t.client_message_id,t.request_id,u.id,a.id,t.status,
 coalesce(t.result_json,'null'),coalesce(t.error_json,'null'),u.text
 FROM conversation c JOIN conversation_turn t ON t.conversation_id=c.id
 JOIN message u ON u.request_id=t.request_id AND u.role='user'
 JOIN message a ON a.request_id=t.request_id AND a.role='assistant'
 WHERE c.user_id=? AND c.id=? AND t.client_message_id=?`, owner, id, client).Scan(
		&t.ClientID, &t.RequestID, &t.UserMessage, &t.AssistantMessage, &t.Status, &result, &failure, &text)
	t.Result = json.RawMessage(result)
	t.Error = json.RawMessage(failure)
	return t, text, err
}

func LookupTurn(ctx context.Context, db *sql.DB, owner, id, client string) (Turn, error) {
	t, _, err := findTurn(ctx, db, owner, id, client)
	return t, err
}

// Accept reserves a pending turn and both message IDs before executing it.
func Accept(ctx context.Context, db *sql.DB, owner, id, client, text string) (Turn, bool, error) {
	return AcceptWithCard(ctx, db, owner, id, client, text, nil)
}

func AcceptWithCard(ctx context.Context, db *sql.DB, owner, id, client, text string, ref *CardRef) (Turn, bool, error) {
	encoded, err := json.Marshal(ref)
	if err != nil {
		return Turn{}, false, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Turn{}, false, err
	}
	defer tx.Rollback()
	// Acquire SQLite's write lock before checking for duplicates, including concurrent retries.
	res, err := tx.ExecContext(ctx, "UPDATE conversation SET updated_at=updated_at WHERE id=? AND user_id=?", id, owner)
	if err != nil {
		return Turn{}, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Turn{}, false, err
	}
	if n == 0 {
		return Turn{}, false, sql.ErrNoRows
	}
	prior, original, err := findTurn(ctx, tx, owner, id, client)
	if err == nil {
		var previous string
		if err := tx.QueryRowContext(ctx, "SELECT coalesce((SELECT reference_json FROM turn_card_reference WHERE request_id=?),'null')", prior.RequestID).Scan(&previous); err != nil {
			return Turn{}, false, err
		}
		if original != text || previous != string(encoded) {
			return Turn{}, false, ErrConflict
		}
		return prior, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Turn{}, false, err
	}
	if ref != nil {
		if err := ref.validate(ctx, tx, owner, id); err != nil {
			return Turn{}, false, err
		}
	}
	var pending bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM conversation_turn WHERE conversation_id=? AND status='pending')", id).Scan(&pending); err != nil {
		return Turn{}, false, err
	}
	if pending {
		return Turn{}, false, ErrBusy
	}
	t := Turn{ClientID: client, RequestID: rand.Text(), UserMessage: rand.Text(), AssistantMessage: rand.Text(), Status: "pending"}
	stamp := time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z")
	if _, err = tx.ExecContext(ctx, "INSERT INTO conversation_turn(request_id,conversation_id,client_message_id,status) VALUES(?,?,?,'pending')", t.RequestID, id, client); err != nil {
		return Turn{}, false, err
	}
	if ref != nil {
		if _, err = tx.ExecContext(ctx, "INSERT INTO turn_card_reference(request_id,reference_json) VALUES(?,?)", t.RequestID, string(encoded)); err != nil {
			return Turn{}, false, err
		}
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO message(id,request_id,role,text,created_at) VALUES(?,?,'user',?,?),(?,?,'assistant',?,?)`, t.UserMessage, t.RequestID, text, stamp, t.AssistantMessage, t.RequestID, "", stamp); err != nil {
		return Turn{}, false, err
	}
	if _, err = tx.ExecContext(ctx, "UPDATE conversation SET updated_at=? WHERE id=?", stamp, id); err != nil {
		return Turn{}, false, err
	}
	if err = tx.Commit(); err != nil {
		return Turn{}, false, err
	}
	return t, true, nil
}

type Message struct {
	ID      string          `json:"message_id"`
	Role    string          `json:"role"`
	Created string          `json:"created_at"`
	Status  string          `json:"status"`
	Text    string          `json:"text"`
	Request string          `json:"request_id"`
	Client  string          `json:"client_message_id"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
	CardRef *CardRef        `json:"card_ref,omitempty"`
}
type HistoryPage struct {
	Items []Message `json:"items"`
	Next  *string   `json:"next_cursor"`
}

func History(ctx context.Context, db *sql.DB, owner, id, cursor string, limit int) (HistoryPage, error) {
	var exists int
	if err := db.QueryRowContext(ctx, "SELECT 1 FROM conversation WHERE user_id=? AND id=?", owner, id).Scan(&exists); err != nil {
		return HistoryPage{}, err
	}
	var seq int64
	if cursor != "" {
		err := db.QueryRowContext(ctx, `SELECT m.seq FROM message m JOIN conversation_turn t ON t.request_id=m.request_id WHERE t.conversation_id=? AND m.id=?`, id, cursor).Scan(&seq)
		if errors.Is(err, sql.ErrNoRows) {
			return HistoryPage{}, ErrCursor
		}
		if err != nil {
			return HistoryPage{}, err
		}
	}
	rows, err := db.QueryContext(ctx, `SELECT m.id,m.role,m.created_at,m.text,m.request_id,t.client_message_id,t.status,
 coalesce(t.result_json,'null'),coalesce(t.error_json,'null'),ref.reference_json
 FROM message m JOIN conversation_turn t ON t.request_id=m.request_id JOIN conversation c ON c.id=t.conversation_id
 LEFT JOIN turn_card_reference ref ON ref.request_id=m.request_id AND m.role='user'
 WHERE c.user_id=? AND c.id=? AND m.seq>? ORDER BY m.seq LIMIT ?`, owner, id, seq, limit+1)
	if err != nil {
		return HistoryPage{}, err
	}
	defer rows.Close()
	page := HistoryPage{Items: []Message{}}
	for rows.Next() {
		var m Message
		var result, failure string
		var reference sql.NullString
		if err := rows.Scan(&m.ID, &m.Role, &m.Created, &m.Text, &m.Request, &m.Client, &m.Status, &result, &failure, &reference); err != nil {
			return HistoryPage{}, err
		}
		if m.Role == "user" {
			m.Status = "completed"
			if reference.Valid {
				var ref CardRef
				if err := json.Unmarshal([]byte(reference.String), &ref); err != nil {
					return HistoryPage{}, err
				}
				if !ref.validShape() {
					return HistoryPage{}, errors.New("invalid stored card reference")
				}
				m.CardRef = &ref
			}
		} else {
			m.Result = json.RawMessage(result)
			m.Error = json.RawMessage(failure)
		}
		page.Items = append(page.Items, m)
	}
	if err := rows.Err(); err != nil {
		return HistoryPage{}, err
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		page.Next = &page.Items[limit-1].ID
	}
	return page, nil
}
