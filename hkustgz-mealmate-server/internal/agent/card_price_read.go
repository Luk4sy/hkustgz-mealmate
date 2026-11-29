package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math/big"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

type cardPriceMode string

const (
	priceExact      cardPriceMode = "original_variant"
	priceAll        cardPriceMode = "all_variants"
	priceNavigation cardPriceMode = "restaurant_menu"
	priceSnapshot   cardPriceMode = "historical_snapshot"
	priceAddon      cardPriceMode = "addon_total"
)

type priceReceipt struct {
	Status   string
	Reason   string
	PriceFen *int64
	AddonFen *int64
	Variants []scopedVariantPrice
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

type scopedVariantPrice struct {
	Name     *string
	PriceFen *int64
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
	if ref.MessageID == "" || ref.RestaurantID == "" || ref.FoodID == "" ||
		ref.VariantID == "" && in.priceMode != priceAll && in.priceMode != priceNavigation && in.priceMode != priceSnapshot {
		return receipt.withStatus("invalid_reference", "reference_fields_required"), nil
	}
	if in.CardRef != nil && *in.CardRef != ref || in.RequestID == "" || in.UserID == "" || in.ConversationID == "" {
		return receipt.withStatus("invalid_reference", "unbound_reference"), nil
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return receipt.readError(ctx, "database_read_failed", err)
	}
	defer tx.Rollback()

	receipt.ReferenceSQL = true
	var stored []byte
	err = tx.QueryRowContext(ctx, `SELECT coalesce(r.reference_json,'null')
		FROM conversation_turn t
		LEFT JOIN turn_card_reference r ON r.request_id=t.request_id
		JOIN conversation c ON c.id=t.conversation_id
		WHERE t.request_id=? AND c.id=? AND c.user_id=? AND t.status='pending'`, in.RequestID, in.ConversationID, in.UserID).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return receipt.withStatus("invalid_reference", "admitted_reference_not_visible"), nil
	}
	if err != nil {
		return receipt.readError(ctx, "database_read_failed", err)
	}
	var bound *conversation.CardRef
	if err := json.Unmarshal(stored, &bound); err != nil {
		return receipt.readError(ctx, "invalid_stored_reference", err)
	}
	if (bound == nil) != (in.CardRef == nil) || bound != nil && *bound != ref {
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
	// Only an explicitly admitted click may use restaurant-menu navigation.
	// A derived reference must be present in the authorized source itself.
	if in.CardRef == nil {
		menuNavigation = false
	}
	if !displayed && !menuNavigation || in.priceMode == priceNavigation && !menuNavigation {
		return receipt.withStatus("invalid_reference", "card_not_displayed"), nil
	}
	receipt.ReferenceOK, receipt.MenuNavigation = true, menuNavigation
	receipt.RestaurantID, receipt.FoodID, receipt.VariantID = ref.RestaurantID, ref.FoodID, ref.VariantID
	receipt.Currency = "CNY"
	if in.priceMode == priceSnapshot {
		return readSnapshotPrice(ctx, raw, ref, receipt)
	}
	return readScopedMenuPrice(ctx, tx, receipt, in.priceMode)
}

func readSnapshotPrice(ctx context.Context, raw []byte, ref conversation.CardRef, r priceReceipt) (priceReceipt, error) {
	var snap answer
	if err := json.Unmarshal(raw, &snap); err != nil {
		return r.readError(ctx, "invalid_source_snapshot", err)
	}
	groups := [][]card{snap.Cards, snap.Alternatives}
	for _, venue := range snap.Restaurants {
		groups = append(groups, venue.Preview)
	}
	var matches []card
	for _, group := range groups {
		for _, item := range group {
			if item.RestaurantID == ref.RestaurantID && item.FoodID == ref.FoodID &&
				(ref.VariantID == "" || item.VariantID == ref.VariantID) {
				matches = append(matches, item)
			}
		}
	}
	if len(matches) != 1 {
		return r.withStatus("invalid_reference", "card_not_unique"), nil
	}
	item := matches[0]
	r.ReadAt, r.EntityOK, r.VariantID = time.Now().UTC(), true, item.VariantID
	r.SourceIDs = item.SourceIDs
	if item.Price == nil {
		return r.withStatus("price_unknown", ""), nil
	}
	fen, err := menu.PriceFen(*item.Price)
	if err != nil {
		return r.readError(ctx, "invalid_snapshot_price", err)
	}
	r.PriceFen = &fen
	return r.withStatus("priced", ""), nil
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
			if c == exact || exact.VariantID == "" && c.RestaurantID == exact.RestaurantID && c.FoodID == exact.FoodID {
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

func readScopedMenuPrice(ctx context.Context, tx *sql.Tx, receipt priceReceipt, mode cardPriceMode) (priceReceipt, error) {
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
	if (mode == priceAll || mode == priceNavigation) && venueActive && foodActive && !reviewHold {
		return readScopedVariants(ctx, tx, receipt, mode, venueEvidence, foodEvidence)
	}
	variant, unique, err := readCardPriceVariant(ctx, tx, receipt.RestaurantID, receipt.FoodID, receipt.VariantID, venueActive && foodActive && !reviewHold)
	if err != nil {
		return receipt.readError(ctx, "database_read_failed", err)
	}
	receipt.EntityOK = unique
	var collected answer
	seen := map[string]bool{}
	ids, err := collected.addSources(seen, venueEvidence, foodEvidence, variant.Sources)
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
	fen, err := cardPriceFen(variant.Price)
	if err != nil {
		return receipt.readError(ctx, "invalid_menu_price", err)
	}
	receipt.PriceFen = &fen
	if mode == priceAddon {
		var egg *menu.Addon
		for i := range variant.Addons {
			if variant.Addons[i].Name == "加蛋" {
				if egg != nil {
					return receipt.withStatus("addon_unavailable", "ambiguous_addon"), nil
				}
				egg = &variant.Addons[i]
			}
		}
		if egg == nil || egg.Price == nil {
			return receipt.withStatus("addon_unavailable", "addon_price_missing"), nil
		}
		extra, err := menu.PriceFen(*egg.Price)
		if err != nil {
			return receipt.readError(ctx, "invalid_menu_price", err)
		}
		extraIDs, err := collected.addSources(seen, egg.Sources)
		if err != nil {
			return receipt.readError(ctx, "invalid_menu_sources", err)
		}
		receipt.SourceIDs, receipt.Sources = append(ids, extraIDs...), collected.Sources
		receipt.AddonFen = &extra
	}
	return receipt.withStatus("priced", ""), nil
}

func cardPriceFen(raw json.RawMessage) (int64, error) {
	amount, ok := new(big.Rat).SetString(string(raw))
	if !ok || amount.Sign() < 0 {
		return 0, errors.New("invalid stored yuan amount")
	}
	amount.Mul(amount, big.NewRat(100, 1))
	if !amount.IsInt() || !amount.Num().IsInt64() {
		return 0, errors.New("stored yuan amount cannot be represented as integer fen")
	}
	return amount.Num().Int64(), nil
}

func readScopedVariants(ctx context.Context, tx *sql.Tx, r priceReceipt, mode cardPriceMode, evidence ...[]json.RawMessage) (priceReceipt, error) {
	var raw []byte
	err := tx.QueryRowContext(ctx, "SELECT variants_json FROM food WHERE restaurant_id=? AND id=?", r.RestaurantID, r.FoodID).Scan(&raw)
	if err != nil {
		return r.readError(ctx, "database_read_failed", err)
	}
	var variants []cardPriceVariant
	if err := json.Unmarshal(raw, &variants); err != nil {
		return r.readError(ctx, "invalid_menu_variants", err)
	}
	var active []cardPriceVariant
	for _, variant := range variants {
		if variant.Active {
			active = append(active, variant)
		}
	}
	if len(active) == 0 {
		return r.withStatus("unavailable", "variants_unavailable"), nil
	}
	if mode == priceNavigation && len(active) != 1 {
		return r.withStatus("variant_selection_required", "multiple_variants"), nil
	}
	for _, v := range active {
		entry := scopedVariantPrice{Name: v.Name}
		if len(v.Price) != 0 && string(v.Price) != "null" {
			fen, err := cardPriceFen(v.Price)
			if err != nil {
				return r.readError(ctx, "invalid_menu_price", err)
			}
			entry.PriceFen = &fen
		}
		r.Variants = append(r.Variants, entry)
		evidence = append(evidence, v.Sources)
	}
	var collected answer
	ids, err := collected.addSources(map[string]bool{}, evidence...)
	if err != nil {
		return r.readError(ctx, "invalid_menu_sources", err)
	}
	r.EntityOK, r.SourceIDs, r.Sources = true, ids, collected.Sources
	return r.withStatus("priced_variants", ""), nil
}

type cardPriceVariant struct {
	Name    *string           `json:"name"`
	Active  bool              `json:"active"`
	Price   json.RawMessage   `json:"price_yuan"`
	Sources []json.RawMessage `json:"sources"`
	Addons  []menu.Addon      `json:"addons"`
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
