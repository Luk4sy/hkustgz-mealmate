package conversation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// LatestRecommendation returns the last completed recommendation in display order.
// Other result kinds do not replace it. No matching snapshot returns nil.
func LatestRecommendation(ctx context.Context, db *sql.DB, owner, conversationID string) (json.RawMessage, error) {
	_, snapshot, err := LatestRecommendationSource(ctx, db, owner, conversationID)
	return snapshot, err
}

// LatestRecommendationSource includes the assistant message that owns the cards.
func LatestRecommendationSource(ctx context.Context, db *sql.DB, owner, conversationID string) (string, json.RawMessage, error) {
	var messageID, snapshot string
	err := db.QueryRowContext(ctx, `SELECT m.id,t.result_json
 FROM conversation c
 JOIN conversation_turn t ON t.conversation_id=c.id
 JOIN message m ON m.request_id=t.request_id AND m.role='assistant'
 WHERE c.user_id=? AND c.id=? AND t.status='completed'
   AND json_extract(t.result_json,'$.kind')='recommendation'
 ORDER BY m.seq DESC LIMIT 1`, owner, conversationID).Scan(&messageID, &snapshot)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, err
	}
	return messageID, json.RawMessage(snapshot), nil
}

// LatestDisplayedMenu returns the latest visible set of cards for a deictic
// comparison. A later factual text reply does not replace the displayed set.
func LatestDisplayedMenu(ctx context.Context, db *sql.DB, owner, id string) (json.RawMessage, error) {
	var raw string
	err := db.QueryRowContext(ctx, `SELECT t.result_json FROM conversation c JOIN conversation_turn t ON t.conversation_id=c.id JOIN message m ON m.request_id=t.request_id AND m.role='assistant'
 WHERE c.user_id=? AND c.id=? AND t.status='completed' AND (json_array_length(t.result_json,'$.cards')>0 OR json_array_length(t.result_json,'$.restaurant_cards')>0 OR json_array_length(t.result_json,'$.alternatives')>0) ORDER BY m.seq DESC LIMIT 1`, owner, id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return json.RawMessage(raw), err
}
