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

func (a *accounts) mealChoices(w http.ResponseWriter, r *http.Request) {
	owner := a.authenticatedUser(w, r)
	if owner == "" {
		return
	}
	if r.URL.RawQuery != "" {
		writeAPIError(w, 400, "invalid_input", "用餐选择无需查询参数")
		return
	}
	var result feedback.Choice
	var err error
	status := http.StatusOK
	switch r.Method {
	case http.MethodPost:
		var in feedback.ChoiceInput
		if !readAccountJSON(w, r, &in) {
			return
		}
		if strings.TrimSpace(in.ClientID) == "" || strings.TrimSpace(in.FoodID) == "" || strings.TrimSpace(in.VariantID) == "" {
			writeAPIError(w, 400, "invalid_input", "请提供选择请求、菜品和规格的编号")
			return
		}
		var created bool
		result, created, err = feedback.CreateChoice(r.Context(), a.db, owner, in)
		if created {
			status = http.StatusCreated
		}
	case http.MethodDelete:
		err = feedback.DeleteChoice(r.Context(), a.db, owner, r.PathValue("id"))
		status = http.StatusNoContent
	default: // GET and its implicit HEAD route.
		result, err = feedback.ReadChoice(r.Context(), a.db, owner, r.PathValue("id"))
	}
	if err != nil {
		writeChoiceError(w, err)
		return
	}
	w.WriteHeader(status)
	if status != http.StatusNoContent {
		_ = json.NewEncoder(w).Encode(result)
	}
}

func writeChoiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, feedback.ErrFoodNotFound):
		writeAPIError(w, 404, "food_not_found", "找不到该菜品")
	case errors.Is(err, feedback.ErrVariantNotFound):
		writeAPIError(w, 404, "variant_not_found", "找不到该规格")
	case errors.Is(err, feedback.ErrInvalidVariant):
		writeAPIError(w, 400, "invalid_variant", "该规格不属于所选菜品")
	case errors.Is(err, feedback.ErrChoiceConflict):
		writeAPIError(w, 409, "idempotency_conflict", "此请求编号已用于另一项选择")
	case errors.Is(err, feedback.ErrChoiceDeleted):
		writeAPIError(w, 409, "choice_deleted", "这条选择已撤销")
	case errors.Is(err, sql.ErrNoRows):
		writeAPIError(w, 404, "choice_not_found", "找不到该用餐选择")
	default:
		writeAPIError(w, 503, "choice_unavailable", "暂时无法访问用餐选择")
	}
}

func (a *accounts) listChoices(w http.ResponseWriter, r *http.Request) {
	owner := a.authenticatedUser(w, r)
	if owner == "" {
		return
	}
	params, err := url.ParseQuery(r.URL.RawQuery)
	limit, ok := pageLimit(params)
	if err != nil || !ok {
		writeAPIError(w, 400, "invalid_input", "分页参数无效")
		return
	}
	page, err := feedback.ListChoices(r.Context(), a.db, owner, params.Get("cursor"), limit)
	if errors.Is(err, sql.ErrNoRows) {
		writeAPIError(w, 400, "invalid_cursor", "分页位置无效")
		return
	}
	if err != nil {
		writeChoiceError(w, err)
		return
	}
	_ = json.NewEncoder(w).Encode(page)
}
