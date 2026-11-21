package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

// Match a complete location question so extra conditions are never silently dropped.
var secondCardLocation = regexp.MustCompile(`^第[二2](?:个|道)(?:菜)?在哪(?:里|儿)?[？?。]?$`)

func (a *answer) locateSecondCard(ctx context.Context, db *sql.DB, in Request) error {
	emit(in, Progress, "正在查看本会话最近一次推荐的第二张卡片。")
	raw, err := conversation.LatestRecommendation(ctx, db, in.UserID, in.ConversationID)
	if err != nil {
		return err
	}
	a.Kind = "clarification"
	if raw == nil {
		a.say(in, "这个会话还没有推荐记录。你想先找哪一餐？")
		return nil
	}
	var snapshot struct {
		Cards []card `json:"cards"`
	}
	if err := json.Unmarshal(raw, &snapshot); err != nil {
		return err
	}
	if len(snapshot.Cards) < 2 {
		a.say(in, "最近一次推荐里没有第二道菜。你想问哪道菜的位置？")
		return nil
	}
	item := snapshot.Cards[1]
	a.Kind = "answer"
	text := fmt.Sprintf("上次推荐的第二道是%s的「%s」。", item.Restaurant, item.Name)
	if item.Location == nil || strings.TrimSpace(*item.Location) == "" {
		text += "当时的菜单没有记录具体位置。"
	} else {
		text += "当时记录的位置是" + strings.TrimSpace(*item.Location) + "。"
	}
	a.say(in, text)
	return nil
}
