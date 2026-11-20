package httpserver

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/user"
)

type accounts struct {
	turns    *turnExecutor
	db       *sql.DB
	sessions user.Sessions
}

func readAccountJSON(w http.ResponseWriter, r *http.Request, target any) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil || decoder.Decode(new(any)) != io.EOF {
		writeAPIError(w, 400, "invalid_input", "请求内容无效")
		return false
	}
	return true
}

func (a *accounts) login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readAccountJSON(w, r, &input) {
		return
	}
	if input.Username == "" || input.Password == "" {
		writeAPIError(w, 400, "invalid_input", "请填写账号和密码")
		return
	}
	id, err := user.Authenticate(r.Context(), a.db, input.Username, input.Password)
	if errors.Is(err, user.ErrInvalidCredentials) {
		writeAPIError(w, 401, "invalid_credentials", "账号或密码错误")
		return
	}
	if err != nil {
		writeAPIError(w, 503, "account_unavailable", "暂时无法登录")
		return
	}
	token, expires := a.sessions.Issue(id, time.Now().UTC())
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": token, "token_type": "Bearer", "expires_at": expires})
}

func (a *accounts) authenticatedUser(w http.ResponseWriter, r *http.Request) string {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	var id string
	if strings.EqualFold(scheme, "Bearer") {
		id = a.sessions.Lookup(token, time.Now())
	}
	if id == "" {
		writeAPIError(w, 401, "unauthorized", "请重新登录")
		return ""
	}
	if r.URL.Query().Has("user_id") {
		writeAPIError(w, 400, "invalid_input", "只允许访问当前账号的数据")
		return ""
	}
	return id
}

func (a *accounts) profile(w http.ResponseWriter, r *http.Request) {
	id := a.authenticatedUser(w, r)
	if id == "" {
		return
	}
	var result user.Profile
	var err error
	if r.Method == http.MethodPut {
		var input struct {
			Preferences  string `json:"preferences_text"`
			Restrictions string `json:"restrictions_text"`
		}
		if !readAccountJSON(w, r, &input) {
			return
		}
		result, err = user.SaveProfile(r.Context(), a.db, id, input.Preferences, input.Restrictions)
	} else {
		result, err = user.ReadProfile(r.Context(), a.db, id)
	}
	if errors.Is(err, user.ErrInvalidProfile) {
		writeAPIError(w, 400, "invalid_input", "喜好和忌口都须填写，每项最多 2000 字且不可包含空字符")
		return
	}
	if err != nil {
		writeAPIError(w, 503, "profile_unavailable", "暂时无法访问资料")
		return
	}
	_ = json.NewEncoder(w).Encode(result)
}
