package agent

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

// Only an explicit request can fetch another chat's meal. Confirmation binds
// the immediately preceding offer to the exact server-side search snapshot.
func (d *modelTurn) prepareResume(ctx context.Context) (*answer, error) {
	q := routingText(d.memory.current)
	confirm := q == "确认沿用" || q == "就这顿"
	if !confirm && q != "继续上次那顿" && q != "沿用上次那顿" {
		return nil, nil
	}
	clarify := func(text string) *answer { a := factReply("clarification", text); return &a }
	if d.memory.pending != nil || d.memory.state != nil {
		return clarify("当前会话已有本餐条件。请告诉我这餐要调整什么。"), nil
	}
	var offered string
	if confirm {
		var err error
		offered, err = conversation.LastResumeOffer(ctx, d.meal.db, d.meal.in.UserID, d.meal.in.ConversationID)
		if err != nil {
			return nil, err
		}
		if offered == "" {
			return clarify("请先告诉我要继续哪一餐，例如“继续上次那顿”。"), nil
		}
	}
	s, tag, err := conversation.PreviousMeal(ctx, d.meal.db, d.meal.in.UserID, d.meal.in.ConversationID)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return clarify("没有找到可以直接沿用的已确认餐次。这餐想吃什么？"), nil
	}
	if d.phaseMenu != nil && notSingleMeal(s.Plan) {
		return clarify(phaseSingleMeal), nil
	}
	now := d.memory.now.In(campusTime)
	tag = now.Format(time.DateOnly) + "/" + tag
	if confirm && offered == tag {
		s.At = now
		if hour, ok := mealHours[s.Meal]; ok {
			s.At = time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 0, 0, campusTime)
		}
		d.memory.state = s
		d.memory.resumed = true
		return nil, nil
	}
	parts := []string{s.At.In(campusTime).Format("1月2日 15:04")}
	if s.Meal != "" {
		parts = append(parts, map[string]string{"breakfast": "早餐", "lunch": "午餐", "dinner": "晚餐"}[s.Meal])
	}
	if s.Keyword != "" {
		parts = append(parts, s.Keyword)
	}
	if s.Budget != nil {
		parts = append(parts, fmt.Sprintf("最多%g元", *s.Budget))
	}
	if s.Preference != "" {
		parts = append(parts, "偏好"+s.Preference)
	}
	parts = append(parts, s.Exclusions...)
	if s.Plan != nil && s.Plan.Count > 0 {
		parts = append(parts, fmt.Sprintf("%d份", s.Plan.Count))
		parts = append(parts, s.Plan.Foods...)
		if s.Plan.SameStore {
			parts = append(parts, "同一家店")
		}
	}
	a := clarify("上次是" + strings.Join(parts, "，") + "。要按今天的菜单沿用这些条件并跳过已展示的菜吗？可以回复“确认沿用”。")
	a.ResumeOffer = tag
	return a, nil
}
