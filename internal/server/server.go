package server

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/doenikoe/trudesk/internal/config"
	"github.com/doenikoe/trudesk/internal/web/assets"
	"github.com/doenikoe/trudesk/internal/web/templates"
)

// DBPinger abstracts database health checks for testability.
type DBPinger interface {
	Ping(ctx context.Context) error
}

// HealthResponse is the JSON payload returned by GET /healthz.
type HealthResponse struct {
	Status   string `json:"status"`
	Database string `json:"database"`
}

// NewRouter wires up middleware, embedded static assets, healthcheck, and base UI routes.
func NewRouter(cfg config.Config, db DBPinger) http.Handler {
	r := chi.NewRouter()

	r.Use(middleware.Recoverer)
	r.Use(SecurityHeaders(cfg.IsProduction()))

	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		resp := HealthResponse{
			Status:   "ok",
			Database: "not_configured",
		}
		statusCode := http.StatusOK

		if db != nil {
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()

			if err := db.Ping(ctx); err != nil {
				resp.Status = "degraded"
				resp.Database = "unreachable"
				statusCode = http.StatusServiceUnavailable
			} else {
				resp.Database = "ok"
			}
		}

		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(statusCode)
		_ = json.NewEncoder(w).Encode(resp)
	})

	fileServer := http.StripPrefix("/assets/", http.FileServer(http.FS(assets.FS)))
	r.Handle("/assets/*", fileServer)

	r.Get("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = templates.HomePage().Render(r.Context(), w)
	})

	return r
}
