package httpapi

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runs"
	rt "github.com/Luk4sy/hkustgz-mealmate/hkustgz-mealmate-server/internal/v2/runtime"
)

// DevelopmentHandler exposes the Calculator's opt-in loopback routes.
func DevelopmentHandler(m *runs.Manager, token string) http.Handler {
	return developmentHandler(m, token, false)
}

// CatalogHandler adds conversation discovery for the local dining workspace.
func CatalogHandler(m *runs.Manager, token string) http.Handler {
	return developmentHandler(m, token, true)
}

func developmentHandler(m *runs.Manager, token string, dining bool) http.Handler {
	const owner = "local-developer"
	mux := http.NewServeMux()
	if dining {
		mux.HandleFunc("GET /api/v2/conversations", func(w http.ResponseWriter, r *http.Request) {
			items, err := m.ConversationSummaries(r.Context(), owner)
			respond(w, 200, map[string]any{"conversations": items}, err)
		})
		mux.HandleFunc("GET /api/v2/conversations/{c}", func(w http.ResponseWriter, r *http.Request) {
			item, err := m.ConversationSummary(r.Context(), owner, r.PathValue("c"))
			respond(w, 200, item, err)
		})
	}
	mux.HandleFunc("POST /api/v2/conversations", func(w http.ResponseWriter, r *http.Request) {
		id, err := m.Conversation(r.Context(), owner)
		respond(w, 201, map[string]string{"id": id}, err)
	})
	mux.HandleFunc("POST /api/v2/conversations/{c}/runs", func(w http.ResponseWriter, r *http.Request) {
		var cmd struct {
			ID   string `json:"client_message_id"`
			Text string `json:"text"`
		}
		if !decode(w, r, &cmd, func() bool { return valid(cmd.ID, cmd.Text) }) {
			return
		}
		s, err := m.Start(r.Context(), owner, r.PathValue("c"), cmd.ID, cmd.Text)
		respond(w, 202, map[string]any{"run_id": s.ID, "status": s.Status, "events_url": "/api/v2/runs/" + s.ID + "/events"}, err)
	})
	mux.HandleFunc("GET /api/v2/runs/{id}", func(w http.ResponseWriter, r *http.Request) {
		s, err := m.Snapshot(r.Context(), owner, r.PathValue("id"))
		respond(w, 200, s, err)
	})
	mux.HandleFunc("GET /api/v2/conversations/{c}/requests/{client}", func(w http.ResponseWriter, r *http.Request) {
		s, err := m.Locate(r.Context(), owner, r.PathValue("c"), r.PathValue("client"))
		respond(w, 200, s, err)
	})
	mux.HandleFunc("GET /api/v2/conversations/{c}/messages", func(w http.ResponseWriter, r *http.Request) {
		v, err := m.History(r.Context(), owner, r.PathValue("c"))
		respond(w, 200, map[string]any{"messages": v}, err)
	})
	mux.HandleFunc("POST /api/v2/runs/{id}/inputs", func(w http.ResponseWriter, r *http.Request) {
		var cmd struct {
			ID   string `json:"client_input_id"`
			Text string `json:"text"`
		}
		if !decode(w, r, &cmd, func() bool { return valid(cmd.ID, cmd.Text) }) {
			return
		}
		s, err := m.Append(r.Context(), owner, r.PathValue("id"), cmd.ID, cmd.Text)
		respond(w, 202, s, err)
	})
	mux.HandleFunc("POST /api/v2/runs/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		s, err := m.Cancel(r.Context(), owner, r.PathValue("id"))
		respond(w, 200, s, err)
	})
	mux.HandleFunc("GET /api/v2/runs/{id}/events", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		cursor := r.Header.Get("Last-Event-ID")
		if cursor == "" {
			cursor = r.URL.Query().Get("after")
		}
		after := 0
		if cursor != "" {
			var err error
			after, err = strconv.Atoi(cursor)
			if err != nil || after < 0 {
				respond(w, 400, nil, rt.Fault("invalid_input"))
				return
			}
		}
		flush, ok := w.(http.Flusher)
		if !ok {
			respond(w, 500, nil, errors.New("stream unavailable"))
			return
		}
		if _, err := m.Snapshot(r.Context(), owner, id); err != nil {
			respond(w, 0, nil, err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		flush.Flush()
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			events, err := m.Events(r.Context(), owner, id, after)
			if err != nil {
				return
			}
			for _, e := range events {
				if _, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", e.Seq, e.Kind, e.Data); err != nil {
					return
				}
				flush.Flush()
				after = e.Seq
				if e.Kind == "done" {
					return
				}
			}
			if len(events) == 0 {
				snap, err := m.Snapshot(r.Context(), owner, id)
				if err != nil {
					return
				}
				if snap.Status != "running" { // Close only after fetching events committed with that terminal.
					remaining, err := m.Events(r.Context(), owner, id, after)
					if err != nil || len(remaining) == 0 {
						return
					}
					continue
				}
			}
			select {
			case <-r.Context().Done():
				return
			case <-ticker.C:
			}
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			respond(w, 401, map[string]string{"code": "unauthorized"}, nil)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
func valid(id, text string) bool {
	return strings.TrimSpace(id) != "" && len(id) <= 128 && strings.TrimSpace(text) != "" && len(text) <= 16384
}
func decode(w http.ResponseWriter, r *http.Request, dst any, valid func() bool) bool {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
	decoder.DisallowUnknownFields()
	if decoder.Decode(dst) != nil || decoder.Decode(new(any)) != io.EOF || !valid() {
		respond(w, 400, map[string]string{"code": "invalid_input"}, nil)
		return false
	}
	return true
}
func respond(w http.ResponseWriter, status int, v any, err error) {
	if err != nil {
		code := rt.Code(err)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			status, code = 404, "not_found"
		case code == "settlement_pending" || code == "admission_pending":
			status = http.StatusServiceUnavailable
			w.Header().Set("Retry-After", "1")
		case code == "invalid_input":
			status = 400
		case code == "id_conflict" || code == "run_closed" || code == "conversation_busy":
			status = 409
		default:
			status = 503
		}
		v = map[string]string{"code": code}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
