// Package catalog reads normalized V2 menu facts from SQLite.
package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

// Reader is implemented by the Catalog pool and by the Finalizer's transaction.
type Reader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type Reference struct {
	RestaurantID string `json:"restaurant_id"`
	FoodID       string `json:"food_id,omitempty"`
	VariantID    string `json:"variant_id,omitempty"`
}

func (ref Reference) Complete() bool {
	return ref.RestaurantID != "" && ref.FoodID != "" && ref.VariantID != ""
}

// Variant carries one joined specification and its parent facts. PriceFen
// preserves the difference between a missing value and a listed zero price.
type Variant struct {
	Reference
	RestaurantName                         string
	Location                               sql.NullString
	FoodName                               string
	Category, ImageURL, VariantName        sql.NullString
	Position                               int
	PriceFen                               sql.NullInt64
	PriceBasis                             sql.NullString
	RestaurantActive, FoodActive           bool
	VariantActive, ReviewHold              bool
	MealRole, ItemType                     sql.NullString
	ServingScope, ReviewStatus             string
	RestaurantSourcesJSON, FoodSourcesJSON string

	aliases, hours, closedWeekdays string
}

const variantFacts = `
SELECT r.id, f.id, v.id, r.name, r.location, f.name, f.category, f.image_url,
       v.name, v.position, v.price_fen, v.price_basis, r.active, f.active, v.active,
       f.review_hold, f.meal_role, f.item_type, f.serving_scope, f.review_status,
       r.sources_json, f.sources_json, f.aliases_json, r.hours_json, r.closed_weekdays_json
FROM restaurant r
JOIN food f ON f.restaurant_id = r.id
JOIN food_variants v ON v.food_id = f.id
`

func scanVariant(row interface{ Scan(...any) error }) (Variant, error) {
	var v Variant
	err := row.Scan(
		&v.RestaurantID, &v.FoodID, &v.VariantID, &v.RestaurantName, &v.Location, &v.FoodName, &v.Category,
		&v.ImageURL, &v.VariantName, &v.Position, &v.PriceFen, &v.PriceBasis, &v.RestaurantActive, &v.FoodActive,
		&v.VariantActive, &v.ReviewHold, &v.MealRole, &v.ItemType, &v.ServingScope, &v.ReviewStatus,
		&v.RestaurantSourcesJSON, &v.FoodSourcesJSON, &v.aliases, &v.hours, &v.closedWeekdays,
	)
	return v, err
}

// ReadVariant binds all three IDs and returns the actual row state, including
// disabled items. The Finalizer can distinguish a missing identity from one
// that exists but is no longer eligible.
func ReadVariant(ctx context.Context, db Reader, ref Reference) (Variant, error) {
	return scanVariant(db.QueryRowContext(ctx, variantFacts+
		"WHERE r.id = ? AND f.id = ? AND v.id = ?", ref.RestaurantID, ref.FoodID, ref.VariantID))
}

// Filter contains structured search conditions established by the caller.
// An unset budget or schedule leaves that condition unconstrained.
type Filter struct {
	RestaurantID, FoodID, Category, Keyword string
	MaxPriceFen                             *int64
	At                                      time.Time
	RecommendationsOnly                     bool
}

func (f Filter) Validate() error {
	if f.MaxPriceFen != nil && *f.MaxPriceFen < 0 {
		return errors.New("max price must be nonnegative integer cents")
	}
	return nil
}

type Exclusion string

var campusLocation, campusLocationErr = time.LoadLocation("Asia/Shanghai")

const (
	Unavailable       Exclusion = "unavailable"
	NotSingleMeal     Exclusion = "not_single_meal"
	ConditionMismatch Exclusion = "condition_mismatch"
	PriceUnknown      Exclusion = "price_not_listed"
	OverBudget        Exclusion = "over_budget"
	HoursUnknown      Exclusion = "hours_unknown"
	Closed            Exclusion = "closed"
	EntityMissing     Exclusion = "entity_missing"
	PriceChanged      Exclusion = "price_changed"
)

