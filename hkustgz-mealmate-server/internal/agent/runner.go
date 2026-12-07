// Package agent executes one accepted conversation turn.
package agent

import (
	"context"
	"encoding/json"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

// Update contains only user-facing content. Progress describes an observed action;
// text_delta is a fragment of the verified answer, never provider reasoning.
type Update struct {
	Name string `json:"-"`
	Text string `json:"text"`
}

const (
	Progress  = "progress"
	TextDelta = "text_delta"
)

type Request struct {
	Budget           *TurnBudget
	CardRef          *conversation.CardRef
	UserMessageID    string
	MealSearchChange *conversation.MealSearchChange
	// FinalizeTurn reserves and completes this accepted turn for Phase 1B.
	FinalizeTurn func(context.Context, conversation.TurnVerification) error
	// Emit is synchronous, called in order by the runner before it returns.
	Emit                                    func(Update)
	UserID, ConversationID, RequestID, Text string
}

// Runner must respect cancellation. A runner using FinalizeTurn leaves
// publication to the persisted result instead of returning a second payload.
type Runner func(context.Context, Request) (json.RawMessage, error)

func FixedReply(_ context.Context, in Request) (json.RawMessage, error) {
	const prefix = "测试回复："
	const suffix = "你的消息已保存。"
	if in.Emit != nil {
		in.Emit(Update{Progress, "已记录这条消息，正在生成测试回复。"})
		in.Emit(Update{TextDelta, prefix})
		in.Emit(Update{TextDelta, suffix})
	}
	return json.RawMessage(`{"kind":"answer","text":"` + prefix + suffix + `","cards":[],"alternatives":[],"partial":false,"warnings":[],"sources":[]}`), nil
}
