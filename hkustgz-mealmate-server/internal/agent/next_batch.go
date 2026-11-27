package agent

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

// A location follow-up is handled before this point and never starts a search.
func (t *mealTurn) prepare(ctx context.Context, command string, allowSpeech bool) error {
	switch command {
	case "再便宜一点", "便宜一点", "再便宜点", "便宜点":
		return &menuOutcome{"clarification", "这餐最多想花多少元？请把用餐时段、想吃的菜和新的预算上限一起告诉我。"}
	case "换一批":
		state, err := conversation.ReadMealSearch(ctx, t.db, t.in.UserID, t.in.ConversationID)
		if err != nil {
			return err
		}
		if state == nil || state.At.In(campusTime).Format(time.DateOnly) != t.now.In(campusTime).Format(time.DateOnly) {
			t.in.MealSearchChange.Set(nil)
			return &menuOutcome{"clarification", "这餐想吃什么、什么时段吃、预算多少？请重新告诉我。"}
		}
		t.fixed, t.nextBatch = true, true
		t.preference = state.Preference
		t.criteria = criteria{at: state.At, meal: state.Meal, keyword: state.Keyword, budget: state.Budget}
		t.excludedRestaurants = state.ExcludedRestaurants
		t.exclusions, t.seen = state.Exclusions, state.Seen
		return nil
	}
	t.criteria, t.fixed = parseMeal(command, t.now)
	// A recognized new meal replaces the previous one, even if it then needs
	// clarification. Unbound or unrelated text has no authority over that state.
	if t.fixed || isDatedMealRequest(command, t.now) {
		t.in.MealSearchChange.Set(nil)
	}
	if !t.fixed && (!allowSpeech || unsupportedFollowup.MatchString(command)) {
		return &menuOutcome{"clarification", "当前支持单餐菜单查询，例如“午饭 15 元以内吃什么”。这条请求的条件还无法全部核对。"}
	}
	return nil
}

// Capture the date separately from the meal so a first-person subject can
// occur before the date, before the meal, or with the order verb.
var datedMealLead = regexp.MustCompile(`^(?:我(?:打算|准备|想要|想|要)?\s*)?(明天|后天|昨天)\s*(?:我\s*)?`)
var orderStart = regexp.MustCompile(`^(?:我)?(?:想要|打算|想|要)?(?:吃|来一?[份碗盘杯])`)

// Look for an order following an explicit meal, possibly preceded by a budget
// or exclusion. This identifies a new search without approving its constraints.
func startsMealOrder(text string) bool {
	meal := mealClause.FindStringIndex(text)
	if meal == nil || meal[0] != 0 {
		return false
	}
	for _, part := range speechPart.FindAllString(text[meal[1]:], -1) {
		part = strings.TrimSpace(part)
		if budget := budgetClause.FindStringIndex(part); budget != nil && budget[0] == 0 {
			part = strings.TrimSpace(part[budget[1]:])
		}
		if orderStart.MatchString(part) {
			return true
		}
		if part == "" {
			continue
		}
		if exclusion := explicitExclusion.FindStringIndex(part); exclusion == nil || exclusion[0] != 0 {
			return false
		}
	}
	return false
}

func isDatedMealRequest(text string, now time.Time) bool {
	lead := datedMealLead.FindStringSubmatch(text)
	if lead == nil {
		return false
	}
	meal := text[len(lead[0]):]
	day := lead[1]
	if day != "昨天" && startsMealOrder(meal) {
		return true
	}
	// Short requests such as “明天午饭15元以内” can omit the order verb.
	_, recognized := parseMeal(meal, now)
	return recognized
}

func (t *mealTurn) saveSearch(cards []card) {
	if (!t.fixed && !t.bound) || (t.nextBatch && !t.resumed && !t.allowRelated && len(cards) == 0) {
		return
	}
	if t.seen == nil {
		t.seen = make(map[string]bool)
	}
	for _, c := range cards {
		t.seen[c.FoodID] = true
	}
	c := t.criteria
	t.in.MealSearchChange.Set(&conversation.MealSearch{Preference: t.preference, Plan: t.plan, ExcludedRestaurants: t.excludedRestaurants, At: c.at, Meal: c.meal, Keyword: c.keyword, Budget: c.budget, Exclusions: t.exclusions, Seen: t.seen})
}

func (t *mealTurn) emptyMessage() string {
	if t.nextBatch {
		return "按这次的条件，暂时没有其他符合的菜了。"
	}
	if t.dialogue && t.criteria.keyword != "" {
		return "目前收录的菜单里，没有找到这个时段符合条件的“" + t.criteria.keyword + "”。"
	}
	return "这个时段没有找到符合条件的菜品。"
}
