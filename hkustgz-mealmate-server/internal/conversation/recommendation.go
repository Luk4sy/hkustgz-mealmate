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
	var snapshot string
	err := db.QueryRowContext(ctx, `SELECT t.result_json
 FROM conversation c
 JOIN conversation_turn t ON t.conversation_id=c.id
 JOIN message m ON m.request_id=t.request_id AND m.role='assistant'
 WHERE c.user_id=? AND c.id=? AND t.status='completed'
   AND json_extract(t.result_json,'$.kind')='recommendation'
 ORDER BY m.seq DESC LIMIT 1`, owner, conversationID).Scan(&snapshot)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return json.RawMessage(snapshot), nil
}

// LatestDisplayedMenu returns the latest visible set of cards for a deictic
// comparison. A later factual text reply does not replace the displayed set.
func LatestDisplayedMenu(ctx context.Context, db *sql.DB, owner, id string) (json.RawMessage, error) {
	_, raw, err := LatestDisplayedMenuSource(ctx, db, owner, id)
	return raw, err
}

// LatestDisplayedMenuSource includes the message ID so historical evidence can
// be reread by its exact authorized source at finalization.
func LatestDisplayedMenuSource(ctx context.Context, db reader, owner, id string) (string, json.RawMessage, error) {
	var messageID string
	var raw string
	err := db.QueryRowContext(ctx, `SELECT m.id,t.result_json FROM conversation c JOIN conversation_turn t ON t.conversation_id=c.id JOIN message m ON m.request_id=t.request_id AND m.role='assistant'
 WHERE c.user_id=? AND c.id=? AND t.status='completed' AND (json_array_length(t.result_json,'$.cards')>0 OR json_array_length(t.result_json,'$.restaurant_cards')>0 OR json_array_length(t.result_json,'$.alternatives')>0) ORDER BY m.seq DESC LIMIT 1`, owner, id).Scan(&messageID, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil, nil
	}
	return messageID, json.RawMessage(raw), err
}
