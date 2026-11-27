package agent

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/user"
)

type phaseBBase struct {
	Ref     string `json:"meal_ref"`
	Version string `json:"version"`
}

type phaseBSource struct {
	MessageID string `json:"user_message_id"`
	Quote     string `json:"quote"`
	Before    string `json:"context_before,omitempty"`
	After     string `json:"context_after,omitempty"`
}

type phaseBPatch struct {
	Field  string          `json:"field"`
	Op     string          `json:"op"`
	Value  json.RawMessage `json:"value"`
	Source phaseBSource    `json:"source"`
}

type phaseBSearch struct {
	Scope       string        `json:"scope,omitempty"`
	ScopeSource *phaseBSource `json:"scope_source,omitempty"`
	Base        *phaseBBase   `json:"base,omitempty"`
	Target      *int          `json:"target_count,omitempty"`
	Patches     []phaseBPatch `json:"patches,omitempty"`
}

// A tool receipt can expire while the conditions already bound for the turn
// still apply. Keep them separate from both the receipt and persisted state.
type phaseBBoundMeal struct {
	conditions     conversation.Phase1BMeal
	requiresUpdate bool
	patches        []phaseBPatch
}

func (b *phaseBTurn) instruction(ctx context.Context) (string, error) {
	in := b.in
	history, err := conversation.RecentDialog(ctx, b.db, in.UserID, in.ConversationID, 6)
	if err != nil {
		return "", err
	}
	profile, err := user.ReadProfile(ctx, b.db, in.UserID)
	if err != nil {
		return "", err
	}
	search, err := conversation.ReadMealSearch(ctx, b.db, in.UserID, in.ConversationID)
	if err != nil {
		return "", err
	}
	if search != nil && search.Phase1B != nil {
		b.storedMeal = search.Phase1B
		today := b.now.In(campusTime).Format(time.DateOnly)
		_, dated := phaseBLocalDate(search.Phase1B.Date)
		if search.At.In(campusTime).Format(time.DateOnly) == today || (dated && search.Phase1B.Date >= today) {
			b.meal = search.Phase1B
		}
	}
	displayID, snapshot, err := conversation.LatestDisplayedMenuSource(ctx, b.db, in.UserID, in.ConversationID)
	if err != nil {
		return "", err
	}
	b.displayID = displayID
	data := struct {
		Time        string                    `json:"campus_time"`
		MessageID   string                    `json:"user_message_id"`
		History     []conversation.DialogTurn `json:"history"`
		Preferences *string                   `json:"unverified_preference_text"`
		Meal        *conversation.Phase1BMeal `json:"confirmed_meal,omitempty"`
		Displayed   json.RawMessage           `json:"latest_display"`
		Card        *conversation.CardRef     `json:"explicit_card_reference,omitempty"`
	}{phaseTime(b.now), in.UserMessageID, history, profile.Preferences, b.meal, snapshot, in.CardRef}
	raw, err := json.Marshal(data)
	return phaseBInstruction + "\n会话数据：\n" + string(raw), err
}

func (s phaseBSource) matches(in Request) bool {
	return in.UserMessageID != "" && s.MessageID == in.UserMessageID &&
		strings.TrimSpace(s.Quote) != "" && phaseBUniqueQuote(in.Text, s.Quote, s.Before, s.After)
}

func phaseBUniqueQuote(text, quote, before, after string) bool {
	if quote == "" {
		return false
	}
	matches := 0
	for offset := 0; offset < len(text); {
		i := strings.Index(text[offset:], quote)
		if i < 0 {
			break
		}
		i += offset
		if strings.HasSuffix(text[:i], before) && strings.HasPrefix(text[i+len(quote):], after) {
			matches++
		}
		offset = i + 1
	}
	return matches == 1
}

