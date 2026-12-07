package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"
)

type DiscoveryRestaurantFilter struct {
	Keyword, Area, Location, MenuCategory, OpenStatus string
	At                                                time.Time
}

type DiscoveryRestaurant struct {
	ID             string           `json:"restaurant_id"`
	Name           string           `json:"name"`
	Address        *string          `json:"address"`
	Area           string           `json:"area"`
	MenuCount      int              `json:"menu_count"`
	HoursState     *string          `json:"hours_state"`
	OpeningHours   []DiscoveryHours `json:"opening_hours"`
	ClosedWeekdays []int            `json:"closed_weekdays"`
}

type DiscoveryHours struct {
	Weekdays    []int   `json:"weekdays"`
	StartMinute *int    `json:"start_minute"`
	EndMinute   *int    `json:"end_minute"`
	Daypart     *string `json:"daypart"`
	ParseStatus string  `json:"parse_status"`
}

// RecordedCampusArea only projects explicit campus qualifiers written into
// the Catalog location. It does not classify street names or building IDs.
func RecordedCampusArea(location string) string {
	location = strings.TrimSpace(location)
	switch {
	case strings.HasPrefix(location, "港科广校园内"), strings.HasPrefix(location, "港科广校园宿舍"):
		return "on_campus"
	case strings.HasPrefix(location, "港科广校园外"):
		return "off_campus"
	default:
		return "unknown"
	}
}

func SearchDiscoveryRestaurants(ctx context.Context, db Reader, filter DiscoveryRestaurantFilter) ([]DiscoveryRestaurant, error) {
	restaurants, err := VisibleRestaurants(ctx, db)
	if err != nil {
		return nil, err
	}
	out := make([]DiscoveryRestaurant, 0, len(restaurants))
	keyword := strings.ToLower(filter.Keyword)
	location := strings.ToLower(filter.Location)
	for _, restaurant := range restaurants {
		if !strings.Contains(strings.ToLower(restaurant.Name), keyword) ||
			!strings.Contains(strings.ToLower(restaurant.Address.String), location) ||
			filter.Area != "" && RecordedCampusArea(restaurant.Address.String) != filter.Area {
			continue
		}
		if filter.MenuCategory != "" {
			foods, err := VisibleMenuFoods(ctx, db, restaurant.ID)
			if err != nil {
				return nil, err
			}
			if !slices.ContainsFunc(foods, func(food Food) bool {
				return food.Category.Valid && food.Category.String == filter.MenuCategory
			}) {
				continue
			}
		}
		item, err := projectDiscoveryRestaurant(restaurant, filter.At)
		if err != nil {
			return nil, err
		}
		if filter.OpenStatus == "" || item.HoursState != nil && *item.HoursState == filter.OpenStatus {
			out = append(out, item)
		}
	}
	return out, nil
}

func ReadDiscoveryRestaurant(ctx context.Context, db Reader, id string, at time.Time) (DiscoveryRestaurant, error) {
	restaurant, err := ReadRestaurant(ctx, db, id)
	if err != nil {
		return DiscoveryRestaurant{}, err
	}
	if !restaurant.Active {
		return DiscoveryRestaurant{}, sql.ErrNoRows
	}
	return projectDiscoveryRestaurant(restaurant, at)
}

func projectDiscoveryRestaurant(restaurant Restaurant, at time.Time) (DiscoveryRestaurant, error) {
	hours, err := restaurant.ScheduledState(at)
	if err != nil {
		return DiscoveryRestaurant{}, err
	}
	item := DiscoveryRestaurant{
		ID: restaurant.ID, Name: restaurant.Name, Address: discoveryString(restaurant.Address),
		Area: RecordedCampusArea(restaurant.Address.String), MenuCount: restaurant.VisibleFoods, HoursState: hours,
	}
	if err := json.Unmarshal([]byte(restaurant.hours), &item.OpeningHours); err != nil {
		return DiscoveryRestaurant{}, err
	}
	if err := json.Unmarshal([]byte(restaurant.closedDays), &item.ClosedWeekdays); err != nil {
		return DiscoveryRestaurant{}, err
	}
	for i := range item.OpeningHours {
		item.OpeningHours[i].Weekdays = discoveryArray(item.OpeningHours[i].Weekdays)
	}
	item.OpeningHours = discoveryArray(item.OpeningHours)
	item.ClosedWeekdays = discoveryArray(item.ClosedWeekdays)
	return item, nil
}

