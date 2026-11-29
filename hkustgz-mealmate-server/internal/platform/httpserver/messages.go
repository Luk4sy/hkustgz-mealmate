package httpserver

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"net/http"
	"net/url"
	"strings"

	"unicode/utf8"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
)

func (a *accounts) registerMessageRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/conversations/{id}/messages", a.sendMessage)
	mux.HandleFunc("GET /api/v1/conversations/{id}/messages", a.messageHistory)
	mux.HandleFunc("GET /api/v1/conversations/{id}/requests/{client}", a.lookupTurn)
}

func turnError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sql.ErrNoRows):
		writeAPIError(w, 404, "not_found", "未找到会话或请求")
	case errors.Is(err, conversation.ErrCardReference):
		writeAPIError(w, 400, "invalid_card_reference", "该卡片与所选餐厅、菜品或规格不匹配")
	case errors.Is(err, conversation.ErrConflict):
		writeAPIError(w, 409, "idempotency_conflict", "同一消息编号已用于其他内容")
	case errors.Is(err, conversation.ErrBusy):
		writeAPIError(w, 409, "conversation_busy", "请等待当前回复完成")
	case errors.Is(err, conversation.ErrCursor):
		writeAPIError(w, 400, "invalid_cursor", "分页位置无效")
	default:
		writeAPIError(w, 503, "conversation_unavailable", "暂时无法读取或保存对话")
	}
}
func (a *accounts) lookupTurn(w http.ResponseWriter, r *http.Request) {
	owner := a.authenticatedUser(w, r)
	if owner == "" {
		return
	}
	t, err := conversation.LookupTurn(r.Context(), a.db, owner, r.PathValue("id"), r.PathValue("client"))
	if err != nil {
		turnError(w, err)
		return
	}
	_ = json.NewEncoder(w).Encode(t)
}
func (a *accounts) messageHistory(w http.ResponseWriter, r *http.Request) {
	owner := a.authenticatedUser(w, r)
	if owner == "" {
		return
	}
	params, err := url.ParseQuery(r.URL.RawQuery)
	limit, ok := pageLimit(params)
	if err != nil || !ok {
		writeAPIError(w, 400, "invalid_input", "分页参数无效，每页数量应为 1 至 100")
		return
	}
	p, err := conversation.History(r.Context(), a.db, owner, r.PathValue("id"), params.Get("cursor"), limit)
	if err != nil {
		turnError(w, err)
		return
	}
	_ = json.NewEncoder(w).Encode(p)
}
func (a *accounts) sendMessage(w http.ResponseWriter, r *http.Request) {
	owner := a.authenticatedUser(w, r)
	if owner == "" {
		return
	}
	var input struct {
		CardRef *conversation.CardRef `json:"card_ref"`
		Client  string                `json:"client_message_id"`
		Text    string                `json:"text"`
	}
	if !readAccountJSON(w, r, &input) {
		return
	}
	// A lookup URL cannot reliably address a whole dot segment.
	if input.Client == "." || input.Client == ".." {
		writeAPIError(w, 400, "invalid_input", "消息编号不能是 . 或 ..")
		return
	}
	if strings.TrimSpace(input.Client) == "" || utf8.RuneCountInString(input.Client) > 128 || strings.TrimSpace(input.Text) == "" || utf8.RuneCountInString(input.Text) > 4000 {
		writeAPIError(w, 400, "invalid_input", "请提供消息编号和正文，正文最多 4000 字")
		return
	}
	t, subscription, err := a.turns.submitCard(r.Context(), owner, r.PathValue("id"), input.Client, input.Text, input.CardRef)
	if err != nil {
		turnError(w, err)
		return
	}
	if subscription == nil {
		_ = json.NewEncoder(w).Encode(t)
		return
	}
	var streamOutcome priceStreamOutcome
	defer func() { subscription.price.finishStream(streamOutcome) }()
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("X-Accel-Buffering", "no")
	send := func(name string, data any) error {
		b, err := json.Marshal(data)
		if err != nil {
			return err
		}
		if _, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", name, b); err != nil {
			return err
		}
		return http.NewResponseController(w).Flush()
	}
	if err := send("accepted", map[string]string{"request_id": t.RequestID, "user_message_id": t.UserMessage, "assistant_message_id": t.AssistantMessage}); err != nil {
		return
	}
	var preview strings.Builder
stream:
	for {
		select {
		case <-r.Context().Done():
			return
		case update, ok := <-subscription.updates:
			if !ok {
				break stream
			}
			if update.Name == "text_delta" {
				preview.WriteString(update.Text)
			}
			if err := send(update.Name, update); err != nil {
				return
			}
		}
	}
	// Stream only a committed terminal state; lookup and history expose the same data.
	t, err = conversation.LookupTurn(r.Context(), a.db, owner, r.PathValue("id"), input.Client)
	if err != nil {
		return
	}
	streamOutcome.status = t.Status
	switch t.Status {
	case "completed":
		var committed struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(t.Result, &committed) == nil {
			if suffix, ok := strings.CutPrefix(committed.Text, preview.String()); ok && suffix != "" {
				committed.Text = suffix
				streamOutcome.committedDeltaAttempted = true
				if err = send("text_delta", committed); err != nil {
					return
				}
				streamOutcome.committedDeltaWritten = true
			}
		}
		streamOutcome.terminal = "result"
		streamOutcome.terminalAttempted = true
		err = send(streamOutcome.terminal, t.Result)
	case "failed":
		streamOutcome.terminal = "error"
		streamOutcome.terminalAttempted = true
		err = send(streamOutcome.terminal, t.Error)
	default:
		return
	}
	if err == nil {
		streamOutcome.terminalWritten = true
		streamOutcome.doneAttempted = true
		streamOutcome.doneWritten = send("done", map[string]string{"status": t.Status}) == nil
	}
}
