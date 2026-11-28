// Package menu reads menu facts and checks recommendation constraints.
package menu

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"
)

// Addon is a recorded surcharge applicable only to its containing variant.
type Addon struct {
	Name    string            `json:"name"`
	Price   *float64          `json:"price_yuan"`
	Sources []json.RawMessage `json:"sources,omitempty"`
}
type Variant struct {
	Addons    []Addon           `json:"addons,omitempty"`
	Sources   []json.RawMessage `json:"sources,omitempty"`
	ID        string            `json:"variant_id"`
	Name      *string           `json:"name"`
	PriceYuan *float64          `json:"price_yuan"`
	Active    bool              `json:"active"`
}

type Detail struct {
	ID, Name, RestaurantID, RestaurantName string
	Active, RestaurantActive, ReviewHold   bool
	Variants                               []Variant
	Location, Category, ImageURL           *string
	Tags                                   json.RawMessage
	FoodSources, RestaurantSources         []json.RawMessage
	hoursJSON, closedWeekdaysJSON          string
}

//go:embed detail.sql
var detailQuery string

// ReadDetail returns stored facts even for inactive items. A missing ID returns sql.ErrNoRows.
func ReadDetail(ctx context.Context, db *sql.DB, id string) (Detail, error) {
	if err := ctx.Err(); err != nil {
		return Detail{}, err
	}
	return scanDetail(db.QueryRowContext(ctx, detailQuery+" WHERE f.id = ?", id))
}

// ReadRestaurantDetail reads the variant list reached through a venue card.
func ReadRestaurantDetail(ctx context.Context, db *sql.DB, restaurantID, foodID string) (Detail, error) {
	return scanDetail(db.QueryRowContext(ctx, detailQuery+" WHERE f.restaurant_id = ? AND f.id = ?", restaurantID, foodID))
}

func scanDetail(row interface{ Scan(...any) error }) (Detail, error) {
	var d Detail
	var variants, tags, foodSources, restaurantSources string
	err := row.Scan(&d.ID, &d.Name, &d.RestaurantID, &d.RestaurantName,
		&d.Active, &d.RestaurantActive, &d.ReviewHold, &d.Location, &d.Category, &d.ImageURL, &variants, &tags, &foodSources, &restaurantSources, &d.hoursJSON, &d.closedWeekdaysJSON)
	if err != nil {
		return Detail{}, err
	}
	if err := json.Unmarshal([]byte(variants), &d.Variants); err != nil {
		return Detail{}, fmt.Errorf("food %s variants: %w", d.ID, err)
	}
	// Older imports may contain collection notes and supplier placeholders.
	if d.ImageURL != nil {
		u, err := url.Parse(*d.ImageURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || strings.Contains(strings.ToLower(u.Path), "/nopic/") {
			d.ImageURL = nil
		}
	}
	for i, v := range d.Variants {
		if v.Name != nil && *v.Name == "份" {
			d.Variants[i].Name = nil
		}
	}
	d.Tags = json.RawMessage(tags)
	if err := json.Unmarshal([]byte(foodSources), &d.FoodSources); err != nil {
		return Detail{}, err
	}
	if err := json.Unmarshal([]byte(restaurantSources), &d.RestaurantSources); err != nil {
		return Detail{}, err
	}
	return d, nil
}

// PriceFen converts the shortest round-trip decimal representation without binary multiplication.
func PriceFen(yuan float64) (int64, error) {
	if yuan < 0 || math.IsNaN(yuan) || math.IsInf(yuan, 0) {
		return 0, fmt.Errorf("invalid yuan amount: %v", yuan)
	}
	if yuan == 0 {
		return 0, nil
	}
	whole, fraction, _ := strings.Cut(strconv.FormatFloat(yuan, 'f', -1, 64), ".")
	if len(fraction) > 2 {
		return 0, fmt.Errorf("price has more than two decimal places: %v", yuan)
	}
	return strconv.ParseInt(whole+fraction+strings.Repeat("0", 2-len(fraction)), 10, 64)
}

// VariantsWithinBudget checks listing status and price only. Opening hours and
// dietary restrictions must be checked before publishing a recommendation.
func (d Detail) VariantsWithinBudget(yuan float64) ([]Variant, error) {
	budget, err := PriceFen(yuan)
	if err != nil {
		return nil, err
	}
	return d.matchingVariants(&budget)
}

func (d Detail) matchingVariants(maxFen *int64) ([]Variant, error) {
	matches := []Variant{}
	if !d.Active || !d.RestaurantActive || d.ReviewHold {
		return matches, nil
	}
	for _, v := range d.Variants {
		if !v.Active {
			continue
		}
		if v.PriceYuan == nil {
			if maxFen == nil {
				matches = append(matches, v)
			}
			continue
		}
		price, err := PriceFen(*v.PriceYuan)
		if err != nil {
			return nil, fmt.Errorf("variant %s: %w", v.ID, err)
		}
		if maxFen == nil || price <= *maxFen {
			matches = append(matches, v)
		}
	}
	return matches, nil
}
