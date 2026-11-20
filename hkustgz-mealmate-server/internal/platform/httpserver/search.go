package httpserver

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

// time.Parse also accepts single-digit hours, comma fractions, and offset overflow.
var searchTimestamp = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?(Z|[+-]([01][0-9]|2[0-3]):[0-5][0-9])$`)

func foodSearch(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		params, err := url.ParseQuery(r.URL.RawQuery)
		if err != nil || len(params["budget_yuan"]) != 1 || len(params["q"]) > 1 || len(params["at"]) > 1 {
			writeFoodError(w, 400, "invalid_query", "请提供一个预算，查询参数不能重复")
			return
		}
		budget, ok := menu.ParseBudgetYuan(params.Get("budget_yuan"))
		if !ok {
			writeFoodError(w, 400, "invalid_query", "预算须为非负元价，最多两位小数")
			return
		}
		at := time.Now()
		if params.Has("at") {
			raw := params.Get("at")
			at, err = time.Parse(time.RFC3339, raw)
			if err != nil || !searchTimestamp.MatchString(raw) {
				writeFoodError(w, 400, "invalid_query", "查询时间须为带时区的 RFC3339 时间")
				return
			}
		}
		results, err := menu.SearchOpenWithinBudget(r.Context(), db, params.Get("q"), at, budget)
		if err != nil {
			writeFoodError(w, 503, "menu_unavailable", "暂时无法读取菜单")
			return
		}
		items := make([]map[string]any, 0, len(results))
		for _, item := range results {
			items = append(items, foodResponse(item))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	}
}
