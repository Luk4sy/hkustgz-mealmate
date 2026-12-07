package runs

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/catalog"
)

func projectCatalogVariant(variant catalog.Variant) object {
	return object{"variant_id": variant.VariantID, "label": nullCatalogString(variant.VariantName),
		"price_fen": nullCatalogInt(variant.PriceFen), "price_basis": nullCatalogString(variant.PriceBasis), "active": variant.VariantActive}
}

func catalogIdentityError(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return rejectCatalog("entity_missing")
	}
	return err
}

func readCatalogDish(ctx context.Context, db *sql.DB, q catalogQuery) (catalogQueryResult, error) {
	if q.Scope.DetailAsOf == "shown" {
		return readShownCatalogDish(q), nil
	}
	var result catalogQueryResult
	ref := q.Scope.Detail
	if q.Scope.DetailSourceID != "" && q.Scope.DetailMode == "all" {
		// The original card already proved the variant's ownership. Read all
		// currently visible variants of its dish, even if that variant is gone.
		ref.VariantID = ""
	}
	food, err := catalog.ReadFood(ctx, db, ref.FoodID)
	if err != nil {
		return result, catalogIdentityError(err)
	}
	if food.RestaurantID != ref.RestaurantID {
		return result, rejectCatalog("entity_conflict")
	}
	if !food.Visible {
		return result, rejectCatalog("unavailable")
	}
	if ref.VariantID != "" {
		owner, err := catalog.VariantFoodID(ctx, db, ref.VariantID)
		if err != nil {
			return result, catalogIdentityError(err)
		}
		if owner != ref.FoodID {
			return result, rejectCatalog("entity_conflict")
		}
	}
	variants, err := catalog.VisibleVariants(ctx, db, ref.RestaurantID, ref.FoodID, nil)
	if err != nil {
		return result, err
	}
	if len(variants) == 0 {
		return result, rejectCatalog("unavailable")
	}
	if q.Scope.DetailMode != "all" {
		index := 0
		if ref.VariantID != "" {
			index = slices.IndexFunc(variants, func(v catalog.Variant) bool { return v.VariantID == ref.VariantID })
		}
		if index < 0 {
			return result, rejectCatalog("unavailable")
		}
		variants = variants[index : index+1]
	}
	output := make([]object, 0, len(variants))
	for _, variant := range variants {
		output = append(output, projectCatalogVariant(variant))
	}
	sources, err := catalogSources(food.SourcesJSON)
	if err != nil {
		return result, err
	}
	data := object{
		"ref": ref, "name": food.Name, "category": nullCatalogString(food.Category), "image_url": nullCatalogString(food.Image),
		"description": nil, "variants": output, "source_refs": sources,
	}
	if q.includeMenuLabels {
		labels, err := catalog.ReadMenuLabels(ctx, db, []string{food.FoodID})
		if err != nil {
			return result, err
		}
		data["menu_labels"] = labels[food.FoodID]
	}
	return catalogQueryResult{Status: "ok", Warnings: []string{"description_not_available"}, Data: data}, nil
}

func readShownCatalogDish(q catalogQuery) catalogQueryResult {
	item := q.Shown[0].Item
	variants := make([]object, 0, len(q.Shown))
	for _, card := range q.Shown {
		v := card.Item
		if v.VariantID == q.Scope.Detail.VariantID {
			item = v
		}
		variants = append(variants, object{"variant_id": v.VariantID, "label": v.VariantLabel,
			"price_fen": v.PriceFen, "price_basis": v.PriceBasis, "active": nil})
	}
	var restaurantName *string
	if item.RestaurantName != "" {
		restaurantName = &item.RestaurantName
	}
	return catalogQueryResult{Status: "ok", Warnings: []string{"description_not_available"}, Data: object{
		"ref": q.Scope.Detail, "name": item.Name, "restaurant_name": restaurantName, "address": item.Address,
		"category": item.Category, "image_url": item.ImageURL, "description": nil, "variants": variants,
		"as_of": "shown", "source_refs": []object{{"source_message_id": q.Scope.DetailSourceID}},
	}}
}

type catalogMenuGroup struct {
	Category *string  `json:"category"`
	Items    []object `json:"items"`
}

func readCatalogMenu(ctx context.Context, db *sql.DB, q catalogQuery) (catalogQueryResult, error) {
	var result catalogQueryResult
	id := q.Scope.MenuID
	restaurant, err := catalog.ReadRestaurant(ctx, db, id)
	if err != nil {
		return result, catalogIdentityError(err)
	}
	if !restaurant.Active {
		return result, rejectCatalog("unavailable")
	}
	foods, err := catalog.VisibleMenuFoods(ctx, db, id)
	if err != nil {
		return result, err
	}
	page, next, err := catalogPage(foods, q, func(food catalog.Food) []any {
		return []any{nullCatalogString(food.Category), food.Name, food.FoodID}
	})
	if err != nil {
		return result, err
	}
	variants, err := catalog.VisibleVariants(ctx, db, id, "", nil)
	if err != nil {
		return result, err
	}
	byFood := make(map[string][]object)
	for _, v := range variants {
		byFood[v.FoodID] = append(byFood[v.FoodID], projectCatalogVariant(v))
	}
	var labels map[string]catalog.MenuLabels
	if q.includeMenuLabels {
		foodIDs := make([]string, 0, len(page))
		for _, food := range page {
			foodIDs = append(foodIDs, food.FoodID)
		}
		labels, err = catalog.ReadMenuLabels(ctx, db, foodIDs)
		if err != nil {
			return result, err
		}
	}
	groups := []catalogMenuGroup{}
	var category sql.NullString
	for _, food := range page {
		if len(groups) == 0 || category != food.Category {
			category = food.Category
			groups = append(groups, catalogMenuGroup{Category: nullCatalogString(category)})
		}
		foodVariants := byFood[food.FoodID]
		if foodVariants == nil {
			foodVariants = []object{}
		}
		item := object{"ref": food.Reference, "name": food.Name, "variants": foodVariants}
		if q.includeMenuLabels {
			item["menu_labels"] = labels[food.FoodID]
		}
		last := &groups[len(groups)-1]
		last.Items = append(last.Items, item)
	}
	at, _ := parseScheduleTime(q.Scope.Filter.At)
	hours, err := restaurant.ScheduledState(at)
	if err != nil {
		return result, err
	}
	warnings := []string{}
	status := "ok"
	if len(foods) == 0 {
		status = "empty"
	}
	if hours != nil && *hours == "unknown" {
		warnings = append(warnings, "hours_unknown")
	}
	if next != nil {
		warnings = append(warnings, "partial_menu_page")
	}
	return catalogQueryResult{Status: status, Warnings: warnings, NextKey: next, Data: object{
		"restaurant": object{"restaurant_id": restaurant.ID, "name": restaurant.Name, "address": nullCatalogString(restaurant.Address)},
		"hours":      object{"state": hours, "evaluated_at": nullCatalogTime(q.Scope.Filter.At)},
		"groups":     groups, "total": len(foods), "total_scope": visibleMenuScope,
	}}, nil
}

func nullCatalogTime(at string) *string {
	if at == "" {
		return nil
	}
	return &at
}
