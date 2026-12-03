package runs

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

type catalogDishMatch struct {
	Dish     catalog.Variant
	Unmet    []string
	Warnings []string
}

func assessCatalogDish(dish catalog.Variant, filter catalog.Filter) (catalogDishMatch, bool, error) {
	match := catalogDishMatch{Dish: dish}
	base := filter
	base.MaxPriceFen, base.At = nil, time.Time{}
	reason, err := base.Check(dish)
	if err != nil || reason != "" {
		return match, false, err
	}
	if filter.MaxPriceFen != nil {
		switch {
		case !dish.PriceFen.Valid:
			match.Warnings = append(match.Warnings, "price_unknown")
		case dish.PriceBasis.String != "listed":
			match.Warnings = append(match.Warnings, "price_not_listed")
		case dish.PriceFen.Int64 > *filter.MaxPriceFen:
			match.Unmet = append(match.Unmet, "max_price_fen")
		}
	}
	state, err := dish.ScheduledState(filter.At)
	if err != nil {
		return match, false, err
	}
	if state != nil {
		switch *state {
		case "unknown":
			match.Warnings = append(match.Warnings, "hours_unknown")
		case "closed":
			match.Unmet = append(match.Unmet, "at")
		}
	}
	return match, true, nil
}

func searchCatalogDishes(ctx context.Context, db *sql.DB, q catalogQuery) (catalogQueryResult, error) {
	f := q.Scope.Filter
	filter := f.filter(q.Purpose != "discover")
	dishes, err := catalog.VisibleVariants(ctx, db, filter.RestaurantID, filter.FoodID, nil)
	if err != nil {
		return catalogQueryResult{}, err
	}
	warnings := []string{}
	matches := make([]catalogDishMatch, 0)
	for _, dish := range dishes {
		if slices.Contains(f.ExcludedRestaurantIDs, dish.RestaurantID) || slices.Contains(f.ExcludedFoodIDs, dish.FoodID) {
			continue
		}
		match, relevant, err := assessCatalogDish(dish, filter)
		if err != nil {
			return catalogQueryResult{}, err
		}
		if !relevant {
			continue
		}
		if len(match.Warnings) != 0 {
			if len(match.Unmet) == 0 {
				warnings = addCatalogWarnings(warnings, match.Warnings...)
			}
			continue
		}
		if (q.Purpose == "alternatives") == (len(match.Unmet) > 0) {
			matches = append(matches, match)
		}
	}
	total := len(matches)
	page, next, err := catalogPage(matches, q, func(item catalogDishMatch) []any {
		v := item.Dish
		return []any{v.RestaurantID, v.FoodName, v.FoodID, v.Position, v.VariantID}
	})
	if err != nil {
		return catalogQueryResult{}, err
	}
	var labels map[string]catalog.MenuLabels
	if q.includeMenuLabels {
		foodIDs := make([]string, 0, len(page))
		for _, match := range page {
			foodIDs = append(foodIDs, match.Dish.FoodID)
		}
		labels, err = catalog.ReadMenuLabels(ctx, db, foodIDs)
		if err != nil {
			return catalogQueryResult{}, err
		}
	}
	items := make([]object, 0, len(page))
	for _, match := range page {
		dish := match.Dish
		sourceRefs, err := catalogSources(dish.FoodSourcesJSON)
		if err != nil {
			return catalogQueryResult{}, err
		}
		item := object{
			"ref": dish.Reference, "name": dish.FoodName, "restaurant_name": dish.RestaurantName,
			"variant_label": nullCatalogString(dish.VariantName), "price_fen": nullCatalogInt(dish.PriceFen),
			"price_basis": nullCatalogString(dish.PriceBasis), "category": nullCatalogString(dish.Category),
			"match": describeCatalogMatch(filter, match), "evidence": sourceRefs,
		}
		if q.includeMenuLabels {
			item["menu_labels"] = labels[dish.FoodID]
		}
		if len(match.Unmet) != 0 {
			item["unmet"] = match.Unmet
		}
		items = append(items, item)
	}
	if q.Purpose == "alternatives" && len(items) > 0 {
		warnings = addCatalogWarnings(warnings, "alternative_does_not_meet_all_constraints")
	}
	return catalogQueryResult{Status: catalogSearchStatus(total, warnings), Warnings: warnings, NextKey: next,
		Data: object{"items": items, "total": total, "effective_filters": catalogEffectiveFilters(q.Scope)}}, nil
}

