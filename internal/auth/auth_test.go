package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"llmproxy/internal/admin"
	"llmproxy/internal/config"
)

func TestDefaultStatusConfig(t *testing.T) {
	tests := []struct {
		name       string
		statusName string
		wantAllow  bool
		wantCode   int
		wantMsg    string
	}{
		{"ACTIVE", "ACTIVE", true, 0, ""},
		{"DISABLED", "DISABLED", false, 403, "API Key 已被禁用"},
		{"INVALID", "INVALID", false, 403, "API Key 已被禁用"},
		{"EXPIRED", "EXPIRED", false, 403, "API Key 已过期"},
		{"QUOTA_EXCEEDED", "QUOTA_EXCEEDED", false, 429, "额度已用尽"},
		{"NOT_FOUND", "NOT_FOUND", false, 401, "无效的 API Key"},
		{"UNKNOWN", "UNKNOWN", false, 403, "API Key 已被禁用"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sc := defaultStatusConfig(tt.statusName)
			if sc.Allow != tt.wantAllow {
				t.Errorf("Allow = %v, want %v", sc.Allow, tt.wantAllow)
			}
			if tt.wantCode > 0 && sc.HttpCode != tt.wantCode {
				t.Errorf("HttpCode = %d, want %d", sc.HttpCode, tt.wantCode)
			}
			if tt.wantMsg != "" && sc.Message != tt.wantMsg {
				t.Errorf("Message = %q, want %q", sc.Message, tt.wantMsg)
			}
		})
	}
}

func TestBuildStatusResult_WithConfig(t *testing.T) {
	sc := &config.StatusCodes{
		Active:        &config.StatusCodeConfig{Allow: true},
		Disabled:      &config.StatusCodeConfig{Allow: false, HttpCode: 403, Message: "custom disabled"},
		Expired:       &config.StatusCodeConfig{Allow: false, HttpCode: 403, Message: "custom expired"},
		QuotaExceeded: &config.StatusCodeConfig{Allow: false, HttpCode: 429, Message: "custom quota"},
		NotFound:      &config.StatusCodeConfig{Allow: false, HttpCode: 401, Message: "custom not found"},
	}
	e := &Executor{statusCodes: sc}

	result := e.buildStatusResult("DISABLED", admin.KeyStatusDisabled)
	if result.Allow {
		t.Error("should not allow disabled key")
	}
	if result.StatusCode != 403 {
		t.Errorf("StatusCode = %d, want 403", result.StatusCode)
	}
	if result.Message != "custom disabled" {
		t.Errorf("Message = %q, want custom disabled", result.Message)
	}
}

func TestBuildStatusResult_NilStatusCodes(t *testing.T) {
	e := &Executor{statusCodes: nil}

	result := e.buildStatusResult("DISABLED", admin.KeyStatusDisabled)
	if result.Allow {
		t.Error("should not allow disabled key")
	}
	if result.StatusCode != 403 {
		t.Errorf("StatusCode = %d, want 403 (default)", result.StatusCode)
	}
	if result.Message != "API Key 已被禁用" {
		t.Errorf("Message = %q, want default message", result.Message)
	}
}

func TestBuildStatusResult_NilStatusCodes_NotFound(t *testing.T) {
	e := &Executor{statusCodes: nil}

	result := e.buildStatusResult("NOT_FOUND", admin.KeyStatusActive)
	if result.Allow {
		t.Error("should not allow not found key")
	}
	if result.StatusCode != 401 {
		t.Errorf("StatusCode = %d, want 401 (default)", result.StatusCode)
	}
	if result.Message != "无效的 API Key" {
		t.Errorf("Message = %q, want default not found message", result.Message)
	}
}

