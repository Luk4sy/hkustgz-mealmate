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
	state, _, err := openingWindow(local, hours, closedDays)
	return state, err
}

func openingWindow(local time.Time, hours, closedDays string) (openingState, *string, error) {
	day := int(local.Weekday())
	if day == 0 {
		day = 7
	}
	var closed []int
	if err := json.Unmarshal([]byte(closedDays), &closed); err != nil {
		return hoursUnknown, nil, err
	}
	if slices.Contains(closed, day) {
		return closedNow, nil, nil
	}
	var slots []hoursSlot
	if err := json.Unmarshal([]byte(hours), &slots); err != nil {
		return hoursUnknown, nil, err
	}
	state := closedNow
	if len(slots) == 0 {
		return hoursUnknown, nil, nil
	}
	minute := local.Hour()*60 + local.Minute()
	var ranges []HoursRange
	for _, slot := range slots {
		if len(slot.Days) == 0 {
			state = hoursUnknown
			continue
		}
		if !slices.Contains(slot.Days, day) {
			continue
		}
		if !slot.validRange() {
			state = hoursUnknown
			continue
		}
		ranges = append(ranges, HoursRange{*slot.Start, *slot.End})
	}
	slices.SortFunc(ranges, func(a, b HoursRange) int { return a.Start - b.Start })
	end := minute
	for _, r := range ranges {
		if r.Start > end {
			break
		}
		if r.End > end {
			end = r.End
		}
	}
	if end > minute {
		var closeTime *string
		if state != hoursUnknown {
			v := fmt.Sprintf("%02d:%02d", end/60, end%60)
			closeTime = &v
		}
		return openNow, closeTime, nil
	}
	return state, nil, nil
}

// SearchOpenWithinBudget returns menu candidates with only qualifying variants.
// Callers apply personal exclusions and dietary restrictions before recommending.
func SearchOpenWithinBudget(ctx context.Context, db *sql.DB, keyword string, at time.Time, budgetYuan float64) ([]Detail, error) {
	return SearchOpen(ctx, db, keyword, at, &budgetYuan)
}

// SearchOpen applies opening hours and an optional maximum. A nil maximum
// admits active variants with unknown prices; zero is an actual budget.
func SearchOpen(ctx context.Context, db *sql.DB, keyword string, at time.Time, budgetYuan *float64) ([]Detail, error) {
	return searchOpen(ctx, db, keyword, at, budgetYuan, "", nil, nil)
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
	Closed           []Detail
	UnknownHours     []Detail
	UnknownPrices    []Detail
	PreferencesText  string
	RestrictionsText string
}

// SearchOpenForUser reads profile and feedback from the same SQLite snapshot.
// Until verified per-food judgments are available, a stated restriction leaves
// no publishable candidates. Keep the original text for checks or clarification.
func SearchOpenForUser(ctx context.Context, db *sql.DB, owner, keyword string, at time.Time, budgetYuan *float64) (PersonalCandidates, error) {
	return personalSearch(ctx, db, owner, keyword, at, budgetYuan, false, false)
}

// SearchForDialogue includes separately labelled closed venues and allows a first
// meal before profile setup. Feedback and existing restrictions still apply.
func SearchForDialogue(ctx context.Context, db *sql.DB, owner, keyword string, at time.Time, budgetYuan *float64) (PersonalCandidates, error) {
	return personalSearch(ctx, db, owner, keyword, at, budgetYuan, true, false)
}

// SearchForPhase1 also describes unresolved facts that may affect an empty result.
func SearchForPhase1(ctx context.Context, db *sql.DB, owner, keyword string, at time.Time, budgetYuan *float64) (PersonalCandidates, error) {
	return personalSearch(ctx, db, owner, keyword, at, budgetYuan, true, true)
}

// SearchForPhase1B reads catalog evidence and feedback without applying the
// legacy profile gate. The agent supplies supported ordinary filters.
func SearchForPhase1B(ctx context.Context, db menuReader, owner, keyword string, at time.Time, budgetYuan *float64) (PersonalCandidates, error) {
	if strings.TrimSpace(owner) == "" {
		return PersonalCandidates{}, fmt.Errorf("menu candidate search requires a user ID")
	}
	result := PersonalCandidates{Status: CandidatesReady}
	items, err := searchOpen(ctx, db, keyword, at, budgetYuan, owner, &result.Closed, &result)
	if err != nil {
		return PersonalCandidates{}, err
	}
	result.Items = items
	return result, nil
}

func personalSearch(ctx context.Context, db *sql.DB, owner, keyword string, at time.Time, budgetYuan *float64, dialogue, collectEvidence bool) (PersonalCandidates, error) {
	if strings.TrimSpace(owner) == "" {
		return PersonalCandidates{}, fmt.Errorf("menu candidate search requires a user ID")
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return PersonalCandidates{}, err
	}
	defer tx.Rollback()
	result, err := ReadCandidateProfile(ctx, tx, owner)
	if dialogue && result.Status == ProfileRequired {
		result.Status = CandidatesReady
	}
	if err != nil || result.Status != CandidatesReady {
		return result, err
	}
	var closed *[]Detail
	if dialogue {
		closed = &result.Closed
	}
	var evidence *PersonalCandidates
	if collectEvidence {
		evidence = &result
	}
	result.Items, err = searchOpen(ctx, tx, keyword, at, budgetYuan, owner, closed, evidence)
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
	if !profile.Complete {
		return result, nil
	}
	if profile.Restrictions == nil || profile.Preferences == nil {
		result.Status = RestrictionCheckRequired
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

func searchOpen(ctx context.Context, db menuReader, keyword string, at time.Time, budgetYuan *float64, owner string, closed *[]Detail, evidence *PersonalCandidates) ([]Detail, error) {
	var maxFen *int64
	if budgetYuan != nil {
		cents, err := PriceFen(*budgetYuan)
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
		if state != openNow && !(closed != nil && state == closedNow) && !(evidence != nil && state == hoursUnknown) {
			continue
		}
		if evidence != nil && maxFen != nil && state != closedNow {
			active, err := d.matchingVariants(nil)
			if err != nil {
				return nil, err
			}
			unknown := d
			unknown.Variants = slices.DeleteFunc(active, func(v Variant) bool { return v.PriceYuan != nil })
			if len(unknown.Variants) != 0 {
				evidence.UnknownPrices = append(evidence.UnknownPrices, unknown)
			}
		}
		d.Variants, err = d.matchingVariants(maxFen)
		if err != nil {
			return nil, err
		}
		if len(d.Variants) > 0 {
			if state == hoursUnknown {
				evidence.UnknownHours = append(evidence.UnknownHours, d)
			} else if state == closedNow {
				*closed = append(*closed, d)
			} else {
				results = append(results, d)
			}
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
	roundtrip, err := PriceFen(yuan)
	return yuan, err == nil && roundtrip == cents
}
