package httpserver

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/feedback"
)

func (a *accounts) foodFeedback(w http.ResponseWriter, r *http.Request) {
	owner := a.authenticatedUser(w, r)
	if owner == "" {
		return
	}
	var state feedback.State
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeAPIError(w, 400, "invalid_input", "查询参数无效")
		return
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		id := params.Get("food_id")
		if len(params) != 1 || len(params["food_id"]) != 1 || strings.TrimSpace(id) == "" {
			writeAPIError(w, 400, "invalid_input", "请提供一个菜品编号")
			return
		}
		state, err = feedback.Read(r.Context(), a.db, owner, id)
	} else {
		if len(params) != 0 {
			writeAPIError(w, 400, "invalid_input", "设置反馈无需查询参数")
			return
		}
		var input map[string]json.RawMessage
		if !readAccountJSON(w, r, &input) {
			return
		}
		var value *string
		if len(input) != 1 || json.Unmarshal(input["value"], &value) != nil || (value != nil && *value != "liked" && *value != "disliked") {
			writeAPIError(w, 400, "invalid_input", "value 须为 liked、disliked 或 null")
			return
		}
		state, err = feedback.Set(r.Context(), a.db, owner, r.PathValue("food_id"), value)
	}
	if errors.Is(err, sql.ErrNoRows) {
		writeAPIError(w, 404, "food_not_found", "找不到该菜品")
		return
	}
	if err != nil {
		writeAPIError(w, 503, "feedback_unavailable", "暂时无法访问菜品反馈")
		return
	}
	_ = json.NewEncoder(w).Encode(state)
}
