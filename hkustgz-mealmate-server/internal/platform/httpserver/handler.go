// Package httpserver contains HTTP transport wiring, separate from domain logic.
package httpserver

import (
	"database/sql"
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
	return mux
}
