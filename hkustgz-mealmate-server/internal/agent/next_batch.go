package agent

import (
	"context"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

// A location follow-up is handled before this point and never starts a search.
func (t *mealTurn) prepare(ctx context.Context, allowSpeech bool) error {
	command := strings.TrimRight(strings.TrimSpace(t.in.Text), "。.!！?？…")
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
		t.criteria = criteria{at: state.At, meal: state.Meal, keyword: state.Keyword, budget: state.Budget}
		t.exclusions, t.seen = state.Exclusions, state.Seen
		return nil
	}
	t.in.MealSearchChange.Set(nil)
	t.criteria, t.fixed = parseMeal(t.in.Text, t.now)
	if !t.fixed && (!allowSpeech || unsupportedFollowup.MatchString(t.in.Text)) {
		return &menuOutcome{"clarification", "当前支持单餐菜单查询，例如“午饭 15 元以内吃什么”。这条请求的条件还无法全部核对。"}
	}
	return nil
}

func (t *mealTurn) saveSearch(cards []card) {
	if (!t.fixed && !t.bound) || (t.nextBatch && len(cards) == 0) {
		return
	}
	if t.seen == nil {
		t.seen = make(map[string]bool)
	}
	for _, c := range cards {
		t.seen[c.FoodID] = true
	}
	c := t.criteria
	t.in.MealSearchChange.Set(&conversation.MealSearch{At: c.at, Meal: c.meal, Keyword: c.keyword, Budget: c.budget, Exclusions: t.exclusions, Seen: t.seen})
}

func (t *mealTurn) emptyMessage() string {
	if t.nextBatch {
		return "按这次的条件，暂时没有其他符合的菜了。"
	}
	return "这个时段没有找到符合条件的菜品。"
}
