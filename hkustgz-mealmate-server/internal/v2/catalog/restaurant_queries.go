package catalog

import (
	"context"
	"database/sql"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

type Restaurant struct {
	ID, Name          string
	Address           sql.NullString
	VisibleFoods      int
	Active            bool
	hours, closedDays string
}

func (r Restaurant) ScheduledState(at time.Time) (*string, error) {
	return scheduledState(at, r.hours, r.closedDays)
}

func (v Variant) ScheduledState(at time.Time) (*string, error) {
	return scheduledState(at, v.hours, v.closedWeekdays)
}

func scheduledState(at time.Time, hours, closedDays string) (*string, error) {
	if at.IsZero() {
		return nil, nil
	}
	if campusLocationErr != nil {
		return nil, campusLocationErr
	}
	open, known, err := menu.ScheduledOpening(at.In(campusLocation), hours, closedDays)
	if err != nil {
		return nil, err
	}
	state := "unknown"
	if known {
		state = "closed"
		if open {
			state = "open"
		}
	}
	return &state, nil
}

const restaurantFacts = `
SELECT r.id,r.name,r.location,r.active,r.hours_json,r.closed_weekdays_json,
       (SELECT count(*) FROM food f WHERE f.restaurant_id=r.id AND f.active=1 AND f.review_hold=0)
FROM restaurant r`

func scanRestaurant(row interface{ Scan(...any) error }) (Restaurant, error) {
	var restaurant Restaurant
	err := row.Scan(&restaurant.ID, &restaurant.Name, &restaurant.Address, &restaurant.Active,
		&restaurant.hours, &restaurant.closedDays, &restaurant.VisibleFoods)
	return restaurant, err
}

func VisibleRestaurants(ctx context.Context, db Reader) ([]Restaurant, error) {
	rows, err := db.QueryContext(ctx, restaurantFacts+" WHERE r.active=1 ORDER BY r.name COLLATE BINARY,r.id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var restaurants []Restaurant
	for rows.Next() {
		restaurant, err := scanRestaurant(rows)
		if err != nil {
			return nil, err
		}
		restaurants = append(restaurants, restaurant)
	}
	return restaurants, rows.Err()
}

func ReadRestaurant(ctx context.Context, db Reader, id string) (Restaurant, error) {
	return scanRestaurant(db.QueryRowContext(ctx, restaurantFacts+" WHERE r.id=?", id))
}

type Food struct {
	Reference
	Name            string
	Category, Image sql.NullString
	Visible         bool
	SourcesJSON     string
}

const foodFacts = `
SELECT f.restaurant_id,f.id,f.name,f.category,f.image_url,(r.active AND f.active AND NOT f.review_hold),f.sources_json
FROM food f JOIN restaurant r ON r.id=f.restaurant_id`

func scanFood(row interface{ Scan(...any) error }) (Food, error) {
	var food Food
	err := row.Scan(&food.RestaurantID, &food.FoodID, &food.Name, &food.Category, &food.Image, &food.Visible, &food.SourcesJSON)
	return food, err
}

func ReadFood(ctx context.Context, db Reader, id string) (Food, error) {
	return scanFood(db.QueryRowContext(ctx, foodFacts+" WHERE f.id=?", id))
}

func VariantFoodID(ctx context.Context, db Reader, id string) (string, error) {
	var foodID string
	err := db.QueryRowContext(ctx, "SELECT food_id FROM food_variants WHERE id=?", id).Scan(&foodID)
	return foodID, err
}

func VisibleMenuFoods(ctx context.Context, db Reader, restaurantID string) ([]Food, error) {
	rows, err := db.QueryContext(ctx, foodFacts+`
 WHERE r.id=? AND r.active=1 AND f.active=1 AND f.review_hold=0
 ORDER BY f.category COLLATE BINARY,f.name COLLATE BINARY,f.id`, restaurantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var foods []Food
	for rows.Next() {
		food, err := scanFood(rows)
		if err != nil {
			return nil, err
		}
		foods = append(foods, food)
	}
	return foods, rows.Err()
}
