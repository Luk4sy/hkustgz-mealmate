package menu

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

type Restaurant struct {
	ID       string            `json:"restaurant_id"`
	Name     string            `json:"restaurant_name"`
	Location *string           `json:"location"`
	Status   openingState      `json:"opening_status"`
	ClosesAt *string           `json:"closes_at"`
	Sources  []json.RawMessage `json:"sources"`
}

func Restaurants(ctx context.Context, db menuReader, now time.Time) ([]Restaurant, error) {
	rows, err := db.QueryContext(ctx, "SELECT id,name,location,hours_json,closed_weekdays_json,sources_json FROM restaurant WHERE active=1 ORDER BY name,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	local := now.In(time.FixedZone("Asia/Shanghai", 8*3600))
	result := []Restaurant{}
	for rows.Next() {
		r, err := scanRestaurant(rows, local)
		if err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

// ReadActiveRestaurant limits an opening-status read to one exact venue.
func ReadActiveRestaurant(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id string, now time.Time) (Restaurant, error) {
	row := db.QueryRowContext(ctx, "SELECT id,name,location,hours_json,closed_weekdays_json,sources_json FROM restaurant WHERE active=1 AND id=?", id)
	return scanRestaurant(row, now.In(time.FixedZone("Asia/Shanghai", 8*3600)))
}

func scanRestaurant(row interface{ Scan(...any) error }, local time.Time) (Restaurant, error) {
	var r Restaurant
	var hours, days, sources string
	if err := row.Scan(&r.ID, &r.Name, &r.Location, &hours, &days, &sources); err != nil {
		return Restaurant{}, err
	}
	var err error
	r.Status, r.ClosesAt, err = openingWindow(local, hours, days)
	if err != nil {
		return Restaurant{}, err
	}
	err = json.Unmarshal([]byte(sources), &r.Sources)
	return r, err
}

// RestaurantMenu distinguishes an empty listed venue from an unknown one and
// returns a consistent snapshot for both the chat preview and full menu.
func RestaurantMenu(ctx context.Context, db *sql.DB, id string) ([]Detail, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return ReadRestaurantMenu(ctx, tx, id)
}

// ReadRestaurantMenu uses the caller's read snapshot, including a finalization
// transaction that already holds the writer.
func ReadRestaurantMenu(ctx context.Context, db interface {
	menuReader
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, id string) ([]Detail, error) {
	var found int
	if err := db.QueryRowContext(ctx, "SELECT 1 FROM restaurant WHERE id=? AND active=1", id).Scan(&found); err != nil {
		return nil, err
	}
	rows, err := db.QueryContext(ctx, detailQuery+" WHERE r.id=? AND f.active=1 ORDER BY coalesce(f.category,''), f.name,f.id", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Detail{}
	for rows.Next() {
		d, err := scanDetail(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, d)
	}
	return items, rows.Err()
}

func (r Restaurant) Open() bool { return r.Status == openNow }

func (r Restaurant) HasKnownOpeningStatus() bool { return r.Status != hoursUnknown }

func MatchRestaurants(all []Restaurant, name string) []Restaurant {
	var exact, partial []Restaurant
	for _, r := range all {
		if strings.EqualFold(r.Name, name) {
			exact = append(exact, r)
		} else if strings.Contains(strings.ToLower(r.Name), strings.ToLower(name)) {
			partial = append(partial, r)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return partial
}
