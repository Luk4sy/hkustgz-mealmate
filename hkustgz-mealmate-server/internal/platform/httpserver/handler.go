// Package httpserver contains HTTP transport wiring, separate from domain logic.
package httpserver

import (
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net/http"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/agent"
)

// Handler owns the background work started by its routes.
type Handler struct {
	http.Handler
	turns *turnExecutor
}

// Close stops admission and waits for running turns to persist their outcome.
func (h *Handler) Close() { h.turns.close() }

func NewHandler(db *sql.DB) *Handler {
	return NewHandlerWithRunner(db, agent.FixedReply)
}

func NewHandlerWithRunner(db *sql.DB, run agent.Runner) *Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","service":"mealmate-server"}`))
	})
	mux.HandleFunc("GET /api/v1/foods", foodSearch(db))
	mux.HandleFunc("GET /api/v1/foods/{id}", foodDetail(db))
	mux.HandleFunc("GET /api/v1/restaurants/{id}/menu", restaurantMenu(db))
	turns := newTurnExecutor(db, run)
	a := &accounts{db: db, turns: turns}
	mux.HandleFunc("POST /api/v1/auth/login", a.login)
	mux.HandleFunc("GET /api/v1/me/profile", a.profile)
	mux.HandleFunc("PUT /api/v1/me/profile", a.profile)
	mux.HandleFunc("GET /api/v1/me/food-feedback", a.foodFeedback)
	mux.HandleFunc("PUT /api/v1/me/food-feedback/{food_id}", a.foodFeedback)
	mux.HandleFunc("GET /api/v1/conversations", a.conversations)
	mux.HandleFunc("POST /api/v1/conversations", a.conversations)
	mux.HandleFunc("GET /api/v1/me/meal-choices", a.listChoices)
	mux.HandleFunc("POST /api/v1/me/meal-choices", a.mealChoices)
	mux.HandleFunc("GET /api/v1/me/meal-choices/{id}", a.mealChoices)
	mux.HandleFunc("DELETE /api/v1/me/meal-choices/{id}", a.mealChoices)
	a.registerMessageRoutes(mux)
	return &Handler{Handler: mux, turns: turns}
}

func writeAPIError(w http.ResponseWriter, status int, code, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"request_id": rand.Text(), "error": map[string]string{"code": code, "message": message}})
}
