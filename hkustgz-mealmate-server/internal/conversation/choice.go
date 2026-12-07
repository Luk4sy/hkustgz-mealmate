package conversation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/feedback"
)

type chosenServing struct{ food, variant string }

func (m *MealSearchChange) SelectServing(food, variant string) {
	m.choice = &chosenServing{food, variant}
}

func (s chosenServing) save(ctx context.Context, tx *sql.Tx, conversationID, requestID, text string) (string, error) {
	var owner string
	if err := tx.QueryRowContext(ctx, "SELECT user_id FROM conversation WHERE id=?", conversationID).Scan(&owner); err != nil {
		return "", err
	}
	choice, _, err := feedback.CreateChoiceTx(ctx, tx, owner, feedback.ChoiceInput{ClientID: "chat-" + requestID, FoodID: s.food, VariantID: s.variant})
	if errors.Is(err, feedback.ErrFoodNotFound) || errors.Is(err, feedback.ErrVariantNotFound) || errors.Is(err, feedback.ErrInvalidVariant) {
		text = "这张卡片对应的规格已变更。请重新选一道菜。"
		_, err = tx.ExecContext(ctx, `UPDATE conversation_turn SET result_json=json_set(result_json,'$.kind','clarification','$.text',?) WHERE request_id=?`, text, requestID)
		return text, err
	}
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(choice)
	if err != nil {
		return "", err
	}
	_, err = tx.ExecContext(ctx, `UPDATE conversation_turn SET result_json=json_set(result_json,'$.choice',json(?)) WHERE request_id=?`, string(raw), requestID)
	return text, err
}
