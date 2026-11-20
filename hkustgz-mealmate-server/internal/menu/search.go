package menu

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type openingState string

const (
	openNow      openingState = "open"
	closedNow    openingState = "closed"
	hoursUnknown openingState = "unknown"
)

type hoursSlot struct {
	Days   []int  `json:"weekdays"`
	Start  *int   `json:"start_minute"`
	End    *int   `json:"end_minute"`
	Status string `json:"parse_status"`
}

// openingAt expects a time already converted to the campus timezone.
func openingAt(local time.Time, hours, closedDays string) (openingState, error) {
	day := int(local.Weekday())
	if day == 0 {
		day = 7
	}
	var closed []int
	if err := json.Unmarshal([]byte(closedDays), &closed); err != nil {
		return hoursUnknown, err
	}
	if slices.Contains(closed, day) {
		return closedNow, nil
	}
	var slots []hoursSlot
	if err := json.Unmarshal([]byte(hours), &slots); err != nil {
		return hoursUnknown, err
	}
	state := closedNow
	if len(slots) == 0 {
		return hoursUnknown, nil
	}
	minute := local.Hour()*60 + local.Minute()
	for _, slot := range slots {
		if len(slot.Days) == 0 {
			state = hoursUnknown
			continue
		}
		if !slices.Contains(slot.Days, day) {
			continue
		}
		if slot.Status != "parsed" || slot.Start == nil || slot.End == nil || *slot.Start < 0 || *slot.End > 1440 || *slot.Start >= *slot.End {
			state = hoursUnknown
			continue
		}
		if *slot.Start <= minute && minute < *slot.End {
			return openNow, nil
		}
	}
	return state, nil
}

// SearchOpenWithinBudget returns menu candidates with only qualifying variants.
// Callers apply personal exclusions and dietary restrictions before recommending.
func SearchOpenWithinBudget(ctx context.Context, db *sql.DB, keyword string, at time.Time, budgetYuan float64) ([]Detail, error) {
	if _, err := fen(budgetYuan); err != nil {
		return nil, err
	}
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return nil, err
	}
	local := at.In(zone)
	rows, err := db.QueryContext(ctx, detailQuery+`
 WHERE r.active=1 AND f.active=1 AND f.review_hold=0 AND (
   ?1='' OR instr(lower(f.name),lower(?1))>0
   OR EXISTS (SELECT 1 FROM json_each(f.aliases_json) a WHERE instr(lower(a.value),lower(?1))>0)
   OR EXISTS (SELECT 1 FROM json_each(f.tags_json) t WHERE instr(lower(
      CASE t.type WHEN 'text' THEN t.value WHEN 'object' THEN json_extract(t.value,'$.tag') END
   ),lower(?1))>0)
 ) ORDER BY r.id,f.id`, keyword)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	results := []Detail{}
	states := make(map[string]openingState)
	for rows.Next() {
		d, err := scanDetail(rows)
		if err != nil {
			return nil, err
		}
		state, ok := states[d.RestaurantID]
		if !ok {
			state, err = openingAt(local, d.hoursJSON, d.closedWeekdaysJSON)
			if err != nil {
				return nil, fmt.Errorf("restaurant %s hours: %w", d.RestaurantID, err)
			}
			states[d.RestaurantID] = state
		}
		if state != openNow {
			continue
		}
		d.Variants, err = d.VariantsWithinBudget(budgetYuan)
		if err != nil {
			return nil, err
		}
		if len(d.Variants) > 0 {
			results = append(results, d)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return results, nil
}

var yuanDecimal = regexp.MustCompile(`^[0-9]+(\.[0-9]{1,2})?$`)

// ParseBudgetYuan accepts nonnegative decimal yuan amounts exactly representable
// by the same conversion used for menu budget comparisons.
func ParseBudgetYuan(s string) (float64, bool) {
	if !yuanDecimal.MatchString(s) {
		return 0, false
	}
	whole, fraction, _ := strings.Cut(s, ".")
	cents, err := strconv.ParseInt(whole+fraction+strings.Repeat("0", 2-len(fraction)), 10, 64)
	if err != nil {
		return 0, false
	}
	yuan, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	roundtrip, err := fen(yuan)
	return yuan, err == nil && roundtrip == cents
}
