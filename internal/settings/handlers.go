package settings

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/doenikoe/trudesk/internal/auth"
)

// Handler exposes Admin master data & system settings endpoints under /admin/settings.
type Handler struct {
	svc    *Service
	sender auth.EmailSender
}

// NewHandler constructs a settings HTTP handler.
func NewHandler(svc *Service, sender auth.EmailSender) *Handler {
	return &Handler{svc: svc, sender: sender}
}

// Router mounts all /admin/settings routes restricted strictly to Admin users.
func (h *Handler) Router() http.Handler {
	r := chi.NewRouter()
	r.Use(auth.RequireAdmin())

	// Ticket Types
	r.Get("/types", h.listTypes)
	r.Post("/types", h.createType)
	r.Delete("/types/{id}", h.deleteType)

	// Ticket Priorities
	r.Get("/priorities", h.listPriorities)
	r.Post("/priorities", h.createPriority)
	r.Delete("/priorities/{id}", h.deletePriority)

	// Ticket Statuses
	r.Get("/statuses", h.listStatuses)
	r.Post("/statuses", h.createStatus)
	r.Delete("/statuses/{id}", h.deleteStatus)

	// Tags
	r.Get("/tags", h.listTags)
	r.Post("/tags", h.createTag)
	r.Delete("/tags/{id}", h.deleteTag)

	// General & SMTP Settings
	r.Get("/general", h.getGeneral)
	r.Put("/general", h.saveGeneral)
	r.Get("/smtp", h.getSMTP)
	r.Put("/smtp", h.saveSMTP)
	r.Post("/smtp/test", h.sendTestEmail)

	return r
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeServiceError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidInput):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrInUse):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
	}
}

func (h *Handler) listTypes(w http.ResponseWriter, r *http.Request) {
	items, err := h.svc.ListTicketTypes(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) createType(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name      string `json:"name"`
		IsDefault bool   `json:"is_default"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	item, err := h.svc.CreateTicketType(r.Context(), in.Name, in.IsDefault)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (h *Handler) deleteType(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteTicketType(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listPriorities(w http.ResponseWriter, r *http.Request) {
	items, err := h.svc.ListTicketPriorities(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) createPriority(w http.ResponseWriter, r *http.Request) {
	var in TicketPriority
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	item, err := h.svc.CreateTicketPriority(r.Context(), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (h *Handler) deletePriority(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteTicketPriority(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listStatuses(w http.ResponseWriter, r *http.Request) {
	items, err := h.svc.ListTicketStatuses(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) createStatus(w http.ResponseWriter, r *http.Request) {
	var in TicketStatus
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	item, err := h.svc.CreateTicketStatus(r.Context(), in)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (h *Handler) deleteStatus(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteTicketStatus(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listTags(w http.ResponseWriter, r *http.Request) {
	items, err := h.svc.ListTags(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) createTag(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	item, err := h.svc.CreateTag(r.Context(), in.Name)
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

func (h *Handler) deleteTag(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DeleteTag(r.Context(), chi.URLParam(r, "id")); err != nil {
		writeServiceError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) getGeneral(w http.ResponseWriter, r *http.Request) {
	cfg, err := h.svc.GetGeneralSettings(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (h *Handler) saveGeneral(w http.ResponseWriter, r *http.Request) {
	var cfg GeneralSettings
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if err := h.svc.SaveGeneralSettings(r.Context(), cfg); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func (h *Handler) getSMTP(w http.ResponseWriter, r *http.Request) {
	cfg, err := h.svc.GetSMTPSettings(r.Context())
	if err != nil {
		writeServiceError(w, err)
		return
	}
	// Never return stored SMTP password in GET responses.
	cfg.Password = ""
	writeJSON(w, http.StatusOK, cfg)
}

func (h *Handler) saveSMTP(w http.ResponseWriter, r *http.Request) {
	var cfg SMTPSettings
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if err := h.svc.SaveSMTPSettings(r.Context(), cfg); err != nil {
		writeServiceError(w, err)
		return
	}
	cfg.Password = ""
	writeJSON(w, http.StatusOK, cfg)
}

func (h *Handler) sendTestEmail(w http.ResponseWriter, r *http.Request) {
	var in struct {
		To string `json:"to"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	if err := h.svc.SendTestEmail(r.Context(), h.sender, in.To); err != nil {
		writeServiceError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "sent"})
}
