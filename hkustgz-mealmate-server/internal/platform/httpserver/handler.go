// Package httpserver contains HTTP transport wiring, separate from domain logic.
package httpserver

import "net/http"

// NewHandler provides a liveness endpoint, not a database/model readiness check.
func NewHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","service":"mealmate-server"}`))
	})
	return mux
}
