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

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/user"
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
	return SearchOpen(ctx, db, keyword, at, &budgetYuan)
}

// SearchOpen applies opening hours and an optional maximum. A nil maximum
// admits active variants with unknown prices; zero is an actual budget.
func SearchOpen(ctx context.Context, db *sql.DB, keyword string, at time.Time, budgetYuan *float64) ([]Detail, error) {
	return searchOpen(ctx, db, keyword, at, budgetYuan, "")
}

type CandidateStatus string

const (
	CandidatesReady          CandidateStatus = "ready"
	ProfileRequired          CandidateStatus = "profile_required"
	RestrictionCheckRequired CandidateStatus = "restriction_check_required"
)

type PersonalCandidates struct {
	Status           CandidateStatus
	Items            []Detail
	PreferencesText  string
	RestrictionsText string
}

// SearchOpenForUser reads profile and feedback from the same SQLite snapshot.
// Until verified per-food judgments are available, a stated restriction leaves
// no publishable candidates. Keep the original text for checks or clarification.
func SearchOpenForUser(ctx context.Context, db *sql.DB, owner, keyword string, at time.Time, budgetYuan *float64) (PersonalCandidates, error) {
	if strings.TrimSpace(owner) == "" {
		return PersonalCandidates{}, fmt.Errorf("menu candidate search requires a user ID")
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return PersonalCandidates{}, err
	}
	defer tx.Rollback()
	result, err := ReadCandidateProfile(ctx, tx, owner)
	if err != nil || result.Status != CandidatesReady {
		return result, err
	}
	result.Items, err = searchOpen(ctx, tx, keyword, at, budgetYuan, owner)
	if err != nil {
		return PersonalCandidates{}, err
	}
	return result, nil
}

// ReadCandidateProfile gates model access before an oral request has query arguments.
func ReadCandidateProfile(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, owner string) (PersonalCandidates, error) {
	profile, err := user.ReadProfile(ctx, db, owner)
	if err != nil {
		return PersonalCandidates{}, err
	}
	result := PersonalCandidates{Items: []Detail{}, Status: ProfileRequired}
	if !profile.Complete || profile.Restrictions == nil || strings.TrimSpace(*profile.Restrictions) == "" {
		return result, nil
	}
	result.PreferencesText = *profile.Preferences
	result.RestrictionsText = *profile.Restrictions
	if strings.TrimSpace(result.RestrictionsText) != "无忌口" {
		result.Status = RestrictionCheckRequired
		return result, nil
	}
	result.Status = CandidatesReady
	return result, nil
}

type menuReader interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func searchOpen(ctx context.Context, db menuReader, keyword string, at time.Time, budgetYuan *float64, owner string) ([]Detail, error) {
	var maxFen *int64
	if budgetYuan != nil {
		cents, err := fen(*budgetYuan)
		if err != nil {
			return nil, err
		}
		maxFen = &cents
	}
	zone, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return nil, err
	}
	local := at.In(zone)
	query := detailQuery + `
 WHERE r.active=1 AND f.active=1 AND f.review_hold=0 AND (
   ?1='' OR instr(lower(f.name),lower(?1))>0
   OR EXISTS (SELECT 1 FROM json_each(f.aliases_json) a WHERE instr(lower(a.value),lower(?1))>0)
   OR EXISTS (SELECT 1 FROM json_each(f.tags_json) t WHERE instr(lower(
      CASE t.type WHEN 'text' THEN t.value WHEN 'object' THEN json_extract(t.value,'$.tag') END
   ),lower(?1))>0)
 )`
	args := []any{keyword}
	if owner != "" {
		query += ` AND coalesce(f.category,'') NOT IN ('加面','加料','另加类')
 AND f.name NOT IN ('白米饭','原盅蒸饭','火山岩石板米饭','米饭','白饭')
 AND NOT EXISTS (SELECT 1 FROM food_feedback ff WHERE ff.user_id=?2 AND ff.food_id=f.id AND ff.value='disliked')`
		args = append(args, owner)
	}
	if owner != "" {
		query += ` ORDER BY EXISTS (SELECT 1 FROM food_feedback ff WHERE ff.user_id=?2 AND ff.food_id=f.id AND ff.value='liked') DESC,r.id,f.id`
	} else {
		query += " ORDER BY r.id,f.id"
	}
	rows, err := db.QueryContext(ctx, query, args...)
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
		d.Variants, err = d.matchingVariants(maxFen)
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