func describeCatalogMatch(filter catalog.Filter, match catalogDishMatch) []string {
	fields := []string{}
	if filter.RecommendationsOnly {
		fields = append(fields, "main_meal")
	}
	if filter.Keyword != "" {
		fields = append(fields, "name")
	}
	if filter.RestaurantID != "" {
		fields = append(fields, "restaurant")
	}
	if filter.Category != "" {
		fields = append(fields, "category")
	}
	if filter.MaxPriceFen != nil && !slices.Contains(match.Unmet, "max_price_fen") {
		fields = append(fields, "budget")
	}
	if !filter.At.IsZero() && !slices.Contains(match.Unmet, "at") {
		fields = append(fields, "hours")
	}
	return fields
}

const visibleMenuScope = "active_visible_food_records"

type catalogRestaurantMatch struct {
	Restaurant catalog.Restaurant
	Hours      *string
	Refs       []catalog.Reference
	Unmet      []string
}

func searchCatalogRestaurants(ctx context.Context, db *sql.DB, q catalogQuery) (catalogQueryResult, error) {
	rows, err := catalog.VisibleRestaurants(ctx, db)
	if err != nil {
		return catalogQueryResult{}, err
	}
	f := q.Scope.Filter
	filter := f.filter(q.Purpose != "discover")
	needDish := filter.FoodID != "" || filter.Keyword != "" || filter.Category != "" || filter.MaxPriceFen != nil
	var dishes []catalog.Variant
	if needDish || q.Purpose != "discover" {
		dishes, err = catalog.VisibleVariants(ctx, db, filter.RestaurantID, filter.FoodID, nil)
		if err != nil {
			return catalogQueryResult{}, err
		}
	}

	warnings := []string{}
	matches := make([]catalogRestaurantMatch, 0)
	for _, row := range rows {
		if slices.Contains(f.ExcludedRestaurantIDs, row.ID) ||
			filter.RestaurantID != "" && row.ID != filter.RestaurantID ||
			len(q.Scope.RestaurantIDs) > 0 && !slices.Contains(q.Scope.RestaurantIDs, row.ID) ||
			!strings.Contains(strings.ToLower(row.Name), q.Scope.RestaurantQ) {
			continue
		}
		match := catalogRestaurantMatch{Restaurant: row, Refs: []catalog.Reference{}}
		match.Hours, err = row.ScheduledState(filter.At)
		if err != nil {
			return catalogQueryResult{}, err
		}
		var gaps []string
		for _, dish := range dishes {
			if dish.RestaurantID != row.ID || slices.Contains(f.ExcludedFoodIDs, dish.FoodID) {
				continue
			}
			assessed, relevant, err := assessCatalogDish(dish, filter)
			if err != nil {
				return catalogQueryResult{}, err
			}
			if !relevant {
				continue
			}
			if len(assessed.Warnings) != 0 {
				if len(assessed.Unmet) == 0 {
					gaps = addCatalogWarnings(gaps, assessed.Warnings...)
				}
				continue
			}
			if (q.Purpose == "alternatives") == (len(assessed.Unmet) > 0) {
				match.Refs = append(match.Refs, dish.Reference)
				match.Unmet = addCatalogWarnings(match.Unmet, assessed.Unmet...)
				if len(match.Refs) == 3 {
					break
				}
			}
		}
		if q.Purpose == "recommend" && match.Hours != nil {
			switch *match.Hours {
			case "unknown":
				warnings = addCatalogWarnings(warnings, append(gaps, "hours_unknown")...)
				continue
			case "closed":
				continue
			}
		}
		if (needDish || q.Purpose == "alternatives") && len(match.Refs) == 0 {
			warnings = addCatalogWarnings(warnings, gaps...)
			continue
		}
		if match.Hours != nil && *match.Hours == "unknown" {
			warnings = addCatalogWarnings(warnings, "hours_unknown")
		}
		matches = append(matches, match)
	}
	total := len(matches)
	page, next, err := catalogPage(matches, q, func(match catalogRestaurantMatch) []any {
		return []any{match.Restaurant.Name, match.Restaurant.ID}
	})
	if err != nil {
		return catalogQueryResult{}, err
	}
	items := make([]object, 0, len(page))
	for _, match := range page {
		row := match.Restaurant
		item := object{"restaurant_id": row.ID, "name": row.Name, "area": nil, "address": nullCatalogString(row.Address),
			"hours_state": match.Hours, "eligible_dish_refs": match.Refs, "menu_count": row.VisibleFoods, "menu_count_scope": visibleMenuScope}
		if len(match.Unmet) != 0 {
			item["unmet"] = match.Unmet
		}
		items = append(items, item)
	}
	if q.Purpose == "alternatives" && len(items) > 0 {
		warnings = addCatalogWarnings(warnings, "alternative_does_not_meet_all_constraints")
	}
	return catalogQueryResult{Status: catalogSearchStatus(total, warnings), Warnings: warnings, NextKey: next,
		Data: object{"items": items, "total": total, "effective_filters": catalogEffectiveFilters(q.Scope)}}, nil
}

