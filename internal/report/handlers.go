package report

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/doenikoe/trudesk/internal/auth"
)

// Handler exposes management dashboard & PDF report endpoints restricted to Admin & Supervisor.
type Handler struct {
	svc *Service
}

// NewHandler constructs a report HTTP handler.
func NewHandler(svc *Service) *Handler {
	return &Handler{svc: svc}
}

// Router mounts /summary and /export.pdf strictly behind Admin/Supervisor RBAC.
func (h *Handler) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(auth.RequireRole("admin", "supervisor"))
	r.Get("/summary", h.summary)
	r.Get("/export.pdf", h.exportPDF)
	return r
}

func parseDateRange(r *http.Request) DateRange {
	var dr DateRange
	q := r.URL.Query()
	if s := strings.TrimSpace(q.Get("from")); s != "" {
		if ts, err := time.Parse("2006-01-02", s); err == nil {
			u := ts.UTC()
			dr.From = &u
		} else if ts, err := time.Parse(time.RFC3339, s); err == nil {
			u := ts.UTC()
			dr.From = &u
		}
	}
	if s := strings.TrimSpace(q.Get("to")); s != "" {
		if ts, err := time.Parse("2006-01-02", s); err == nil {
			u := ts.UTC().Add(23*time.Hour + 59*time.Minute + 59*time.Second)
			dr.To = &u
		} else if ts, err := time.Parse(time.RFC3339, s); err == nil {
			u := ts.UTC()
			dr.To = &u
		}
	}
	return dr
}

func (h *Handler) summary(w http.ResponseWriter, r *http.Request) {
	sum, err := h.svc.GetSummary(r.Context(), parseDateRange(r))
	if err != nil {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "internal server error"})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(sum)
}

func (h *Handler) exportPDF(w http.ResponseWriter, r *http.Request) {
	sum, err := h.svc.GetSummary(r.Context(), parseDateRange(r))
	if err != nil {
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	pdfBytes := RenderPDF(sum)
	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="trudesk-summary-report.pdf"`)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(pdfBytes)
}
