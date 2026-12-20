package backup

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/doenikoe/trudesk/internal/auth"
	"github.com/doenikoe/trudesk/internal/db"
)

func TestAdminBackupsRBACAndCSVSafe(t *testing.T) {
	if got := csvSafe("=SUM(A1:A2)"); got != "'=SUM(A1:A2)" {
		t.Fatalf("csvSafe failed to neutralize formula: %q", got)
	}

	h := NewHandler(NewService(nil, slog.Default()))
	router := h.AdminRouter()

	for _, tc := range []struct {
		name string
		user auth.AuthenticatedUser
		want int
	}{
		{"customer forbidden", auth.AuthenticatedUser{ID: "c1", RoleNormalized: "customer", IsActive: true}, http.StatusForbidden},
		{"agent forbidden", auth.AuthenticatedUser{ID: "a1", RoleNormalized: "support_agent", IsAgent: true, IsActive: true}, http.StatusForbidden},
		{"supervisor forbidden", auth.AuthenticatedUser{ID: "s1", RoleNormalized: "supervisor", IsAgent: true, IsActive: true}, http.StatusForbidden},
	} {
		for _, path := range []string{"/tickets.json", "/tickets.csv", "/archive.zip"} {
			t.Run(tc.name+path, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req = req.WithContext(auth.WithUser(req.Context(), tc.user))
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != tc.want {
					t.Fatalf("GET %s status = %d, want %d", path, rec.Code, tc.want)
				}
			})
		}
	}
}

func TestBackupExportsAndArchiveIntegration(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping PostgreSQL backup integration test")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatalf("MigrateUp: %v", err)
	}
	if err := db.Seed(ctx, pool, db.SeedOptions{
		AdminEmail:    "admin@example.com",
		AdminPassword: "InitialPassword!123",
	}); err != nil {
		t.Fatalf("Seed: %v", err)
	}

	svc := NewService(pool, slog.Default())

	// 1. JSON export
	var jsonBuf bytes.Buffer
	if _, err := svc.ExportTicketsJSON(ctx, &jsonBuf); err != nil {
		t.Fatalf("ExportTicketsJSON: %v", err)
	}
	var exported []TicketExportRow
	if err := json.Unmarshal(jsonBuf.Bytes(), &exported); err != nil {
		t.Fatalf("invalid JSON export: %v", err)
	}

	// 2. CSV export
	var csvBuf bytes.Buffer
	if _, err := svc.ExportTicketsCSV(ctx, &csvBuf); err != nil {
		t.Fatalf("ExportTicketsCSV: %v", err)
	}
	if !strings.HasPrefix(csvBuf.String(), "id,uid,subject,") {
		t.Fatalf("unexpected CSV header: %q", csvBuf.String())
	}

	// 3. Logical backup .zip archive omits password_hash from users.json
	var zipBuf bytes.Buffer
	manifest, err := svc.WriteArchiveZip(ctx, &zipBuf)
	if err != nil {
		t.Fatalf("WriteArchiveZip: %v", err)
	}
	if manifest.Version != "1" {
		t.Fatalf("unexpected manifest version: %+v", manifest)
	}

	zr, err := zip.NewReader(bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()))
	if err != nil {
		t.Fatalf("open zip archive: %v", err)
	}

	found := make(map[string]string)
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s in zip: %v", f.Name, err)
		}
		data, _ := io.ReadAll(rc)
		_ = rc.Close()
		found[f.Name] = string(data)
	}

	for _, required := range []string{"manifest.json", "tickets.json", "ticket_comments.json", "ticket_notes.json", "users.json", "settings.json"} {
		if _, ok := found[required]; !ok {
			t.Fatalf("missing %s in backup archive", required)
		}
	}
	if strings.Contains(found["users.json"], "password_hash") {
		t.Fatalf("users.json in backup archive must NOT expose password_hash")
	}
}
