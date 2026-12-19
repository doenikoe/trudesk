package config

import (
	"reflect"
	"testing"
)

func TestLoad(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    Config
		wantErr bool
	}{
		{
			name: "defaults when env is empty",
			env:  map[string]string{},
			want: Config{
				Port:             "8080",
				AppEnv:           "development",
				AppBaseURL:       "http://localhost:8080",
				AdminEmail:       "admin@example.com",
				StorageDriver:    "local",
				StorageLocalPath: "./data/uploads",
				MaxUploadMB:      10,
			},
		},
		{
			name: "custom values and trusted proxies parsing",
			env: map[string]string{
				"PORT":            "9090",
				"APP_ENV":         "production",
				"DATABASE_URL":    "postgres://user:pass@localhost:5432/db?sslmode=disable",
				"TRUSTED_PROXIES": "127.0.0.1, 10.0.0.0/8 , ",
				"MAX_UPLOAD_MB":   "25",
			},
			want: Config{
				Port:             "9090",
				AppEnv:           "production",
				AppBaseURL:       "http://localhost:8080",
				DatabaseURL:      "postgres://user:pass@localhost:5432/db?sslmode=disable",
				AdminEmail:       "admin@example.com",
				TrustedProxies:   []string{"127.0.0.1", "10.0.0.0/8"},
				StorageDriver:    "local",
				StorageLocalPath: "./data/uploads",
				MaxUploadMB:      25,
			},
		},
		{
			name: "invalid MAX_UPLOAD_MB returns error",
			env: map[string]string{
				"MAX_UPLOAD_MB": "abc",
			},
			wantErr: true,
		},
		{
			name: "non-positive MAX_UPLOAD_MB returns error",
			env: map[string]string{
				"MAX_UPLOAD_MB": "0",
			},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, k := range []string{
				"PORT", "APP_ENV", "APP_BASE_URL", "DATABASE_URL",
				"APP_ENCRYPTION_KEY", "ADMIN_EMAIL", "ADMIN_PASSWORD",
				"TRUSTED_PROXIES", "STORAGE_DRIVER", "STORAGE_LOCAL_PATH", "MAX_UPLOAD_MB",
			} {
				t.Setenv(k, "")
			}
			for k, v := range tc.env {
				t.Setenv(k, v)
			}

			got, err := Load()
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
