package backup

import (
	"fmt"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/doenikoe/trudesk/internal/auth"
)

// Handler exposes Admin-only data export and backup archive endpoints under /admin/backups.
type Handler struct {
	svc *Service
}

// NewHandler constructs a backup HTTP handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// AdminRouter mounts backup/export endpoints strictly behind RequireAdmin().
func (h *Handler) AdminRouter() http.Handler {
	r := chi.NewRouter()
	r.Use(auth.RequireAdmin())
	r.Get("/tickets.json", h.exportTicketsJSON)
	r.Get("/tickets.csv", h.exportTicketsCSV)
	r.Get("/archive.zip", h.downloadArchive)
	return r
}

func (h *Handler) exportTicketsJSON(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	ts := time.Now().UTC().Format("20060102-150405")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="tickets-%s.json"`, ts))
	w.Header().Set("X-Content-Type-Options", "nosniff")

	count, err := h.svc.ExportTicketsJSON(r.Context(), w)
	if err != nil {
		h.svc.logger.Error("ticket JSON export failed", "actor_id", user.ID, "error", err)
		return
	}
	h.svc.logger.Info("ticket JSON export completed", "actor_id", user.ID, "rows", count)
}

func (h *Handler) exportTicketsCSV(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	ts := time.Now().UTC().Format("20060102-150405")
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="tickets-%s.csv"`, ts))
	w.Header().Set("X-Content-Type-Options", "nosniff")

	count, err := h.svc.ExportTicketsCSV(r.Context(), w)
	if err != nil {
		h.svc.logger.Error("ticket CSV export failed", "actor_id", user.ID, "error", err)
		return
	}
	h.svc.logger.Info("ticket CSV export completed", "actor_id", user.ID, "rows", count)
}

func (h *Handler) downloadArchive(w http.ResponseWriter, r *http.Request) {
	user, _ := auth.UserFromContext(r.Context())
	ts := time.Now().UTC().Format("20060102-150405")
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="trudesk-backup-%s.zip"`, ts))
	w.Header().Set("X-Content-Type-Options", "nosniff")

	manifest, err := h.svc.WriteArchiveZip(r.Context(), w)
	if err != nil {
		h.svc.logger.Error("backup archive export failed", "actor_id", user.ID, "error", err)
		return
	}
	h.svc.logger.Info("backup archive downloaded", "actor_id", user.ID, "counts", manifest.Counts)
}
