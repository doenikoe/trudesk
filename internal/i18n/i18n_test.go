package i18n

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLoadDefaultAndTranslate(t *testing.T) {
	cat, err := LoadDefault()
	if err != nil {
		t.Fatalf("LoadDefault failed: %v", err)
	}

	locales := cat.AvailableLocales()
	if len(locales) != 1 || locales[0] != "en" {
		t.Fatalf("MVP should expose only [en], got %v", locales)
	}

	if got := cat.T("en", "app.name"); got != "Trudesk Go" {
		t.Fatalf("T(en, app.name) = %q, want Trudesk Go", got)
	}

	// Unknown locale falls back to en
	if got := cat.T("id", "nav.tickets"); got != "Tickets" {
		t.Fatalf("fallback T(id, nav.tickets) = %q, want Tickets", got)
	}

	// Missing key returns the key itself
	if got := cat.T("en", "missing.key"); got != "missing.key" {
		t.Fatalf("missing key = %q, want missing.key", got)
	}
}

func TestResolveLocalePrecedenceAndMiddleware(t *testing.T) {
	cat, err := LoadDefault()
	if err != nil {
		t.Fatalf("LoadDefault failed: %v", err)
	}

	// Unpopulated locale ("id") is ignored and resolves to "en"
	if got := cat.ResolveLocale("id", "fr", "de-DE,de;q=0.9", "en"); got != "en" {
		t.Fatalf("expected unpopulated locales to fall back to en, got %q", got)
	}

	// Middleware attaches resolved locale into context
	mw := cat.Middleware("en", nil)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if loc := LocaleFromContext(r.Context()); loc != "en" {
			t.Errorf("LocaleFromContext = %q, want en", loc)
		}
		if got := cat.Translate(r.Context(), "common.save"); got != "Save" {
			t.Errorf("Translate(common.save) = %q, want Save", got)
		}
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	// Context without middleware defaults cleanly to "en"
	if loc := LocaleFromContext(context.Background()); loc != "en" {
		t.Fatalf("empty context locale = %q, want en", loc)
	}
}
