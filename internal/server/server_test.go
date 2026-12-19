package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/doenikoe/trudesk/internal/config"
)

type stubPinger struct {
	err error
}

func (s stubPinger) Ping(_ context.Context) error {
	return s.err
}

func TestHealthz(t *testing.T) {
	tests := []struct {
		name         string
		db           DBPinger
		wantCode     int
		wantStatus   string
		wantDatabase string
	}{
		{
			name:         "db ok returns 200",
			db:           stubPinger{err: nil},
			wantCode:     http.StatusOK,
			wantStatus:   "ok",
			wantDatabase: "ok",
		},
		{
			name:         "db unreachable returns 503",
			db:           stubPinger{err: errors.New("connection refused")},
			wantCode:     http.StatusServiceUnavailable,
			wantStatus:   "degraded",
			wantDatabase: "unreachable",
		},
		{
			name:         "nil db returns 200 not_configured",
			db:           nil,
			wantCode:     http.StatusOK,
			wantStatus:   "ok",
			wantDatabase: "not_configured",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			handler := NewRouter(config.Config{AppEnv: "test"}, tc.db)
			req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if rec.Code != tc.wantCode {
				t.Fatalf("status code = %d, want %d", rec.Code, tc.wantCode)
			}

			var resp HealthResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("invalid json response: %v", err)
			}
			if resp.Status != tc.wantStatus || resp.Database != tc.wantDatabase {
				t.Fatalf("got %+v, want status=%s database=%s", resp, tc.wantStatus, tc.wantDatabase)
			}
		})
	}
}

func TestSecurityHeaders(t *testing.T) {
	t.Run("development omits HSTS", func(t *testing.T) {
		handler := NewRouter(config.Config{AppEnv: "development"}, nil)
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
		}
		if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
			t.Errorf("X-Frame-Options = %q, want DENY", got)
		}
		if got := rec.Header().Get("Referrer-Policy"); got != "strict-origin-when-cross-origin" {
			t.Errorf("Referrer-Policy = %q, want strict-origin-when-cross-origin", got)
		}
		if got := rec.Header().Get("Content-Security-Policy"); got == "" {
			t.Errorf("expected Content-Security-Policy header to be set")
		}
		if got := rec.Header().Get("Strict-Transport-Security"); got != "" {
			t.Errorf("expected HSTS header to be empty in development, got %q", got)
		}
	})

	t.Run("production sets HSTS", func(t *testing.T) {
		handler := NewRouter(config.Config{AppEnv: "production"}, nil)
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if got := rec.Header().Get("Strict-Transport-Security"); got == "" {
			t.Errorf("expected HSTS header in production")
		}
	})
}

func TestHomePageAndAssets(t *testing.T) {
	handler := NewRouter(config.Config{AppEnv: "test"}, nil)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, marker := range []string{"Trudesk Lightweight Port", "/assets/app.css", "/assets/htmx.min.js", "/assets/alpine.min.js"} {
		if !strings.Contains(body, marker) {
			t.Errorf("GET / body missing %q", marker)
		}
	}

	for _, assetPath := range []string{"/assets/app.css", "/assets/htmx.min.js", "/assets/alpine.min.js"} {
		aReq := httptest.NewRequest(http.MethodGet, assetPath, nil)
		aRec := httptest.NewRecorder()
		handler.ServeHTTP(aRec, aReq)
		if aRec.Code != http.StatusOK {
			t.Errorf("GET %s status = %d, want 200", assetPath, aRec.Code)
		}
	}
}
