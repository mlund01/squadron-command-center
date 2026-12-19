// Package deployment owns the configuration required to run Command Center as
// a service. It intentionally uses environment variables: cloud providers can
// inject these directly and keep sensitive values in their own secret stores.
package deployment

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strings"
)

const (
	ModeLegacy       = "legacy"
	ModeControlPlane = "control-plane"
)

// Config is the server-owned deployment contract. DatabaseURL is validated
// here and will be consumed by the persistent control-plane store; keeping it
// in this boundary prevents future worker configuration from leaking into the
// server deployment contract.
type Config struct {
	Mode                     string
	PublicURL                string
	LocalWorkerTLSDir        string
	LocalWorkerTLSURL        string
	LocalWorkerTLSAddr       string
	AllowInsecureLocalWorker bool
	DatabaseURL              string
	MasterKey                []byte
	SetupToken               string
}

// LoadFromEnv loads deployment configuration. Legacy mode preserves the
// current self-contained dashboard behavior. Control-plane mode is explicit
// and rejects incomplete production configuration at startup.
func LoadFromEnv() (*Config, error) {
	mode := strings.TrimSpace(os.Getenv("COMMAND_CENTER_MODE"))
	if mode == "" {
		mode = ModeLegacy
	}
	if mode != ModeLegacy && mode != ModeControlPlane {
		return nil, fmt.Errorf("COMMAND_CENTER_MODE must be %q or %q", ModeLegacy, ModeControlPlane)
	}

	cfg := &Config{
		Mode:                     mode,
		PublicURL:                strings.TrimRight(strings.TrimSpace(os.Getenv("COMMAND_CENTER_PUBLIC_URL")), "/"),
		LocalWorkerTLSDir:        strings.TrimSpace(os.Getenv("COMMAND_CENTER_LOCAL_WORKER_TLS_DIR")),
		DatabaseURL:              strings.TrimSpace(os.Getenv("COMMAND_CENTER_DATABASE_URL")),
		SetupToken:               strings.TrimSpace(os.Getenv("COMMAND_CENTER_SETUP_TOKEN")),
		AllowInsecureLocalWorker: os.Getenv("COMMAND_CENTER_ALLOW_INSECURE_LOCAL_WORKER") == "true",
	}

	if cfg.PublicURL != "" {
		if err := validateHTTPURL("COMMAND_CENTER_PUBLIC_URL", cfg.PublicURL); err != nil {
			return nil, err
		}
	}

	if mode == ModeLegacy {
		if cfg.LocalWorkerTLSDir != "" || cfg.AllowInsecureLocalWorker {
			return nil, fmt.Errorf("local worker transport requires control-plane mode")
		}
		return cfg, nil
	}

	var missing []string
	if cfg.PublicURL == "" {
		missing = append(missing, "COMMAND_CENTER_PUBLIC_URL")
	}
	if cfg.DatabaseURL == "" {
		missing = append(missing, "COMMAND_CENTER_DATABASE_URL")
	}
	masterKey := strings.TrimSpace(os.Getenv("COMMAND_CENTER_MASTER_KEY"))
	if masterKey == "" {
		missing = append(missing, "COMMAND_CENTER_MASTER_KEY")
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("control-plane mode requires: %s", strings.Join(missing, ", "))
	}
	if err := validatePostgresURL(cfg.DatabaseURL); err != nil {
		return nil, err
	}
	if cfg.LocalWorkerTLSDir != "" {
		public, _ := url.Parse(cfg.PublicURL)
		if public.Scheme != "http" || !isLoopbackHost(public.Hostname()) {
			return nil, fmt.Errorf("local worker TLS requires a loopback HTTP Command Center public URL")
		}
		cfg.LocalWorkerTLSURL = strings.TrimRight(strings.TrimSpace(os.Getenv("COMMAND_CENTER_LOCAL_WORKER_TLS_URL")), "/")
		if cfg.LocalWorkerTLSURL == "" {
			cfg.LocalWorkerTLSURL = "https://localhost:8443"
		}
		workerURL, err := url.Parse(cfg.LocalWorkerTLSURL)
		if err != nil || workerURL.Scheme != "https" || !isLoopbackHost(workerURL.Hostname()) || workerURL.Path != "" || workerURL.RawQuery != "" || workerURL.Fragment != "" || workerURL.User != nil {
			return nil, fmt.Errorf("COMMAND_CENTER_LOCAL_WORKER_TLS_URL must be a loopback HTTPS origin")
		}
		cfg.LocalWorkerTLSAddr = strings.TrimSpace(os.Getenv("COMMAND_CENTER_LOCAL_WORKER_TLS_ADDR"))
		if cfg.LocalWorkerTLSAddr == "" {
			cfg.LocalWorkerTLSAddr = "127.0.0.1:8443"
		}
	}
	if cfg.AllowInsecureLocalWorker {
		public, _ := url.Parse(cfg.PublicURL)
		if cfg.LocalWorkerTLSDir != "" || public.Scheme != "http" || !isLoopbackHost(public.Hostname()) {
			return nil, fmt.Errorf("insecure local worker transport requires a loopback HTTP public URL and no local worker TLS endpoint")
		}
	}

	key, err := decodeSecret(masterKey)
	if err != nil {
		return nil, fmt.Errorf("COMMAND_CENTER_MASTER_KEY: %w", err)
	}
	if len(key) < 32 {
		return nil, fmt.Errorf("COMMAND_CENTER_MASTER_KEY must decode to at least 32 bytes")
	}
	cfg.MasterKey = key
	return cfg, nil
}

func isLoopbackHost(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func validateHTTPURL(name, rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("%s must be an absolute http(s) URL", name)
	}
	if u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("%s must be an origin without credentials, path, query string, or fragment", name)
	}
	if u.Scheme == "http" && u.Hostname() != "localhost" && u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" {
		return fmt.Errorf("%s must use https except for loopback development", name)
	}
	return nil
}

func validatePostgresURL(rawURL string) error {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Host == "" || strings.Trim(u.Path, "/") == "" {
		return fmt.Errorf("COMMAND_CENTER_DATABASE_URL must be a PostgreSQL connection URL")
	}
	return nil
}

func decodeSecret(value string) ([]byte, error) {
	if decoded, err := hex.DecodeString(value); err == nil {
		return decoded, nil
	}
	if decoded, err := base64.StdEncoding.DecodeString(value); err == nil {
		return decoded, nil
	}
	if decoded, err := base64.RawStdEncoding.DecodeString(value); err == nil {
		return decoded, nil
	}
	return nil, fmt.Errorf("must be hex or base64 encoded")
}