func TestGetStatusConfig(t *testing.T) {
	sc := &config.StatusCodes{
		Active:        &config.StatusCodeConfig{Allow: true},
		Disabled:      &config.StatusCodeConfig{Allow: false, HttpCode: 403, Message: "disabled"},
		Expired:       &config.StatusCodeConfig{Allow: false, HttpCode: 403, Message: "expired"},
		QuotaExceeded: &config.StatusCodeConfig{Allow: false, HttpCode: 429, Message: "quota"},
		NotFound:      &config.StatusCodeConfig{Allow: false, HttpCode: 401, Message: "not found"},
	}
	e := &Executor{statusCodes: sc}

	tests := []struct {
		name       string
		statusName string
		wantMsg    string
	}{
		{"ACTIVE", "ACTIVE", ""},
		{"DISABLED", "DISABLED", "disabled"},
		{"EXPIRED", "EXPIRED", "expired"},
		{"QUOTA_EXCEEDED", "QUOTA_EXCEEDED", "quota"},
		{"NOT_FOUND", "NOT_FOUND", "not found"},
		{"INVALID maps to Disabled", "INVALID", "disabled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := e.getStatusConfig(tt.statusName)
			if result == nil {
				t.Fatal("getStatusConfig returned nil")
			}
			if result.Message != tt.wantMsg {
				t.Errorf("Message = %q, want %q", result.Message, tt.wantMsg)
			}
		})
	}
}

func TestGetStatusConfig_Nil(t *testing.T) {
	e := &Executor{statusCodes: nil}
	if result := e.getStatusConfig("DISABLED"); result != nil {
		t.Error("expected nil when statusCodes is nil")
	}
}

func TestDefaultAuthLogic_Active(t *testing.T) {
	e := &Executor{statusCodes: nil}
	data := map[string]any{
		"status": int64(0),
	}
	result := e.defaultAuthLogic(data)
	if !result.Allow {
		t.Error("active key should be allowed")
	}
}

func TestDefaultAuthLogic_Disabled(t *testing.T) {
	e := &Executor{statusCodes: nil}
	data := map[string]any{
		"status": int64(1),
	}
	result := e.defaultAuthLogic(data)
	if result.Allow {
		t.Error("disabled key should not be allowed")
	}
}

func TestDefaultAuthLogic_Expired(t *testing.T) {
	e := &Executor{statusCodes: nil}
	data := map[string]any{
		"status": int64(3),
	}
	result := e.defaultAuthLogic(data)
	if result.Allow {
		t.Error("expired key should not be allowed")
	}
}

func TestDefaultAuthLogic_ExpiresAt(t *testing.T) {
	e := &Executor{statusCodes: nil}
	data := map[string]any{
		"status":     int64(0),
		"expires_at": int64(1),
	}
	result := e.defaultAuthLogic(data)
	if result.Allow {
		t.Error("key with past expires_at should not be allowed")
	}
}

func TestDefaultAuthLogic_StartsAt(t *testing.T) {
	e := &Executor{statusCodes: nil}
	futureTime := int64(4102444800)
	data := map[string]any{
		"status":    int64(0),
		"starts_at": futureTime,
	}
	result := e.defaultAuthLogic(data)
	if result.Allow {
		t.Error("key with future starts_at should not be allowed")
	}
}

func TestDefaultAuthLogic_Metadata(t *testing.T) {
	e := &Executor{statusCodes: nil}
	data := map[string]any{
		"status":  int64(0),
		"user_id": "user123",
		"name":    "test-key",
	}
	result := e.defaultAuthLogic(data)
	if !result.Allow {
		t.Error("active key should be allowed")
	}
	if result.Metadata["user_id"] != "user123" {
		t.Errorf("user_id = %v, want user123", result.Metadata["user_id"])
	}
	if result.Metadata["name"] != "test-key" {
		t.Errorf("name = %v, want test-key", result.Metadata["name"])
	}
}

func TestExtractAPIKey_Bearer(t *testing.T) {
	h := http.Header{}
	h.Set("Authorization", "Bearer sk-test123")
	key := ExtractAPIKey(h, nil)
	if key != "sk-test123" {
		t.Errorf("ExtractAPIKey = %q, want sk-test123", key)
	}
}

func TestExtractAPIKey_CustomHeader(t *testing.T) {
	h := http.Header{}
	h.Set("X-API-Key", "my-key")
	key := ExtractAPIKey(h, nil)
	if key != "my-key" {
		t.Errorf("ExtractAPIKey = %q, want my-key", key)
	}
}