type DiscoveryDishFilter struct {
	Filter
	Cuisine     string
	MinPriceFen *int64
}

type DiscoveryDish struct {
	ID             string             `json:"food_id"`
	Name           string             `json:"name"`
	RestaurantID   string             `json:"restaurant_id"`
	RestaurantName string             `json:"restaurant_name"`
	Category       *string            `json:"category"`
	MealRole       *string            `json:"meal_role"`
	ItemType       *string            `json:"item_type"`
	ServingScope   *string            `json:"serving_scope"`
	ImageURL       *string            `json:"image_url"`
	Description    *string            `json:"description"`
	PriceFen       *int64             `json:"price_fen"`
	PriceBasis     *string            `json:"price_basis"`
	PriceVariantID *string            `json:"price_variant_id"`
	Variants       []DiscoveryVariant `json:"variants"`
	MenuLabels     *MenuLabels        `json:"menu_labels,omitempty"`
}

type DiscoveryVariant struct {
	ID         string  `json:"variant_id"`
	Label      *string `json:"variant_label"`
	PriceFen   *int64  `json:"price_fen"`
	PriceBasis *string `json:"price_basis"`
}

func SearchDiscoveryDishes(ctx context.Context, db Reader, filter DiscoveryDishFilter, localImages bool) ([]DiscoveryDish, error) {
	variants, err := Search(ctx, db, filter.Filter)
	if err != nil {
		return nil, err
	}
	out := make([]DiscoveryDish, 0)
	for _, variant := range variants {
		if filter.MinPriceFen != nil && (!variant.PriceFen.Valid || variant.PriceBasis.String != "listed" ||
			variant.PriceFen.Int64 < *filter.MinPriceFen) {
			continue
		}
		// Search orders all variants for a food contiguously.
		if len(out) == 0 || out[len(out)-1].ID != variant.FoodID {
			out = append(out, makeDiscoveryDish(variant.FoodID, variant.FoodName, variant.RestaurantID,
				variant.RestaurantName, variant.Category, variant.ImageURL, localImages))
		}
		out[len(out)-1].addVariant(variant)
	}
	if filter.Cuisine == "" {
		return out, nil
	}
	ids := make([]string, 0, len(out))
	for _, dish := range out {
		ids = append(ids, dish.ID)
	}
	labels, err := ReadMenuLabels(ctx, db, ids)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(out, func(dish DiscoveryDish) bool {
		cuisine := labels[dish.ID].Cuisine
		return cuisine.Status != "recorded" || cuisine.Value == nil || *cuisine.Value != filter.Cuisine
	}), nil
}

func ReadDiscoveryDish(ctx context.Context, db Reader, foodID string, localImages bool) (DiscoveryDish, error) {
	food, err := ReadFood(ctx, db, foodID)
	if err != nil {
		return DiscoveryDish{}, err
	}
	if !food.Visible {
		return DiscoveryDish{}, sql.ErrNoRows
	}
	restaurant, err := ReadRestaurant(ctx, db, food.RestaurantID)
	if err != nil {
		return DiscoveryDish{}, err
	}
	item := makeDiscoveryDish(food.FoodID, food.Name, food.RestaurantID, restaurant.Name, food.Category, food.Image, localImages)
	variants, err := VisibleVariants(ctx, db, food.RestaurantID, food.FoodID, nil)
	if err != nil {
		return DiscoveryDish{}, err
	}
	for _, variant := range variants {
		item.addVariant(variant)
	}
	labels, err := ReadMenuLabels(ctx, db, []string{foodID})
	if err != nil {
		return DiscoveryDish{}, err
	}
	menuLabels := labels[foodID]
	item.MenuLabels = &menuLabels
	return item, nil
}

