package httpserver

import (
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
			writeAPIError(w, status, code, message)
			return
		}
		_ = json.NewEncoder(w).Encode(foodResponse(detail))
	}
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

func restaurantMenu(db *sql.DB) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		items, err := menu.RestaurantMenu(r.Context(), db, r.PathValue("id"))
		if errors.Is(err, sql.ErrNoRows) {
			writeAPIError(w, 404, "restaurant_not_found", "未找到餐厅")
			return
		}
		if err != nil {
			writeAPIError(w, 503, "menu_unavailable", "暂时无法读取菜单")
			return
		}
		result := make([]map[string]any, 0, len(items))
		for _, item := range items {
			result = append(result, foodResponse(item))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"restaurant_id": r.PathValue("id"), "items": result})
	}
}
