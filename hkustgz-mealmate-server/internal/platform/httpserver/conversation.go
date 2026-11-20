package httpserver

import (
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/conversation"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func (a *accounts) conversations(w http.ResponseWriter, r *http.Request) {
	owner := a.authenticatedUser(w, r)
	if owner == "" {
		return
	}
	params, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeAPIError(w, 400, "invalid_input", "查询参数无效")
		return
	}
	if r.Method == http.MethodPost {
		// Creation accepts no options: an empty body or an empty JSON object.
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
		var fields map[string]json.RawMessage
		if err != nil || len(params) > 0 || (strings.TrimSpace(string(data)) != "" && (json.Unmarshal(data, &fields) != nil || fields == nil || len(fields) > 0)) {
			writeAPIError(w, 400, "invalid_input", "创建空会话无需参数")
			return
		}
		item, err := conversation.Create(r.Context(), a.db, owner)
		if err != nil {
			writeAPIError(w, 503, "conversation_unavailable", "暂时无法创建会话")
			return
		}
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(item)
		return
	}
	limit, ok := pageLimit(params)
	if !ok {
		writeAPIError(w, 400, "invalid_input", "分页参数无效，每页数量应为 1 至 100")
		return
	}
	page, err := conversation.List(r.Context(), a.db, owner, params.Get("cursor"), limit)
	if errors.Is(err, sql.ErrNoRows) {
		writeAPIError(w, 400, "invalid_cursor", "分页位置无效")
		return
	}
	if err != nil {
		writeAPIError(w, 503, "conversation_unavailable", "暂时无法读取会话")
		return
	}
	_ = json.NewEncoder(w).Encode(page)
}

func pageLimit(params url.Values) (int, bool) {
	var err error
	limit := 20
	for key, values := range params {
		if (key != "limit" && key != "cursor") || len(values) != 1 || values[0] == "" {
			return 0, false
		}
	}
	if params.Has("limit") {
		limit, err = strconv.Atoi(params.Get("limit"))
		if err != nil || limit < 1 || limit > 100 {
			return 0, false
		}
	}
	return limit, true
}
