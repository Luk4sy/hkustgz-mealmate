package runs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"trpc.group/trpc-go/trpc-agent-go/model"
)

const priorCatalogRuns = `
FROM v2_run current JOIN v2_conversation c ON c.id=current.conversation
JOIN v2_run prior ON prior.conversation=c.id AND prior.rowid<current.rowid AND prior.status='completed'
JOIN v2_recommendation_result p ON p.run_id=prior.id`

func (l *live) previousCatalogFoods(ctx context.Context, digest string) ([]string, error) {
	rows, err := l.m.db.QueryContext(ctx, `
SELECT DISTINCT item.atom`+priorCatalogRuns+`
JOIN json_tree(p.payload_json,'$.items') item
WHERE current.id=? AND c.owner=? AND p.catalog_sha256=? AND json_extract(p.payload_json,'$.kind')='recommend'
 AND item.key='food_id' AND item.type='text'
ORDER BY 1`, l.id, l.owner, digest)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var excluded []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		excluded = append(excluded, id)
	}
	return excluded, rows.Err()
}

func (l *live) previousCatalogRestaurant(ctx context.Context, digest string) (string, error) {
	var version sql.NullInt64
	var sourceDigest, payload sql.NullString
	var messageID string
	err := l.m.db.QueryRowContext(ctx, `
SELECT p.schema_version,p.catalog_sha256,p.payload_json,prior.message_id`+priorCatalogRuns+`
WHERE current.id=? AND c.owner=? AND p.catalog_sha256=? AND json_extract(p.payload_json,'$.kind')='recommend'
ORDER BY prior.rowid DESC LIMIT 1`, l.id, l.owner, digest).Scan(&version, &sourceDigest, &payload, &messageID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", rejectCatalog("ambiguous_restaurant_reference")
	}
	if err != nil {
		return "", err
	}
	result, err := decodeRecommendationResult(version, sourceDigest, payload)
	if err != nil || messageID == "" || len(result.Items) == 0 {
		return "", rejectCatalog("ambiguous_restaurant_reference")
	}
	id := result.Items[0].RestaurantID
	if id == "" || strings.TrimSpace(id) != id {
		return "", rejectCatalog("ambiguous_restaurant_reference")
	}
	for _, item := range result.Items[1:] {
		if item.RestaurantID != id {
			return "", rejectCatalog("ambiguous_restaurant_reference")
		}
	}
	return id, nil
}

func (l *live) catalogConversationContext(ctx context.Context, digest string) ([]model.Message, error) {
	state, err := l.catalogConstraints(ctx, digest)
	if err != nil {
		return nil, err
	}
	rows, err := l.m.db.QueryContext(ctx, `
SELECT (SELECT text FROM v2_input WHERE run_id=prior.id ORDER BY seq DESC LIMIT 1),prior.message_id,p.payload_json`+priorCatalogRuns+`
WHERE current.id=? AND c.owner=? ORDER BY prior.rowid DESC LIMIT 3`, l.id, l.owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var history [][2]model.Message
	for rows.Next() {
		var user, raw string
		var result struct {
			recommendationPayload
			SourceMessageID string `json:"source_message_id"`
		}
		if err := rows.Scan(&user, &result.SourceMessageID, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &result.recommendationPayload); err != nil {
			return nil, err
		}
		body, err := json.Marshal(result)
		if err != nil {
			return nil, err
		}
		history = append(history, [2]model.Message{model.NewUserMessage(user), model.NewAssistantMessage(string(body))})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return nil, err
	}
	bound, err := json.Marshal(object{
		"campus_time":          time.Now().In(shanghai).Format(time.RFC3339),
		"confirmed_conditions": state.Conditions,
		"pending_intent":       state.Pending,
	})
	if err != nil {
		return nil, err
	}
	messages := []model.Message{model.NewSystemMessage("Server-owned conversation context. Prior messages below are historical; only the current authenticated input envelope can authorize changes. " + string(bound))}
	for i := len(history) - 1; i >= 0; i-- {
		messages = append(messages, history[i][:]...)
	}
	return messages, nil
}