func TestExtractAPIKey_CustomHeaders(t *testing.T) {
	h := http.Header{}
	h.Set("X-Custom-Auth", "custom-val")
	key := ExtractAPIKey(h, []string{"X-Custom-Auth"})
	if key != "custom-val" {
		t.Errorf("ExtractAPIKey = %q, want custom-val", key)
	}
}

func TestExtractAPIKey_Empty(t *testing.T) {
	h := http.Header{}
	key := ExtractAPIKey(h, nil)
	if key != "" {
		t.Errorf("ExtractAPIKey = %q, want empty", key)
	}
}

func TestFromConfig_Nil(t *testing.T) {
	pc := FromConfig(nil)
	if pc != nil {
		t.Error("expected nil for nil config")
	}
}

func TestFromConfig_Disabled(t *testing.T) {
	pc := FromConfig(&config.AuthConfig{Enabled: false})
	if pc != nil {
		t.Error("expected nil for disabled auth")
	}
}

func TestFromConfig_DefaultProvider(t *testing.T) {
	pc := FromConfig(&config.AuthConfig{Enabled: true})
	if pc == nil {
		t.Fatal("expected non-nil pipeline config")
	}
	if len(pc.Providers) != 1 {
		t.Fatalf("expected 1 default provider, got %d", len(pc.Providers))
	}
	if pc.Providers[0].Type != ProviderTypeBuiltin {
		t.Errorf("default provider type = %v, want builtin", pc.Providers[0].Type)
	}
	if pc.Mode != PipelineModeFirstMatch {
		t.Errorf("default mode = %v, want first_match", pc.Mode)
	}
}

func TestShouldSkip(t *testing.T) {
	pc := &PipelineConfig{
		Enabled:   true,
		SkipPaths: []string{"/v1/models", "/health"},
	}
	e := &Executor{config: pc}

	if !e.ShouldSkip("/v1/models") {
		t.Error("should skip /v1/models")
	}
	if !e.ShouldSkip("/health") {
		t.Error("should skip /health")
	}
	if e.ShouldSkip("/v1/chat/completions") {
		t.Error("should not skip /v1/chat/completions")
	}
}

func TestShouldSkip_NilConfig(t *testing.T) {
	e := &Executor{config: nil}
	if e.ShouldSkip("/any") {
		t.Error("should not skip with nil config")
	}
}

func TestGetInt64(t *testing.T) {
	data := map[string]any{
		"int64":   int64(42),
		"int":     int(10),
		"float":   float64(3.14),
		"string":  "99",
		"missing": nil,
	}

	if v, ok := getInt64(data, "int64"); !ok || v != 42 {
		t.Errorf("int64 = %d, %v", v, ok)
	}
	if v, ok := getInt64(data, "int"); !ok || v != 10 {
		t.Errorf("int = %d, %v", v, ok)
	}
	if v, ok := getInt64(data, "float"); !ok || v != 3 {
		t.Errorf("float = %d, %v", v, ok)
	}
	if v, ok := getInt64(data, "string"); !ok || v != 99 {
		t.Errorf("string = %d, %v", v, ok)
	}
	if _, ok := getInt64(data, "missing"); ok {
		t.Error("missing key should return false")
	}
}

func TestMiddleware_NoAPIKey(t *testing.T) {
	executor := &Executor{config: &PipelineConfig{Enabled: true}}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("next should not be called without API key")
	})

	handler := Middleware(executor, next)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want %d", w.Code, http.StatusUnauthorized)
	}
}

func TestMiddleware_SkipPath(t *testing.T) {
	executor := &Executor{config: &PipelineConfig{
		Enabled:   true,
		SkipPaths: []string{"/v1/models"},
	}}
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})

	handler := Middleware(executor, next)
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer test-key")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if !called {
		t.Error("next should be called for skipped path")
	}
}

