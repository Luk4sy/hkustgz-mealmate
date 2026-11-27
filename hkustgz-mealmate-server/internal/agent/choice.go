package agent

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

var chooseCommand = regexp.MustCompile(`^(?:我)?(?:就吃|就选)\s*第\s*(?:[0-9]+|[零一二两三四五六七八九十]+)\s*(?:个|道|份)(?:菜)?(?:了|吧)?[。！!]*$`)

func (d *modelTurn) chooseCard(ctx context.Context) (answer, error) {
	in := d.meal.in
	clarify := factReply("clarification", "请确认要选哪一张推荐卡片。")
	raw, err := conversation.LatestDisplayedMenu(ctx, d.meal.db, in.UserID, in.ConversationID)
	if err != nil || raw == nil {
		return clarify, err
	}
	var snap answer
	if err = json.Unmarshal(raw, &snap); err != nil {
		return clarify, err
	}
	pos := factPositions(strings.TrimSpace(in.Text), snap.Cards, "snapshot")
	if snap.Kind != "recommendation" || len(pos) != 1 || pos[0] < 1 || pos[0] > len(snap.Cards) {
		return clarify, nil
	}
	c := snap.Cards[pos[0]-1]
	if c.FoodID == "" || c.VariantID == "" || in.CardRef != nil {
		return clarify, nil
	}
	if in.MealSearchChange == nil {
		return answer{}, errors.New("choice transaction missing")
	}
	in.MealSearchChange.SelectServing(c.FoodID, c.VariantID)
	text := "已将" + c.Restaurant + "的「" + c.Name + "」保存到我的选择。"
	a := factReply("answer", text)
	a.awaitCommit = true
	return a, nil
}