// Check applies the same eligibility rules at discovery and finalization.
// Its input contains all facts from the joined row in the caller's snapshot.
func (f Filter) Check(v Variant) (Exclusion, error) {
	if !v.RestaurantActive || !v.FoodActive || !v.VariantActive || v.ReviewHold {
		return Unavailable, nil
	}
	if f.RecommendationsOnly && (v.ReviewStatus != "confirmed" || v.MealRole.String != "main_meal" ||
		v.ItemType.String == "add_on" || v.ServingScope == "multi_person") {
		return NotSingleMeal, nil
	}
	if (f.RestaurantID != "" && f.RestaurantID != v.RestaurantID) ||
		(f.FoodID != "" && f.FoodID != v.FoodID) || (f.Category != "" && f.Category != v.Category.String) {
		return ConditionMismatch, nil
	}
	if keyword := strings.ToLower(strings.TrimSpace(f.Keyword)); keyword != "" {
		matches, err := v.matchesKeyword(keyword)
		if err != nil {
			return "", err
		}
		if !matches {
			return ConditionMismatch, nil
		}
	}
	if f.MaxPriceFen != nil {
		if !v.PriceFen.Valid || v.PriceBasis.String != "listed" {
			return PriceUnknown, nil
		}
		if v.PriceFen.Int64 > *f.MaxPriceFen {
			return OverBudget, nil
		}
	}
	if !f.At.IsZero() {
		if campusLocationErr != nil {
			return "", campusLocationErr
		}
		open, known, err := menu.ScheduledOpening(f.At.In(campusLocation), v.hours, v.closedWeekdays)
		if err != nil {
			return "", err
		}
		if !known {
			return HoursUnknown, nil
		}
		if !open {
			return Closed, nil
		}
	}
	return "", nil
}

func (v Variant) matchesKeyword(keyword string) (bool, error) {
	if strings.Contains(strings.ToLower(v.FoodName), keyword) {
		return true, nil
	}
	var aliases []string
	if err := json.Unmarshal([]byte(v.aliases), &aliases); err != nil {
		return false, err
	}
	for _, alias := range aliases {
		if strings.Contains(strings.ToLower(alias), keyword) {
			return true, nil
		}
	}
	return false, nil
}

// Search reads visible menu specifications in a deterministic order. Budget
// filtering uses the index on the normalized listed price.
func Search(ctx context.Context, db Reader, filter Filter) ([]Variant, error) {
	if err := filter.Validate(); err != nil {
		return nil, err
	}
	rows, err := VisibleVariants(ctx, db, filter.RestaurantID, filter.FoodID, filter.MaxPriceFen)
	if err != nil {
		return nil, err
	}
	found := make([]Variant, 0, len(rows))
	for _, row := range rows {
		reason, err := filter.Check(row)
		if err != nil {
			return nil, err
		}
		if reason == "" {
			found = append(found, row)
		}
	}
	return found, nil
}

// VisibleVariants supplies all visible specifications for evidence-aware
// queries. A caller evaluating missing prices must leave listedMax unset.
func VisibleVariants(ctx context.Context, db Reader, restaurantID, foodID string, listedMax *int64) ([]Variant, error) {
	query := variantFacts + "WHERE r.active = 1 AND f.active = 1 AND v.active = 1 AND f.review_hold = 0"
	var args []any
	if restaurantID != "" {
		query += " AND r.id = ?"
		args = append(args, restaurantID)
	}
	if foodID != "" {
		query += " AND f.id = ?"
		args = append(args, foodID)
	}
	if listedMax != nil {
		query += " AND v.price_basis = 'listed' AND v.price_fen IS NOT NULL AND v.price_fen <= ?"
		args = append(args, *listedMax)
	}
	rows, err := db.QueryContext(ctx, query+" ORDER BY r.id, f.name, f.id, v.position, v.id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := make([]Variant, 0)
	for rows.Next() {
		v, err := scanVariant(rows)
		if err != nil {
			return nil, err
		}
		found = append(found, v)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return found, nil
}
