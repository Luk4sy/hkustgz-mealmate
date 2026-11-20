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

const demoText = "测试回复：你的消息已保存。"
const demoResult = `{"kind":"answer","text":"` + demoText + `","cards":[],"alternatives":[],"partial":false,"warnings":[],"sources":[]}`

// SubmitDemo commits the fixed reply before emitting events. It never calls a model.
func SubmitDemo(ctx context.Context, db *sql.DB, owner, id, client, text string) (Turn, bool, error) {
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
		if original != text {
			return Turn{}, false, ErrConflict
		}
		return prior, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Turn{}, false, err
	}
	var pending bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM conversation_turn WHERE conversation_id=? AND status='pending')", id).Scan(&pending); err != nil {
		return Turn{}, false, err
	}
	if pending {
		return Turn{}, false, ErrBusy
	}
	t := Turn{ClientID: client, RequestID: rand.Text(), UserMessage: rand.Text(), AssistantMessage: rand.Text(), Status: "completed", Result: json.RawMessage(demoResult)}
	stamp := time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z")
	if _, err = tx.ExecContext(ctx, "INSERT INTO conversation_turn(request_id,conversation_id,client_message_id,status,result_json) VALUES(?,?,?,'completed',?)", t.RequestID, id, client, demoResult); err != nil {
		return Turn{}, false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO message(id,request_id,role,text,created_at) VALUES(?,?,'user',?,?),(?,?,'assistant',?,?)`, t.UserMessage, t.RequestID, text, stamp, t.AssistantMessage, t.RequestID, demoText, stamp); err != nil {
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
 coalesce(t.result_json,'null'),coalesce(t.error_json,'null')
 FROM message m JOIN conversation_turn t ON t.request_id=m.request_id JOIN conversation c ON c.id=t.conversation_id
 WHERE c.user_id=? AND c.id=? AND m.seq>? ORDER BY m.seq LIMIT ?`, owner, id, seq, limit+1)
	if err != nil {
		return HistoryPage{}, err
	}
	defer rows.Close()
	page := HistoryPage{Items: []Message{}}
	for rows.Next() {
		var m Message
		var result, failure string
		if err := rows.Scan(&m.ID, &m.Role, &m.Created, &m.Text, &m.Request, &m.Client, &m.Status, &result, &failure); err != nil {
			return HistoryPage{}, err
		}
		if m.Role == "user" {
			m.Status = "completed"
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