func catalogEffectiveFilters(scope catalogScope) object {
	f := scope.Filter
	return object{"purpose": scope.Purpose, "constraint_version": scope.Version, "q": f.Q,
		"restaurant_id": f.RestaurantID, "food_id": f.FoodID, "category": f.Category,
		"max_price_fen": f.MaxPrice, "at": f.At, "excluded_food_ids": f.ExcludedFoodIDs,
		"excluded_restaurant_ids": f.ExcludedRestaurantIDs}
}

func catalogSearchStatus(count int, warnings []string) string {
	if count > 0 {
		return "ok"
	}
	if len(warnings) > 0 {
		return "insufficient_evidence"
	}
	return "empty"
}

func addCatalogWarnings(existing []string, codes ...string) []string {
	for _, code := range codes {
		if !slices.Contains(existing, code) {
			existing = append(existing, code)
		}
	}
	return existing
}

// Catalog pages are anchored by the last returned entity's complete sort
// tuple, evaluated against the same fixed snapshot and effective filters.
func catalogPage[T any](items []T, q catalogQuery, key func(T) []any) ([]T, json.RawMessage, error) {
	if q.After != nil {
		next := slices.IndexFunc(items, func(item T) bool {
			raw, _ := json.Marshal(key(item))
			return bytes.Equal(raw, q.After)
		})
		if next < 0 {
			return nil, nil, rejectCatalog("invalid_cursor")
		}
		items = items[next+1:]
	}
	if len(items) <= q.Scope.Limit {
		return items, nil, nil
	}
	page := items[:q.Scope.Limit]
	next, err := json.Marshal(key(page[len(page)-1]))
	return page, json.RawMessage(next), err
}

func nullCatalogString(value sql.NullString) *string {
	if value.Valid {
		return &value.String
	}
	return nil
}

func nullCatalogInt(value sql.NullInt64) *int64 {
	if value.Valid {
		return &value.Int64
	}
	return nil
}

func catalogSources(source string) ([]object, error) {
	var records []map[string]json.RawMessage
	if err := json.Unmarshal([]byte(source), &records); err != nil {
		return nil, err
	}
	out := []object{}
	for _, row := range records {
		fields := object{}
		for _, key := range []string{"source_id", "sheet", "row", "url"} {
			if value, ok := row[key]; ok {
				fields[key] = value
			}
		}
		if len(fields) != 0 {
			out = append(out, fields)
		}
	}
	return out, nil
}
