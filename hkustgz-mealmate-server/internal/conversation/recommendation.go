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
