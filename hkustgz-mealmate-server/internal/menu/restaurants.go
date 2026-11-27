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

func Restaurants(ctx context.Context, db *sql.DB, now time.Time) ([]Restaurant, error) {
	rows, err := db.QueryContext(ctx, "SELECT id,name,location,hours_json,closed_weekdays_json,sources_json FROM restaurant WHERE active=1 ORDER BY name,id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	local := now.In(time.FixedZone("Asia/Shanghai", 8*3600))
	result := []Restaurant{}
	for rows.Next() {
		var r Restaurant
		var hours, days, sources string
		if err := rows.Scan(&r.ID, &r.Name, &r.Location, &hours, &days, &sources); err != nil {
			return nil, err
		}
		r.Status, r.ClosesAt, err = openingWindow(local, hours, days)
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(sources), &r.Sources); err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

// RestaurantMenu distinguishes an empty listed venue from an unknown one and
// returns a consistent snapshot for both the chat preview and full menu.
func RestaurantMenu(ctx context.Context, db *sql.DB, id string) ([]Detail, error) {
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var found int
	if err := tx.QueryRowContext(ctx, "SELECT 1 FROM restaurant WHERE id=? AND active=1", id).Scan(&found); err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, detailQuery+" WHERE r.id=? AND f.active=1 ORDER BY coalesce(f.category,''), f.name,f.id", id)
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