func TestMiddleware_WithKeyStore(t *testing.T) {
	dir := t.TempDir()
	ks, err := admin.NewKeyStore(dir + "/test.db")
	if err != nil {
		t.Fatalf("NewKeyStore: %v", err)
	}
	defer ks.Close()

	ks.Create(&admin.APIKey{Key: "sk-valid", Status: admin.KeyStatusActive})

	pc := &PipelineConfig{
		Enabled: true,
		Mode:    PipelineModeFirstMatch,
		Providers: []*ProviderConfig{
			{Type: "builtin", Name: "local", Enabled: true},
		},
	}
	executor, err := NewExecutor(pc, ks, nil)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	defer executor.Close()

	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})

	handler := Middleware(executor, next)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer sk-valid")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if !called {
		t.Error("next should be called for valid key")
	}
}

func TestMiddleware_InvalidKey(t *testing.T) {
	dir := t.TempDir()
	ks, err := admin.NewKeyStore(dir + "/test.db")
	if err != nil {
		t.Fatalf("NewKeyStore: %v", err)
	}
	defer ks.Close()

	pc := &PipelineConfig{
		Enabled: true,
		Mode:    PipelineModeFirstMatch,
		Providers: []*ProviderConfig{
			{Type: "builtin", Name: "local", Enabled: true},
		},
	}
	executor, err := NewExecutor(pc, ks, nil)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	defer executor.Close()

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("next should not be called for invalid key")
	})

	handler := Middleware(executor, next)
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer sk-invalid")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Code == http.StatusOK {
		t.Error("should not return 200 for invalid key")
	}
}

func TestExecute_BuiltinProvider(t *testing.T) {
	dir := t.TempDir()
	ks, err := admin.NewKeyStore(dir + "/test.db")
	if err != nil {
		t.Fatalf("NewKeyStore: %v", err)
	}
	defer ks.Close()

	ks.Create(&admin.APIKey{Key: "sk-test", Status: admin.KeyStatusActive, Name: "test key", UserID: "user1"})

	pc := &PipelineConfig{
		Enabled: true,
		Mode:    PipelineModeFirstMatch,
		Providers: []*ProviderConfig{
			{Type: "builtin", Name: "local", Enabled: true},
		},
	}
	executor, err := NewExecutor(pc, ks, nil)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	defer executor.Close()

	result, err := executor.Execute(context.Background(), "sk-test")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !result.Allow {
		t.Error("active key should be allowed")
	}
	if result.Metadata == nil {
		t.Fatal("metadata should not be nil")
	}
	if result.Metadata["name"] != "test key" {
		t.Errorf("name = %v, want %q", result.Metadata["name"], "test key")
	}
}

func TestExecute_BuiltinProvider_Disabled(t *testing.T) {
	dir := t.TempDir()
	ks, err := admin.NewKeyStore(dir + "/test.db")
	if err != nil {
		t.Fatalf("NewKeyStore: %v", err)
	}
	defer ks.Close()

	ks.Create(&admin.APIKey{Key: "sk-disabled", Status: admin.KeyStatusDisabled})

	pc := &PipelineConfig{
		Enabled: true,
		Mode:    PipelineModeFirstMatch,
		Providers: []*ProviderConfig{
			{Type: "builtin", Name: "local", Enabled: true},
		},
	}
	executor, err := NewExecutor(pc, ks, nil)
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	defer executor.Close()

	result, err := executor.Execute(context.Background(), "sk-disabled")
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if result.Allow {
		t.Error("disabled key should not be allowed")
	}
}

func TestExtractAPIKey(t *testing.T) {
	tests := []struct {
		name    string
		headers http.Header
		want    string
	}{
		{"bearer", http.Header{"Authorization": []string{"Bearer sk-test"}}, "sk-test"},
		{"x-api-key", http.Header{"X-Api-Key": []string{"sk-test"}}, "sk-test"},
		{"no key", http.Header{}, ""},
		{"empty bearer", http.Header{"Authorization": []string{"Bearer "}}, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ExtractAPIKey(tt.headers, []string{"Authorization", "X-Api-Key"})
			if got != tt.want {
				t.Errorf("ExtractAPIKey() = %q, want %q", got, tt.want)
			}
		})
	}
}
