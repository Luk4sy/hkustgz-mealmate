// Package httpserver contains HTTP transport wiring, separate from domain logic.
package httpserver

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net/http"
)

// NewHandler wires the liveness and menu endpoints to the shared database.
func NewHandler(db *sql.DB) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","service":"mealmate-server"}`))
	})
	mux.HandleFunc("GET /api/v1/foods", foodSearch(db))
	mux.HandleFunc("GET /api/v1/foods/{id}", foodDetail(db))
	a := &accounts{db: db}
	mux.HandleFunc("POST /api/v1/auth/login", a.login)
	mux.HandleFunc("GET /api/v1/me/profile", a.profile)
	mux.HandleFunc("PUT /api/v1/me/profile", a.profile)
	mux.HandleFunc("GET /api/v1/me/food-feedback", a.foodFeedback)
	mux.HandleFunc("PUT /api/v1/me/food-feedback/{food_id}", a.foodFeedback)
	mux.HandleFunc("GET /api/v1/conversations", a.conversations)
	mux.HandleFunc("POST /api/v1/conversations", a.conversations)
	mux.HandleFunc("POST /api/v1/me/meal-choices", a.mealChoices)
	mux.HandleFunc("GET /api/v1/me/meal-choices/{id}", a.mealChoices)
	mux.HandleFunc("DELETE /api/v1/me/meal-choices/{id}", a.mealChoices)
	a.registerMessageRoutes(mux)
	return mux
}

func writeAPIError(w http.ResponseWriter, status int, code, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"request_id": rand.Text(), "error": map[string]string{"code": code, "message": message}})
}