func (b *phaseBTurn) bindSearch(a phaseBSearch) (conversation.Phase1BMeal, time.Time, string) {
	meal := conversation.Phase1BMeal{Target: recommendationTarget}
	scope := a.Scope
	if scope == "" {
		scope = "current_meal"
	}
	switch scope {
	case "current_meal", "next_batch", "switch_restaurant", "new_meal":
	case "resume_meal":
		return meal, time.Time{}, "resume_confirmation_required"
	default:
		return meal, time.Time{}, "invalid_scope"
	}
	persisted := b.meal
	if a.ScopeSource != nil && (scope != "new_meal" || !a.ScopeSource.matches(b.in)) {
		return meal, time.Time{}, "condition_source_conflict"
	}
	if scope == "new_meal" && a.ScopeSource == nil {
		if b.bound != nil {
			scope = "current_meal"
		} else if persisted != nil {
			return meal, time.Time{}, "new_meal_source_required"
		}
	}
	usesBase := scope == "next_batch" || scope == "switch_restaurant" ||
		persisted != nil && (len(a.Patches) > 0 || scope == "new_meal")
	if usesBase || a.Base != nil {
		if persisted == nil || a.Base == nil || a.Base.Ref != persisted.Ref || a.Base.Version != persisted.Version {
			return meal, time.Time{}, "meal_version_conflict"
		}
	}
	current := persisted
	if b.bound != nil {
		current = &b.bound.conditions
	}
	if scope == "new_meal" && b.bound != nil {
		// Drop conditions inherited from a previous meal, retaining changes
		// already authorized by this user message across tool calls.
		if issue := b.bound.applyTurnPatches(&meal); issue != "" {
			return meal, time.Time{}, issue
		}
	} else if current != nil && scope != "new_meal" {
		meal = *current
		meal.Exclusions = slices.Clone(current.Exclusions)
		meal.Seen = maps.Clone(current.Seen)
		meal.LastRestaurants = slices.Clone(current.LastRestaurants)
		meal.ExcludedRestaurants = slices.Clone(current.ExcludedRestaurants)
		if meal.Target == 0 {
			meal.Target = recommendationTarget
		} else if meal.Target < 1 || meal.Target > recommendationTarget {
			return meal, time.Time{}, "meal_version_conflict"
		}
	}
	if scope == "switch_restaurant" {
		if len(meal.LastRestaurants) == 0 {
			return meal, time.Time{}, "missing_restaurant_scope"
		}
		for _, id := range meal.LastRestaurants {
			if !slices.Contains(meal.ExcludedRestaurants, id) {
				meal.ExcludedRestaurants = append(meal.ExcludedRestaurants, id)
			}
		}
	}
	changed := map[string]bool{}
	for _, patch := range a.Patches {
		if changed[patch.Field] || !patch.Source.matches(b.in) {
			return meal, time.Time{}, "condition_source_conflict"
		}
		changed[patch.Field] = true
		if e := patch.apply(&meal); e != "" {
			return meal, time.Time{}, e
		}
	}
	if a.Target != nil && (*a.Target < 1 || *a.Target > recommendationTarget) {
		return meal, time.Time{}, "invalid_target_count"
	}
	if a.Target != nil && *a.Target != meal.Target {
		return meal, time.Time{}, "target_count_conflict"
	}
	if meal.Date == "" {
		meal.Date = b.now.In(campusTime).Format(time.DateOnly)
	}
	at, issue := phaseBMealTime(meal, b.now)
	return meal, at, issue
}

func (b *phaseBBoundMeal) applyTurnPatches(meal *conversation.Phase1BMeal) string {
	added := map[string]bool{}
	for _, patch := range b.patches {
		if patch.Field != "exclusions" {
			if issue := patch.apply(meal); issue != "" {
				return issue
			}
		} else if patch.Op == "add" {
			var terms []phaseBExclusionValue
			if json.Unmarshal(patch.Value, &terms) != nil {
				return "invalid_exclusions"
			}
			for _, term := range terms {
				added[term.Term] = true
			}
		}
	}
	for _, exclusion := range b.conditions.Exclusions {
		if added[exclusion.Term] {
			meal.Exclusions = append(meal.Exclusions, exclusion)
		}
	}
	return ""
}

func phaseBMealTime(meal conversation.Phase1BMeal, now time.Time) (time.Time, string) {
	now = now.In(campusTime)
	date, ok := phaseBLocalDate(meal.Date)
	if !ok {
		return time.Time{}, "invalid_date"
	}
	hour, minute, second, nanos := now.Hour(), now.Minute(), now.Second(), now.Nanosecond()
	if meal.Meal != "" {
		hour = map[string]int{"breakfast": 8, "lunch": 12, "dinner": 18}[meal.Meal]
		if hour == 0 {
			return time.Time{}, "invalid_meal"
		}
		minute, second, nanos = 0, 0, 0
	}
	return time.Date(date.Year(), date.Month(), date.Day(), hour, minute, second, nanos, campusTime), ""
}

func phaseBLocalDate(value string) (time.Time, bool) {
	date, err := time.ParseInLocation(time.DateOnly, value, campusTime)
	return date, err == nil && date.Year() > 0 && date.Format(time.DateOnly) == value
}

