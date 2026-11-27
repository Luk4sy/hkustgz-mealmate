package agent

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"trpc.group/trpc-go/trpc-agent-go/model"
)

// Reserve once at the SDK model boundary, outside the transport's retries.
type turnBudgetModel struct {
	model.Model
	budget *TurnBudget
	stop   context.CancelCauseFunc
}

func (m *turnBudgetModel) GenerateContent(ctx context.Context, req *model.Request) (<-chan *model.Response, error) {
	if err := m.budget.reserve(ctx, budgetModel); err != nil {
		m.stop(err)
		return nil, err
	}
	stream, err := m.Model.GenerateContent(ctx, req)
	if err != nil {
		m.stop(err)
	}
	return stream, err
}

type deepSeekChat struct{ model.Model }

func deepSeekRequest(req *model.Request) *model.Request {
	copy := *req
	copy.Stream = true
	if n := len(req.Messages); n > 0 {
		last := req.Messages[n-1]
		if last.Role == model.RoleTool && last.ToolName == "search_menu" && isMenuReceipt(last.Content) {
			copy.ExtraFields = maps.Clone(req.ExtraFields)
			if copy.ExtraFields == nil {
				copy.ExtraFields = map[string]any{}
			}
			copy.ExtraFields["response_format"] = map[string]string{"type": "json_object"}
		}
	}
	return &copy
}
func isMenuReceipt(text string) bool {
	var receipt struct{ Status string }
	if json.Unmarshal([]byte(text), &receipt) == nil && receipt.Status != "" {
		switch receipt.Status {
		case toolSuccess, toolPartial, toolEmpty, toolClarify, toolConflict:
			return true
		}
	}
	var legacy []option
	return json.Unmarshal([]byte(text), &legacy) == nil && len(legacy) != 0
}

// Reject mixed menu tool calls and proposals before the SDK can execute them.
type phaseMenuModel struct {
	model.Model
	stop context.CancelCauseFunc
}

func (m phaseMenuModel) GenerateContent(ctx context.Context, req *model.Request) (<-chan *model.Response, error) {
	stream, err := m.Model.GenerateContent(ctx, req)
	if err != nil {
		return nil, err
	}
	inMenu := slices.ContainsFunc(req.Messages, func(msg model.Message) bool {
		return msg.Role == model.RoleTool && msg.ToolName == "search_menu"
	})
	out := make(chan *model.Response)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case rsp, ok := <-stream:
				if !ok {
					return
				}
				if rsp != nil && slices.ContainsFunc(rsp.Choices, func(c model.Choice) bool {
					msg := c.Message
					search := slices.ContainsFunc(msg.ToolCalls, func(call model.ToolCall) bool { return call.Function.Name == "search_menu" })
					return len(msg.ToolCalls) > 0 && (inMenu || search) && (len(msg.ToolCalls) != 1 || strings.TrimSpace(msg.Content) != "")
				}) {
					m.stop(errors.New("expected a single menu tool call without a final proposal"))
					return
				}
				select {
				case out <- rsp:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}

func (d deepSeekChat) GenerateContent(ctx context.Context, req *model.Request) (<-chan *model.Response, error) {
	// Only complete provider messages may reach tRPC's tool executor. The
	// adapter can aggregate a partial sentence on EOF without a finish reason.
	stream, err := d.Model.GenerateContent(ctx, deepSeekRequest(req))
	if err != nil {
		return nil, err
	}
	var completed *model.Response
readStream:
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case frame, ok := <-stream:
			if !ok {
				break readStream
			}
			if frame == nil || frame.IsPartial {
				continue
			}
			if frame.Error != nil {
				return nil, errors.New("provider stream failed")
			}
			completed = frame
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if completed == nil || len(completed.Choices) != 1 {
		return nil, errors.New("missing provider completion")
	}
	choice := completed.Choices[0]
	expected := "stop"
	if len(choice.Message.ToolCalls) > 0 {
		expected = "tool_calls"
	}
	if choice.FinishReason == nil || *choice.FinishReason != expected {
		return nil, errors.New("incomplete provider stream")
	}
	out := make(chan *model.Response, 1)
	out <- completed
	close(out)
	return out, nil
}

// Restore public conversation messages in their original roles on every model
// request in the current tool loop. Tool IDs and reasoning remain turn-local.
type dialogueHistory struct {
	model.Model
	turns []conversation.DialogTurn
}

func (h *dialogueHistory) GenerateContent(ctx context.Context, req *model.Request) (<-chan *model.Response, error) {
	at := slices.IndexFunc(req.Messages, func(m model.Message) bool { return m.Role == model.RoleUser })
	if at < 0 || len(h.turns) == 0 {
		return h.Model.GenerateContent(ctx, req)
	}
	messages := make([]model.Message, 0, len(req.Messages)+len(h.turns)*2)
	messages = append(messages, req.Messages[:at]...)
	for _, t := range h.turns {
		messages = append(messages, model.NewUserMessage(t.User), model.NewAssistantMessage(t.Reply))
	}
	copy := *req
	copy.Messages = append(messages, req.Messages[at:]...)
	return h.Model.GenerateContent(ctx, &copy)
}
