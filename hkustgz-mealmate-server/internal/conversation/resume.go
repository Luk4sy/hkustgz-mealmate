package conversation

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// PreviousMeal finds the last completed meal search outside the current chat.
// An unfinished adjustment on that meal blocks reuse of its older conditions.
func PreviousMeal(ctx context.Context, db *sql.DB, owner, current string) (*MealSearch, string, error) {
	var id, raw string
	var pending bool
	err := db.QueryRowContext(ctx, `SELECT c.id,s.state_json,p.conversation_id IS NOT NULL
        FROM conversation c JOIN meal_search s ON s.conversation_id=c.id
        JOIN conversation_turn t ON t.conversation_id=c.id
        JOIN message m ON m.request_id=t.request_id AND m.role='assistant'
        LEFT JOIN pending_meal p ON p.conversation_id=c.id
        WHERE c.user_id=? AND c.id<>? AND t.status='completed'
          AND json_extract(t.result_json,'$.kind') IN ('recommendation','no_results')
        ORDER BY m.seq DESC LIMIT 1`, owner, current).Scan(&id, &raw, &pending)
	if errors.Is(err, sql.ErrNoRows) || err == nil && pending {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	var s MealSearch
	if err := json.Unmarshal([]byte(raw), &s); err != nil {
		return nil, "", err
	}
	if s.At.IsZero() || s.Seen == nil {
		return nil, "", errors.New("incomplete previous meal")
	}
	return &s, fmt.Sprintf("%x", sha256.Sum256([]byte(id+"\x00"+raw))), nil
}

// LastResumeOffer consults the latest finished turn, including failures.
// A skipped or failed intervening request cannot revive an earlier offer.
func LastResumeOffer(ctx context.Context, db *sql.DB, owner, current string) (string, error) {
	var tag string
	err := db.QueryRowContext(ctx, `SELECT coalesce(json_extract(t.result_json,'$.resume_offer'),'')
      FROM conversation c JOIN conversation_turn t ON t.conversation_id=c.id
      JOIN message m ON m.request_id=t.request_id AND m.role='user'
      WHERE c.user_id=? AND c.id=? AND t.status<>'pending'
      ORDER BY m.seq DESC LIMIT 1`, owner, current).Scan(&tag)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return tag, err
}
