package conversation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

var ErrCardReference = errors.New("invalid card reference")

type CardRef struct {
	MessageID    string `json:"message_id"`
	RestaurantID string `json:"restaurant_id"`
	FoodID       string `json:"food_id,omitempty"`
	VariantID    string `json:"variant_id,omitempty"`
}

func (r CardRef) validShape() bool {
	return r.MessageID != "" && r.RestaurantID != "" && (r.FoodID != "" || r.VariantID == "")
}

func (r CardRef) validate(ctx context.Context, tx *sql.Tx, owner, id string) error {
	if !r.validShape() {
		return ErrCardReference
	}
	raw, err := r.Source(ctx, tx, owner, id)
	if err != nil {
		return err
	}
	var snap struct {
		Restaurants  []CardRef `json:"restaurant_cards"`
		Cards        []CardRef `json:"cards"`
		Alternatives []CardRef `json:"alternatives"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return err
	}
	for _, c := range append(snap.Cards, snap.Alternatives...) {
		if c.RestaurantID == r.RestaurantID && c.FoodID == r.FoodID && (r.VariantID == "" || c.VariantID == r.VariantID) {
			return nil
		}
	}
	for _, c := range snap.Restaurants {
		if c.RestaurantID != r.RestaurantID {
			continue
		}
		if r.FoodID == "" {
			return nil
		}
		var valid bool
		err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM food f JOIN restaurant r ON r.id=f.restaurant_id WHERE f.id=? AND r.id=? AND f.active=1 AND r.active=1 AND (?='' OR EXISTS(SELECT 1 FROM json_each(f.variants_json) v WHERE json_extract(v.value,'$.variant_id')=? AND json_extract(v.value,'$.active')=1)))`, r.FoodID, r.RestaurantID, r.VariantID, r.VariantID).Scan(&valid)
		if err != nil {
			return err
		}
		if valid {
			return nil
		}
	}
	return ErrCardReference
}

// Source returns the exact completed assistant message that authorized this reference.
func (r CardRef) Source(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, owner, id string) (json.RawMessage, error) {
	var raw []byte
	if err := db.QueryRowContext(ctx, `SELECT t.result_json FROM conversation c JOIN conversation_turn t ON t.conversation_id=c.id JOIN message m ON m.request_id=t.request_id WHERE c.user_id=? AND c.id=? AND m.id=? AND m.role='assistant' AND t.status='completed'`, owner, id, r.MessageID).Scan(&raw); err != nil {
		return nil, err
	}
	return raw, nil
}
