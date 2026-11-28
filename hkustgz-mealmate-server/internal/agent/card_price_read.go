package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/big"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

type priceReceipt struct {
	Status   string
	Reason   string
	PriceFen *int64
	Currency string

	RestaurantID   string
	FoodID         string
	VariantID      string
	RestaurantName string
	FoodName       string
	VariantName    *string
	Sources        []json.RawMessage
	SourceIDs      []string
	ReadAt         time.Time

	ReferenceSQL   bool
	MenuSQL        bool
	ReferenceOK    bool
	OwnershipOK    bool
	EntityOK       bool
	MenuNavigation bool
}

func (receipt priceReceipt) withStatus(status, reason string) priceReceipt {
	receipt.Status, receipt.Reason = status, reason
	return receipt
}

func (receipt priceReceipt) readError(ctx context.Context, reason string, err error) (priceReceipt, error) {
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		reason = "deadline_exceeded"
	case errors.Is(err, context.Canceled):
		reason = "context_canceled"
	}
	return receipt.withStatus("execution_error", reason), err
}

// Read the authorized snapshot, venue relationship and exact variant in one
// read transaction. Model arguments are never an authority for these IDs.
func readCardPrice(ctx context.Context, db *sql.DB, in Request, ref conversation.CardRef) (priceReceipt, error) {
	var receipt priceReceipt
	if err := ctx.Err(); err != nil {
		return receipt.readError(ctx, "database_read_failed", err)
	}
	if ref.MessageID == "" || ref.RestaurantID == "" || ref.FoodID == "" || ref.VariantID == "" {
		return receipt.withStatus("invalid_reference", "reference_fields_required"), nil
	}
	if in.CardRef == nil || *in.CardRef != ref || in.RequestID == "" || in.UserID == "" || in.ConversationID == "" {
		return receipt.withStatus("invalid_reference", "unbound_reference"), nil
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return receipt.readError(ctx, "database_read_failed", err)
	}
	defer tx.Rollback()

	receipt.ReferenceSQL = true
	var stored []byte
	err = tx.QueryRowContext(ctx, `SELECT r.reference_json
		FROM turn_card_reference r
		JOIN conversation_turn t ON t.request_id=r.request_id
		JOIN conversation c ON c.id=t.conversation_id
		WHERE t.request_id=? AND c.id=? AND c.user_id=? AND t.status='pending'`, in.RequestID, in.ConversationID, in.UserID).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return receipt.withStatus("invalid_reference", "admitted_reference_not_visible"), nil
	}
	if err != nil {
		return receipt.readError(ctx, "database_read_failed", err)
	}
	var bound conversation.CardRef
	if err := json.Unmarshal(stored, &bound); err != nil {
		return receipt.readError(ctx, "invalid_stored_reference", err)
	}
	if bound != ref {
		return receipt.withStatus("invalid_reference", "admitted_reference_mismatch"), nil
	}

	raw, err := ref.Source(ctx, tx, in.UserID, in.ConversationID)
	if errors.Is(err, sql.ErrNoRows) {
		return receipt.withStatus("invalid_reference", "source_not_visible"), nil
	}
	if err != nil {
		return receipt.readError(ctx, "database_read_failed", err)
	}
	receipt.OwnershipOK = true
	displayed, menuNavigation, err := cardPriceSource(raw, ref)
	if err != nil {
		return receipt.readError(ctx, "invalid_source_snapshot", err)
	}
	if !displayed && !menuNavigation {
		return receipt.withStatus("invalid_reference", "card_not_displayed"), nil
	}
	receipt.ReferenceOK, receipt.MenuNavigation = true, menuNavigation
	receipt.RestaurantID, receipt.FoodID, receipt.VariantID = ref.RestaurantID, ref.FoodID, ref.VariantID
	receipt.Currency = "CNY"
	return readScopedMenuPrice(ctx, tx, receipt)
}

func cardPriceSource(raw []byte, ref conversation.CardRef) (displayed, menuNavigation bool, err error) {
	type foodRef struct {
		RestaurantID string `json:"restaurant_id"`
		FoodID       string `json:"food_id"`
		VariantID    string `json:"variant_id"`
	}
	var snap struct {
		Restaurants []struct {
			RestaurantID string    `json:"restaurant_id"`
			Preview      []foodRef `json:"preview"`
		} `json:"restaurant_cards"`
		Cards        []foodRef `json:"cards"`
		Alternatives []foodRef `json:"alternatives"`
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return false, false, err
	}
	exact := foodRef{ref.RestaurantID, ref.FoodID, ref.VariantID}
	conflictingDisplay := false
	for _, cards := range [][]foodRef{snap.Cards, snap.Alternatives} {
		for _, c := range cards {
			if c == exact {
				return true, false, nil
			}
			conflictingDisplay = conflictingDisplay || c.FoodID == ref.FoodID
		}
	}
	venuePresent := false
	for _, venue := range snap.Restaurants {
		sameVenue := venue.RestaurantID == ref.RestaurantID
		venuePresent = venuePresent || sameVenue
		for _, c := range venue.Preview {
			if c.FoodID != ref.FoodID {
				continue
			}
			if !sameVenue || c.RestaurantID != ref.RestaurantID {
				conflictingDisplay = true
				continue
			}
			if c == exact {
				return true, false, nil
			}
		}
	}
	// Existing restaurant cards authorize navigation to the full menu at
	// admission time, including variants not shown in a valid preview.
	return false, venuePresent && !conflictingDisplay, nil
}

