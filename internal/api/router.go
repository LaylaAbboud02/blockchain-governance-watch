// Package api implements the REST API's HTTP handlers.
//
// Milestone 1 only provides the public health check. Authentication, crawl,
// document, search and dead-letter endpoints arrive in later milestones.
package api

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// NewRouter returns the API's HTTP handler.
func NewRouter(logger *slog.Logger) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.Recoverer)

	r.Get("/health", healthHandler(logger))
	return r
}

// healthResponse is the body of GET /health. Queue length and active worker
// count (requirement API-8) are added with the queue milestone.
type healthResponse struct {
	Status string `json:"status"`
}

func healthHandler(logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, r, logger, http.StatusOK, healthResponse{Status: "ok"})
	}
}

func writeJSON(w http.ResponseWriter, r *http.Request, logger *slog.Logger, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		logger.Error("writing JSON response failed",
			"path", r.URL.Path, "request_id", middleware.GetReqID(r.Context()), "error", err)
	}
}
