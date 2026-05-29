package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestApplyDefaults_Server(t *testing.T) {
	cfg := &Config{}
	cfg.applyDefaults()

	if cfg.Server == nil {
		t.Fatal("Server should not be nil after applyDefaults")
	}
	if cfg.Server.Listen != defaultListen {
		t.Errorf("Listen = %q, want %q", cfg.Server.Listen, defaultListen)
	}
	if cfg.Server.ReadTimeout != 30*time.Second {
		t.Errorf("ReadTimeout = %v, want 30s", cfg.Server.ReadTimeout)
	}
	if cfg.Server.IdleTimeout != 120*time.Second {
		t.Errorf("IdleTimeout = %v, want 120s", cfg.Server.IdleTimeout)
	}
	if cfg.Server.MaxHeaderBytes != 1<<20 {
		t.Errorf("MaxHeaderBytes = %d, want %d", cfg.Server.MaxHeaderBytes, 1<<20)
	}
}

func TestApplyDefaults_AuthStatusCodes(t *testing.T) {
	cfg := &Config{
		Auth: &AuthConfig{Enabled: true},
	}
	cfg.applyDefaults()

	sc := cfg.Auth.StatusCodes
	if sc == nil {
		t.Fatal("StatusCodes should not be nil")
	}
	if sc.Active == nil || !sc.Active.Allow {
		t.Error("Active should be Allow=true")
	}
	if sc.Disabled == nil || sc.Disabled.Allow || sc.Disabled.HttpCode != 403 {
		t.Errorf("Disabled = %+v, want Allow=false HttpCode=403", sc.Disabled)
	}
	if sc.Expired == nil || sc.Expired.HttpCode != 403 {
		t.Errorf("Expired.HttpCode = %d, want 403", sc.Expired.HttpCode)
	}
	if sc.QuotaExceeded == nil || sc.QuotaExceeded.HttpCode != 429 {
		t.Errorf("QuotaExceeded.HttpCode = %d, want 429", sc.QuotaExceeded.HttpCode)
	}
	if sc.NotFound == nil || sc.NotFound.HttpCode != 401 {
		t.Errorf("NotFound.HttpCode = %d, want 401", sc.NotFound.HttpCode)
	}
}

func TestApplyDefaults_AuthDisabled(t *testing.T) {
	cfg := &Config{
		Auth: &AuthConfig{Enabled: false},
	}
	cfg.applyDefaults()

	if cfg.Auth.StatusCodes != nil {
		t.Error("StatusCodes should be nil when auth is disabled")
	}
}

func TestApplyDefaults_Routing(t *testing.T) {
	cfg := &Config{
		Routing: &RoutingConfig{},
	}
	cfg.applyDefaults()

	if cfg.Routing.LoadBalance != "round_robin" {
		t.Errorf("LoadBalance = %q, want round_robin", cfg.Routing.LoadBalance)
	}
	if cfg.Routing.Timeout != 60*time.Second {
		t.Errorf("Timeout = %v, want 60s", cfg.Routing.Timeout)
	}
}

func TestApplyDefaults_HealthCheck(t *testing.T) {
	cfg := &Config{
		HealthCheck: &HealthCheckConfig{},
	}
	cfg.applyDefaults()

	if cfg.HealthCheck.Interval != 30*time.Second {
		t.Errorf("Interval = %v, want 30s", cfg.HealthCheck.Interval)
	}
	if cfg.HealthCheck.Path != "/health" {
		t.Errorf("Path = %q, want /health", cfg.HealthCheck.Path)
	}
	if cfg.HealthCheck.ExpectedStatus != 200 {
		t.Errorf("ExpectedStatus = %d, want 200", cfg.HealthCheck.ExpectedStatus)
	}
}

func TestApplyDefaults_Admin(t *testing.T) {
	cfg := &Config{
		Admin: &AdminConfig{Enabled: true},
	}
	cfg.applyDefaults()

	if cfg.Admin.DBPath != "./data/keys.db" {
		t.Errorf("DBPath = %q, want ./data/keys.db", cfg.Admin.DBPath)
	}
}

func TestGetListen(t *testing.T) {
	cfg := &Config{}
	if listen := cfg.GetListen(); listen != defaultListen {
		t.Errorf("GetListen() = %q, want %q", listen, defaultListen)
	}

	cfg.Server = &ServerConfig{Listen: ":9090"}
	if listen := cfg.GetListen(); listen != ":9090" {
		t.Errorf("GetListen() = %q, want :9090", listen)
	}
}

func TestLoad_ValidYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	content := `
server:
  listen: ":9999"
  read_timeout: 10s
auth:
  enabled: true
  mode: first_match
backends:
  - url: "http://localhost:11434"
    weight: 2
`
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Server.Listen != ":9999" {
		t.Errorf("Listen = %q, want :9999", cfg.Server.Listen)
	}
	if cfg.Server.ReadTimeout != 10*time.Second {
		t.Errorf("ReadTimeout = %v, want 10s", cfg.Server.ReadTimeout)
	}
	if len(cfg.Backends) != 1 || cfg.Backends[0].URL != "http://localhost:11434" {
		t.Errorf("Backends = %+v", cfg.Backends)
	}
}

func TestLoad_InvalidPath(t *testing.T) {
	_, err := Load("/nonexistent/config.yaml")
	if err == nil {
		t.Error("expected error for nonexistent file")
	}
}

func TestLoad_InvalidYAML(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("{{invalid yaml"), 0644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(path)
	if err == nil {
		t.Error("expected error for invalid YAML")
	}
}

func TestApplyDefaults_StatusCodesPartial(t *testing.T) {
	cfg := &Config{
		Auth: &AuthConfig{
			Enabled: true,
			StatusCodes: &StatusCodes{
				NotFound: &StatusCodeConfig{Allow: false, HttpCode: 404, Message: "custom not found"},
			},
		},
	}
	cfg.applyDefaults()

	sc := cfg.Auth.StatusCodes
	if sc.Active == nil || !sc.Active.Allow {
		t.Error("Active should have default Allow=true")
	}
	if sc.Disabled == nil || sc.Disabled.HttpCode != 403 {
		t.Error("Disabled should have default HttpCode=403")
	}
	if sc.NotFound.HttpCode != 404 || sc.NotFound.Message != "custom not found" {
		t.Errorf("NotFound should preserve custom config, got %+v", sc.NotFound)
	}
}

func TestApplyDefaults_BackendHeaders(t *testing.T) {
	cfg := &Config{
		Backends: []*Backend{
			{URL: "http://a", Headers: map[string]string{"Authorization": "Bearer token1"}},
			{URL: "http://b"},
		},
	}
	cfg.applyDefaults()

	if cfg.Backends[0].Headers["Authorization"] != "Bearer token1" {
		t.Error("Backend headers should be preserved")
	}
	if cfg.Backends[1].Headers != nil {
		t.Error("Backend without headers should stay nil")
	}
}
