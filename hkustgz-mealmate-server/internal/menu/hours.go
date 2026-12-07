package menu

import (
	"context"
	"encoding/json"
	"slices"
	"time"
)

type HoursRange struct{ Start, End int }
type RestaurantHours struct {
	ID                 string `json:"-"`
	Name               string
	Location           *string
	Active             bool
	Closed, Incomplete bool
	Ranges             []HoursRange
	Sources            []json.RawMessage
}

// ScheduledOpening evaluates the stored weekly schedule at campus local time.
// An open schedule describes recorded hours, not actual service or stock.
func ScheduledOpening(local time.Time, hoursJSON, closedWeekdaysJSON string) (open, known bool, err error) {
	state, err := openingAt(local, hoursJSON, closedWeekdaysJSON)
	return state == openNow, state != hoursUnknown, err
}

// HoursForDate reads a restaurant independently of its food listings. An ID
// comes from a persisted card. Otherwise resolve the literal name, exact first.
func HoursForDate(ctx context.Context, db menuReader, id, name string, local time.Time) ([]RestaurantHours, error) {
	rows, err := db.QueryContext(ctx, `SELECT id,name,location,active,hours_json,closed_weekdays_json,sources_json FROM restaurant
WHERE (?1<>'' AND id=?1) OR (?1='' AND ?2<>'' AND
 (name=?2 COLLATE NOCASE OR (instr(lower(name),lower(?2))>0 AND NOT EXISTS(SELECT 1 FROM restaurant WHERE name=?2 COLLATE NOCASE))))
ORDER BY name,id LIMIT 7`, id, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []RestaurantHours
	day := int(local.Weekday())
	if day == 0 {
		day = 7
	}
	for rows.Next() {
		var r RestaurantHours
		var hours, closed, sources []byte
		if err := rows.Scan(&r.ID, &r.Name, &r.Location, &r.Active, &hours, &closed, &sources); err != nil {
			return nil, err
		}
		var slots []hoursSlot
		var days []int
		if err := json.Unmarshal(hours, &slots); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(closed, &days); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(sources, &r.Sources); err != nil {
			return nil, err
		}
		r.Closed = slices.Contains(days, day)
		r.Incomplete = len(slots) == 0
		if !r.Closed {
			for _, s := range slots {
				if len(s.Days) == 0 {
					r.Incomplete = true
					continue
				}
				if !slices.Contains(s.Days, day) {
					continue
				}
				if !s.validRange() {
					r.Incomplete = true
					continue
				}
				r.Ranges = append(r.Ranges, HoursRange{*s.Start, *s.End})
			}
			r.Closed = len(r.Ranges) == 0 && !r.Incomplete
		}
		result = append(result, r)
	}
	return result, rows.Err()
}

func (s hoursSlot) validRange() bool {
	return s.Status == "parsed" && s.Start != nil && s.End != nil && *s.Start >= 0 && *s.Start < *s.End && *s.End <= 1440
}