func ReadDiscoveryMenu(ctx context.Context, db Reader, restaurantID string, localImages bool) ([]DiscoveryDish, error) {
	restaurant, err := ReadRestaurant(ctx, db, restaurantID)
	if err != nil {
		return nil, err
	}
	if !restaurant.Active {
		return nil, sql.ErrNoRows
	}
	foods, err := VisibleMenuFoods(ctx, db, restaurantID)
	if err != nil {
		return nil, err
	}
	variants, err := VisibleVariants(ctx, db, restaurantID, "", nil)
	if err != nil {
		return nil, err
	}
	byFood := make(map[string][]Variant)
	for _, variant := range variants {
		byFood[variant.FoodID] = append(byFood[variant.FoodID], variant)
	}
	out := make([]DiscoveryDish, 0, len(foods))
	for _, food := range foods {
		dish := makeDiscoveryDish(food.FoodID, food.Name, restaurantID, restaurant.Name, food.Category, food.Image, localImages)
		for _, variant := range byFood[food.FoodID] {
			dish.addVariant(variant)
		}
		out = append(out, dish)
	}
	return out, nil
}

func makeDiscoveryDish(id, name, restaurantID, restaurantName string, category, imageURL sql.NullString, localImages bool) DiscoveryDish {
	return DiscoveryDish{
		ID: id, Name: name, RestaurantID: restaurantID, RestaurantName: restaurantName,
		Category: discoveryString(category), ImageURL: discoveryImageURL(id, imageURL, localImages),
		Variants: []DiscoveryVariant{},
	}
}

func (dish *DiscoveryDish) addVariant(v Variant) {
	if len(dish.Variants) == 0 {
		dish.MealRole, dish.ItemType = discoveryString(v.MealRole), discoveryString(v.ItemType)
		dish.ServingScope = &v.ServingScope
	}
	var item DiscoveryVariant
	item.ID, item.Label, item.PriceBasis = v.VariantID, discoveryString(v.VariantName), discoveryString(v.PriceBasis)
	if v.PriceFen.Valid {
		item.PriceFen = &v.PriceFen.Int64
	}
	dish.Variants = append(dish.Variants, item)
	if item.PriceFen == nil || item.PriceBasis == nil {
		return
	}
	candidate := discoveryPriceRank(item.PriceBasis)
	current := discoveryPriceRank(dish.PriceBasis)
	if dish.PriceFen == nil || candidate < current || candidate == current && *item.PriceFen < *dish.PriceFen {
		dish.PriceFen, dish.PriceBasis, dish.PriceVariantID = item.PriceFen, item.PriceBasis, &item.ID
	}
}

func discoveryPriceRank(basis *string) int {
	if basis != nil {
		switch *basis {
		case "listed":
			return 0
		case "starting_at":
			return 1
		case "reference":
			return 2
		}
	}
	return 3
}

func DiscoveryDishImagePath(foodID string) string {
	return "/api/v2/catalog/dishes/" + url.PathEscape(foodID) + "/image"
}

func discoveryImageURL(foodID string, raw sql.NullString, local bool) *string {
	if !raw.Valid {
		return nil
	}
	value := strings.TrimSpace(raw.String)
	if local && value == DiscoveryDishImagePath(foodID) {
		return &value
	}
	u, err := url.Parse(value)
	if err != nil || u.User != nil || u.Hostname() == "" || u.Scheme != "https" && u.Scheme != "http" {
		return nil
	}
	return &value
}

func discoveryString(value sql.NullString) *string {
	if value.Valid {
		return &value.String
	}
	return nil
}

func discoveryArray[T any](v []T) []T {
	if v == nil {
		return []T{}
	}
	return v
}