func (p phaseBPatch) apply(meal *conversation.Phase1BMeal) string {
	if p.Field == "exclusions" {
		return p.applyExclusions(meal)
	}
	clear := p.Op == "clear" && string(p.Value) == "null"
	if !clear && (p.Op != "set" || len(p.Value) == 0 || string(p.Value) == "null") {
		return "invalid_condition_operation"
	}
	if p.Field == "target_count" {
		n := recommendationTarget
		if !clear && (json.Unmarshal(p.Value, &n) != nil || n < 1 || n > recommendationTarget) {
			return "invalid_target_count"
		}
		meal.Target = n
		return ""
	}
	var text string
	if !clear && (json.Unmarshal(p.Value, &text) != nil || strings.TrimSpace(text) != text || text == "" || len([]rune(text)) > 100) {
		return "invalid_condition_value"
	}
	switch p.Field {
	case "date":
		meal.Date = text
	case "meal":
		if !clear && text != "breakfast" && text != "lunch" && text != "dinner" {
			return "invalid_meal"
		}
		meal.Meal = text
	case "keyword":
		meal.Keyword = text
	case "preference":
		meal.Preference = text
	case "restaurant_id":
		meal.RestaurantID = text
		meal.ExcludedRestaurants = nil
	case "category":
		meal.Category = text
	case "max_budget_yuan":
		if clear {
			meal.BudgetYuan = nil
		} else {
			amount, ok := menu.ParseBudgetYuan(text)
			if !ok {
				return "invalid_budget"
			}
			meal.BudgetYuan = &amount
		}
	default:
		return "unknown_condition"
	}
	return ""
}

type phaseBExclusionValue struct {
	Term     string `json:"term"`
	Evidence string `json:"evidence_status"`
}

func (p phaseBPatch) applyExclusions(meal *conversation.Phase1BMeal) string {
	switch p.Op {
	case "add":
		var additions []phaseBExclusionValue
		if protocolList(p.Value, "term evidence_status", "") != nil || json.Unmarshal(p.Value, &additions) != nil || len(additions) == 0 || len(additions)+len(meal.Exclusions) > 12 {
			return "invalid_exclusions"
		}
		for _, addition := range additions {
			if addition.Term != strings.TrimSpace(addition.Term) || addition.Term == "" || len([]rune(addition.Term)) > 100 {
				return "invalid_exclusions"
			}
			if addition.Evidence != "specified" && addition.Evidence != "unresolved" {
				return "invalid_exclusions"
			}
			if !slices.ContainsFunc(meal.Exclusions, func(e conversation.OrdinaryExclusion) bool { return e.Term == addition.Term }) {
				meal.Exclusions = append(meal.Exclusions, conversation.OrdinaryExclusion{
					ID: rand.Text(), Term: addition.Term, Evidence: addition.Evidence,
				})
			}
		}
	case "remove":
		var ids []string
		if json.Unmarshal(p.Value, &ids) != nil || !nonblankList(ids) || len(ids) == 0 {
			return "invalid_exclusions"
		}
		for _, id := range ids {
			if !slices.ContainsFunc(meal.Exclusions, func(e conversation.OrdinaryExclusion) bool { return e.ID == id }) {
				return "unknown_exclusion"
			}
		}
		meal.Exclusions = slices.DeleteFunc(meal.Exclusions, func(e conversation.OrdinaryExclusion) bool { return slices.Contains(ids, e.ID) })
	default:
		return "invalid_condition_operation"
	}
	return ""
}

func optionalPhaseBObject(raw json.RawMessage, required, optional string) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return true
	}
	_, err := protocolObject(raw, required, optional)
	return err == nil
}

func phaseBSearchShape(fields map[string]json.RawMessage) bool {
	if !optionalPhaseBObject(fields["base"], "meal_ref version", "") {
		return false
	}
	if raw := fields["scope_source"]; len(raw) != 0 && string(raw) != "null" && !phaseBSourceShape(raw) {
		return false
	}
	raw := fields["patches"]
	if len(raw) == 0 || string(raw) == "null" {
		return true
	}
	if err := protocolList(raw, "field op value source", ""); err != nil {
		return false
	}
	var patches []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &patches); err != nil {
		return false
	}
	for _, patch := range patches {
		if !phaseBSourceShape(patch["source"]) {
			return false
		}
	}
	return len(patches) <= 8
}

func phaseBSourceShape(raw json.RawMessage) bool {
	_, err := protocolObject(raw, "user_message_id quote", "context_before context_after")
	return err == nil
}

func phaseBProposalShape(fields map[string]json.RawMessage) bool {
	raw := fields["meal_update"]
	if len(raw) == 0 || string(raw) == "null" {
		return true
	}
	parts, err := protocolObject(raw, "", "query_id scope scope_source base patches")
	return err == nil && phaseBSearchShape(parts)
}
