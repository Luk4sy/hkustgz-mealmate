// Package conversation persists each user's conversations.
package conversation

import (
	"context"
	"crypto/rand"
	"database/sql"
	"time"
)

type Summary struct {
	ID        string `json:"conversation_id"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

type Page struct {
	Items      []Summary `json:"items"`
	NextCursor *string   `json:"next_cursor"`
}

func Create(ctx context.Context, db *sql.DB, owner string) (Summary, error) {
	// A fixed number of UTC fractional digits makes TEXT ordering chronological.
	stamp := time.Now().UTC().Format("2006-01-02T15:04:05.000000000Z")
	s := Summary{ID: rand.Text(), CreatedAt: stamp, UpdatedAt: stamp}
	_, err := db.ExecContext(ctx, "INSERT INTO conversation(id,user_id,created_at,updated_at) VALUES(?,?,?,?)", s.ID, owner, stamp, stamp)
	return s, err
}

// List returns sql.ErrNoRows for cursors outside this user's history.
func List(ctx context.Context, db *sql.DB, owner, cursor string, limit int) (Page, error) {
	query := "SELECT id,created_at,updated_at FROM conversation WHERE user_id=?"
	args := []any{owner}
	if cursor != "" {
		var created string
		if err := db.QueryRowContext(ctx, "SELECT created_at FROM conversation WHERE user_id=? AND id=?", owner, cursor).Scan(&created); err != nil {
			return Page{}, err
		}
		query += " AND (created_at,id)<(?,?)"
		args = append(args, created, cursor)
	}
	rows, err := db.QueryContext(ctx, query+" ORDER BY created_at DESC,id DESC LIMIT ?", append(args, limit+1)...)
	if err != nil {
		return Page{}, err
	}
	defer rows.Close()
	page := Page{Items: []Summary{}}
	for rows.Next() {
		var item Summary
		if err := rows.Scan(&item.ID, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return Page{}, err
		}
		page.Items = append(page.Items, item)
	}
	if err := rows.Err(); err != nil {
		return Page{}, err
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		page.NextCursor = &page.Items[limit-1].ID
	}
	return page, nil
}
