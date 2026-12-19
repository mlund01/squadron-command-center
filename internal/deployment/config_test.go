package deployment

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestLoadFromEnvDefaultsToLegacy(t *testing.T) {
	t.Setenv("COMMAND_CENTER_MODE", "")
	t.Setenv("COMMAND_CENTER_PUBLIC_URL", "")
	t.Setenv("COMMAND_CENTER_DATABASE_URL", "")
	t.Setenv("COMMAND_CENTER_MASTER_KEY", "")

	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Mode != ModeLegacy {
		t.Fatalf("mode = %q, want %q", cfg.Mode, ModeLegacy)
	}
}

func TestLoadFromEnvControlPlaneRequiresAllValues(t *testing.T) {
	t.Setenv("COMMAND_CENTER_MODE", ModeControlPlane)

	_, err := LoadFromEnv()
	if err == nil {
		t.Fatal("expected error")
	}
	if got := err.Error(); got != "control-plane mode requires: COMMAND_CENTER_PUBLIC_URL, COMMAND_CENTER_DATABASE_URL, COMMAND_CENTER_MASTER_KEY" {
		t.Fatalf("unexpected error: %s", got)
	}
}

func TestLoadFromEnvControlPlaneValidatesValues(t *testing.T) {
	t.Setenv("COMMAND_CENTER_MODE", ModeControlPlane)
	t.Setenv("COMMAND_CENTER_PUBLIC_URL", "https://command.example.com/")
	t.Setenv("COMMAND_CENTER_DATABASE_URL", "postgres://user:pass@db.example.com:5432/command_center?sslmode=require")
	t.Setenv("COMMAND_CENTER_MASTER_KEY", hex.EncodeToString(make([]byte, 32)))

	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicURL != "https://command.example.com" {
		t.Fatalf("PublicURL = %q", cfg.PublicURL)
	}
	if len(cfg.MasterKey) != 32 {
		t.Fatalf("MasterKey length = %d", len(cfg.MasterKey))
	}
}

func TestLoadFromEnvRejectsNonPostgresDatabase(t *testing.T) {
	t.Setenv("COMMAND_CENTER_MODE", ModeControlPlane)
	t.Setenv("COMMAND_CENTER_PUBLIC_URL", "https://command.example.com")
	t.Setenv("COMMAND_CENTER_DATABASE_URL", "mysql://db.example.com/command_center")
	t.Setenv("COMMAND_CENTER_MASTER_KEY", hex.EncodeToString(make([]byte, 32)))

	_, err := LoadFromEnv()
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestLoadFromEnvRejectsInvalidPublicOrigins(t *testing.T) {
	for _, tc := range []struct {
		url  string
		want string
	}{
		{"http://command.example.com", "must use https"},
		{"https://command.example.com/app", "must be an origin"},
		{"https://user:pass@command.example.com", "must be an origin"},
		{"https://command.example.com?x=1", "must be an origin"},
	} {
		t.Run(tc.url, func(t *testing.T) {
			t.Setenv("COMMAND_CENTER_MODE", ModeControlPlane)
			t.Setenv("COMMAND_CENTER_PUBLIC_URL", tc.url)
			t.Setenv("COMMAND_CENTER_DATABASE_URL", "postgres://user:pass@db.example.com:5432/command_center")
			t.Setenv("COMMAND_CENTER_MASTER_KEY", hex.EncodeToString(make([]byte, 32)))
			_, err := LoadFromEnv()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("LoadFromEnv error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestLoadFromEnvAllowsLoopbackHTTP(t *testing.T) {
	t.Setenv("COMMAND_CENTER_MODE", ModeControlPlane)
	t.Setenv("COMMAND_CENTER_PUBLIC_URL", "http://localhost:8080")
	t.Setenv("COMMAND_CENTER_DATABASE_URL", "postgres://user:pass@localhost:5432/command_center")
	t.Setenv("COMMAND_CENTER_MASTER_KEY", hex.EncodeToString(make([]byte, 32)))
	if _, err := LoadFromEnv(); err != nil {
		t.Fatal(err)
	}
}

func TestInsecureWorkerOverrideIsLocalOnly(t *testing.T) {
	t.Setenv("COMMAND_CENTER_MODE", ModeControlPlane)
	t.Setenv("COMMAND_CENTER_DATABASE_URL", "postgres://user:pass@localhost:5432/command_center")
	t.Setenv("COMMAND_CENTER_MASTER_KEY", hex.EncodeToString(make([]byte, 32)))
	t.Setenv("COMMAND_CENTER_ALLOW_INSECURE_LOCAL_WORKER", "true")
	t.Setenv("COMMAND_CENTER_PUBLIC_URL", "http://localhost:8080")
	cfg, err := LoadFromEnv()
	if err != nil || !cfg.AllowInsecureLocalWorker {
		t.Fatalf("local override: %#v, %v", cfg, err)
	}
	t.Setenv("COMMAND_CENTER_PUBLIC_URL", "https://command.example.com")
	if _, err := LoadFromEnv(); err == nil {
		t.Fatal("accepted insecure worker override for remote deployment")
	}
	t.Setenv("COMMAND_CENTER_PUBLIC_URL", "http://localhost:8080")
	t.Setenv("COMMAND_CENTER_LOCAL_WORKER_TLS_DIR", t.TempDir())
	if _, err := LoadFromEnv(); err == nil {
		t.Fatal("accepted simultaneous local TLS and HTTP worker modes")
	}
}

func TestLocalWorkerTLSIsLoopbackOnly(t *testing.T) {
	t.Setenv("COMMAND_CENTER_MODE", ModeControlPlane)
	t.Setenv("COMMAND_CENTER_PUBLIC_URL", "http://localhost:8080")
	t.Setenv("COMMAND_CENTER_DATABASE_URL", "postgres://user:pass@localhost:5432/command_center")
	t.Setenv("COMMAND_CENTER_MASTER_KEY", hex.EncodeToString(make([]byte, 32)))
	t.Setenv("COMMAND_CENTER_LOCAL_WORKER_TLS_DIR", t.TempDir())
	config, err := LoadFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if config.LocalWorkerTLSURL != "https://localhost:8443" || config.LocalWorkerTLSAddr != "127.0.0.1:8443" {
		t.Fatalf("local worker TLS defaults: %#v", config)
	}
	t.Setenv("COMMAND_CENTER_LOCAL_WORKER_TLS_URL", "https://remote.example:8443")
	if _, err := LoadFromEnv(); err == nil {
		t.Fatal("accepted remote local-worker endpoint")
	}
	t.Setenv("COMMAND_CENTER_LOCAL_WORKER_TLS_URL", "https://localhost:8443")
	t.Setenv("COMMAND_CENTER_PUBLIC_URL", "https://command.example.com")
	if _, err := LoadFromEnv(); err == nil {
		t.Fatal("accepted local-worker mode with remote UI")
	}
}
