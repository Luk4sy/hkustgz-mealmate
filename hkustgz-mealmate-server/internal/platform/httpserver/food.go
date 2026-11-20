package httpserver

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/menu"
)

func foodDetail(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		detail, err := menu.ReadDetail(r.Context(), db, r.PathValue("id"))
		if err != nil {
			status, code, message := http.StatusServiceUnavailable, "menu_unavailable", "暂时无法读取菜单"
			if errors.Is(err, sql.ErrNoRows) {
				status, code, message = http.StatusNotFound, "food_not_found", "未找到这道菜"
			}
			writeFoodError(w, status, code, message)
			return
		}
		_ = json.NewEncoder(w).Encode(foodResponse(detail))
	}
}

func writeFoodError(w http.ResponseWriter, status int, code, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"request_id": rand.Text(), "error": map[string]string{"code": code, "message": message}})
}

func foodResponse(detail menu.Detail) map[string]any {
	variants := make([]menu.Variant, 0, len(detail.Variants))
	for _, v := range detail.Variants {
		if v.Active {
			variants = append(variants, v)
		}
	}
	sources := append(detail.FoodSources, detail.RestaurantSources...)
	return map[string]any{
		"food_id": detail.ID, "food_name": detail.Name, "category": detail.Category, "image_url": detail.ImageURL,
		"restaurant_id": detail.RestaurantID, "restaurant_name": detail.RestaurantName, "location": detail.Location,
		"active": detail.Active, "restaurant_active": detail.RestaurantActive, "review_hold": detail.ReviewHold,
		"currency": "CNY", "variants": variants, "tags": detail.Tags, "sources": sources,
	}
}