func readScopedMenuPrice(ctx context.Context, tx *sql.Tx, receipt priceReceipt) (priceReceipt, error) {
	receipt.MenuSQL, receipt.ReadAt = true, time.Now().UTC()
	var venueID, foodName, venueSources, foodSources string
	var venueName sql.NullString
	var venueActive, foodActive, reviewHold bool
	// Resolve a changed venue without selecting variant JSON or price. Only
	// the original venue can contribute any restaurant metadata.
	err := tx.QueryRowContext(ctx, `SELECT f.restaurant_id,
			CASE WHEN r.id IS NULL THEN '' ELSE f.name END,f.active,f.review_hold,
			r.name,coalesce(r.active,0),coalesce(r.sources_json,'[]'),
			CASE WHEN r.id IS NULL THEN '[]' ELSE f.sources_json END
		FROM food f LEFT JOIN restaurant r ON r.id=f.restaurant_id AND r.id=?
		WHERE f.id=?`, receipt.RestaurantID, receipt.FoodID).
		Scan(&venueID, &foodName, &foodActive, &reviewHold, &venueName, &venueActive, &venueSources, &foodSources)
	if errors.Is(err, sql.ErrNoRows) {
		return receipt.withStatus("unavailable", "food_missing"), nil
	}
	if err != nil {
		return receipt.readError(ctx, "database_read_failed", err)
	}
	if venueID != receipt.RestaurantID {
		return receipt.withStatus("reference_mismatch", "restaurant_changed"), nil
	}
	if !venueName.Valid {
		return receipt.readError(ctx, "database_read_failed", errors.New("card price restaurant missing"))
	}
	receipt.RestaurantName, receipt.FoodName = venueName.String, foodName

	var venueEvidence, foodEvidence []json.RawMessage
	if err := json.Unmarshal([]byte(venueSources), &venueEvidence); err != nil {
		return receipt.readError(ctx, "invalid_menu_sources", err)
	}
	if err := json.Unmarshal([]byte(foodSources), &foodEvidence); err != nil {
		return receipt.readError(ctx, "invalid_menu_sources", err)
	}
	variant, unique, err := readCardPriceVariant(ctx, tx, receipt.RestaurantID, receipt.FoodID, receipt.VariantID, venueActive && foodActive && !reviewHold)
	if err != nil {
		return receipt.readError(ctx, "database_read_failed", err)
	}
	receipt.EntityOK = unique
	var collected answer
	ids, err := collected.addSources(map[string]bool{}, venueEvidence, foodEvidence, variant.Sources)
	if err != nil {
		return receipt.readError(ctx, "invalid_menu_sources", err)
	}
	receipt.SourceIDs, receipt.Sources = ids, collected.Sources
	switch {
	case !venueActive:
		return receipt.withStatus("unavailable", "restaurant_inactive"), nil
	case !foodActive:
		return receipt.withStatus("unavailable", "food_inactive"), nil
	case reviewHold:
		return receipt.withStatus("unavailable", "review_hold"), nil
	case !unique || !variant.Active:
		return receipt.withStatus("unavailable", "variant_unavailable"), nil
	}
	if variant.Name != nil && *variant.Name != "份" {
		receipt.VariantName = variant.Name
	}
	if err := ctx.Err(); err != nil {
		return receipt.readError(ctx, "database_read_failed", err)
	}
	if len(variant.Price) == 0 || string(variant.Price) == "null" {
		return receipt.withStatus("price_unknown", ""), nil
	}
	// Parse the stored JSON number directly so conversion to float64 cannot
	// round away a cent before the integer receipt is produced.
	amount, ok := new(big.Rat).SetString(string(variant.Price))
	if !ok || amount.Sign() < 0 {
		return receipt.readError(ctx, "invalid_menu_price", errors.New("invalid stored yuan amount"))
	}
	amount.Mul(amount, big.NewRat(100, 1))
	if !amount.IsInt() || !amount.Num().IsInt64() {
		return receipt.readError(ctx, "invalid_menu_price", errors.New("stored yuan amount cannot be represented as integer fen"))
	}
	fen := amount.Num().Int64()
	receipt.PriceFen = &fen
	return receipt.withStatus("priced", ""), nil
}

type cardPriceVariant struct {
	Name    *string           `json:"name"`
	Active  bool              `json:"active"`
	Price   json.RawMessage   `json:"price_yuan"`
	Sources []json.RawMessage `json:"sources"`
}

func readCardPriceVariant(ctx context.Context, tx *sql.Tx, restaurant, food, variant string, readable bool) (cardPriceVariant, bool, error) {
	if !readable {
		return cardPriceVariant{}, false, nil
	}
	var raw []byte
	var count int
	err := tx.QueryRowContext(ctx, `SELECT v.value,count(*) OVER ()
		FROM food f, json_each(f.variants_json) v
		WHERE f.restaurant_id=? AND f.id=? AND json_extract(v.value,'$.variant_id')=?`,
		restaurant, food, variant).Scan(&raw, &count)
	if errors.Is(err, sql.ErrNoRows) || err == nil && count != 1 {
		return cardPriceVariant{}, false, nil
	}
	if err != nil {
		return cardPriceVariant{}, false, err
	}
	var item cardPriceVariant
	if err := json.Unmarshal(raw, &item); err != nil {
		return cardPriceVariant{}, false, err
	}
	return item, true, nil
}
