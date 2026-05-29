package router

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"llmproxy/internal/balancer"
	"llmproxy/internal/config"
)

func TestFindFallbackRule_ExactMatch(t *testing.T) {
	cfg := &config.RoutingConfig{
		Fallback: []config.FallbackRule{
			{Models: []string{"qwen3.5-9b"}, Primary: []string{"http://a"}},
			{Models: []string{"bge-m3"}, Primary: []string{"http://b"}},
		},
	}
	r := &Router{config: cfg}

	rule := r.findFallbackRule("qwen3.5-9b")
	if rule == nil {
		t.Fatal("expected rule for qwen3.5-9b")
	}
	if rule.Primary[0] != "http://a" {
		t.Errorf("Primary = %v, want [http://a]", rule.Primary)
	}

	rule = r.findFallbackRule("bge-m3")
	if rule == nil {
		t.Fatal("expected rule for bge-m3")
	}

	rule = r.findFallbackRule("unknown-model")
	if rule != nil {
		t.Error("expected nil for unknown model")
	}
}

func TestFindFallbackRule_Wildcard(t *testing.T) {
	cfg := &config.RoutingConfig{
		Fallback: []config.FallbackRule{
			{Models: []string{"qwen*"}, Primary: []string{"http://a"}},
		},
	}
	r := &Router{config: cfg}

	rule := r.findFallbackRule("qwen3.5-9b")
	if rule == nil {
		t.Fatal("expected wildcard match for qwen3.5-9b")
	}

	rule = r.findFallbackRule("qwen")
	if rule == nil {
		t.Fatal("expected wildcard match for qwen")
	}

	rule = r.findFallbackRule("llama-3")
	if rule != nil {
		t.Error("should not match llama-3")
	}
}

func TestFindFallbackRule_EmptyModels(t *testing.T) {
	cfg := &config.RoutingConfig{
		Fallback: []config.FallbackRule{
			{Models: []string{}, Primary: []string{"http://default"}},
		},
	}
	r := &Router{config: cfg}

	rule := r.findFallbackRule("any-model")
	if rule == nil {
		t.Fatal("empty models should match any model")
	}
}

func TestFindFallbackRule_NilConfig(t *testing.T) {
	r := &Router{config: nil}
	if rule := r.findFallbackRule("any"); rule != nil {
		t.Error("expected nil with nil config")
	}
}

func TestFindFallbackRule_EmptyFallback(t *testing.T) {
	r := &Router{config: &config.RoutingConfig{}}
	if rule := r.findFallbackRule("any"); rule != nil {
		t.Error("expected nil with empty fallback")
	}
}

func TestHealthyBackends(t *testing.T) {
	backends := []*config.Backend{
		{URL: "http://a", Weight: 1},
		{URL: "http://b", Weight: 1},
		{URL: "http://c", Weight: 1},
	}
	loadBalancer := balancer.NewRoundRobin(backends, nil)
	router := NewRouter(&config.RoutingConfig{}, loadBalancer, loadBalancer.AllBackends())

	healthy := router.healthyBackends([]string{"http://a", "http://c"})
	if len(healthy) != 2 {
		t.Fatalf("expected 2 healthy backends, got %d", len(healthy))
	}

	all := loadBalancer.AllBackends()
	loadBalancer.UpdateHealth(all[0], false)

	healthy = router.healthyBackends([]string{"http://a", "http://b", "http://c"})
	if len(healthy) != 2 {
		t.Fatalf("expected 2 healthy after marking one unhealthy, got %d", len(healthy))
	}
}

func TestHealthyBackends_UnknownURL(t *testing.T) {
	backends := []*config.Backend{{URL: "http://a", Weight: 1}}
	loadBalancer := balancer.NewRoundRobin(backends, nil)
	router := NewRouter(&config.RoutingConfig{}, loadBalancer, loadBalancer.AllBackends())

	healthy := router.healthyBackends([]string{"http://unknown"})
	if len(healthy) != 0 {
		t.Errorf("expected 0 for unknown URL, got %d", len(healthy))
	}
}

func TestShouldRetry(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		statusCode int
		want       bool
	}{
		{"connection error", fmt.Errorf("conn refused"), 0, true},
		{"500", nil, 500, true},
		{"429", nil, 429, false},
		{"200", nil, 200, false},
		{"400", nil, 400, false},
		{"404", nil, 404, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := shouldRetry(tt.err, tt.statusCode); got != tt.want {
				t.Errorf("shouldRetry() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCalculateBackoff(t *testing.T) {
	cfg := &config.RetryConfig{
		InitialWait: 1 * time.Second,
		MaxWait:     10 * time.Second,
		Multiplier:  2.0,
	}

	tests := []struct {
		attempt int
		want    time.Duration
	}{
		{0, 0},
		{1, 1 * time.Second},
		{2, 2 * time.Second},
		{3, 4 * time.Second},
		{4, 8 * time.Second},
		{5, 10 * time.Second},
	}
	for _, tt := range tests {
		got := calculateBackoff(tt.attempt, cfg)
		if got != tt.want {
			t.Errorf("calculateBackoff(%d) = %v, want %v", tt.attempt, got, tt.want)
		}
	}
}

func TestRetryRequest_NoRetry(t *testing.T) {
	cfg := &config.RetryConfig{Enabled: false}
	err := retryRequest(context.Background(), cfg, func() (int, error) {
		return 200, nil
	})
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestRetryRequest_Success(t *testing.T) {
	cfg := &config.RetryConfig{
		Enabled:     true,
		MaxRetries:  3,
		InitialWait: 1 * time.Millisecond,
		MaxWait:     10 * time.Millisecond,
		Multiplier:  2.0,
	}
	callCount := 0
	err := retryRequest(context.Background(), cfg, func() (int, error) {
		callCount++
		if callCount < 2 {
			return 500, nil
		}
		return 200, nil
	})
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	if callCount != 2 {
		t.Errorf("callCount = %d, want 2", callCount)
	}
}

func TestRetryRequest_MaxRetries(t *testing.T) {
	cfg := &config.RetryConfig{
		Enabled:     true,
		MaxRetries:  2,
		InitialWait: 1 * time.Millisecond,
		MaxWait:     10 * time.Millisecond,
		Multiplier:  2.0,
	}
	err := retryRequest(context.Background(), cfg, func() (int, error) {
		return 500, nil
	})
	if err == nil {
		t.Error("expected error after max retries")
	}
}

func TestRetryRequest_ContextCancel(t *testing.T) {
	cfg := &config.RetryConfig{
		Enabled:     true,
		MaxRetries:  10,
		InitialWait: 50 * time.Millisecond,
		MaxWait:     200 * time.Millisecond,
		Multiplier:  2.0,
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()
	err := retryRequest(ctx, cfg, func() (int, error) {
		return 500, nil
	})
	if err != context.Canceled {
		t.Errorf("error = %v, want context.Canceled", err)
	}
}

func TestRetryRequest_NonRetryableError(t *testing.T) {
	cfg := &config.RetryConfig{
		Enabled:     true,
		MaxRetries:  3,
		InitialWait: 1 * time.Millisecond,
		MaxWait:     10 * time.Millisecond,
		Multiplier:  2.0,
	}
	err := retryRequest(context.Background(), cfg, func() (int, error) {
		return 400, nil
	})
	if err != nil {
		t.Errorf("non-retryable should not retry, error: %v", err)
	}
}

func TestFilterSensitiveHeaders(t *testing.T) {
	h := http.Header{}
	h.Set("Authorization", "Bearer token")
	h.Set("Cookie", "session=abc")
	h.Set("Set-Cookie", "id=123")
	h.Set("X-Admin-Token", "admin")
	h.Set("X-Forwarded-For", "1.2.3.4")
	h.Set("X-Real-Ip", "1.2.3.4")
	h.Set("X-Request-Id", "req-123")
	h.Set("Www-Authenticate", "Basic")
	h.Set("Proxy-Authorization", "Basic abc")
	h.Set("Content-Type", "application/json")

	FilterSensitiveHeaders(h)

	sensitive := []string{
		"Authorization", "Cookie", "Set-Cookie", "X-Admin-Token",
		"X-Forwarded-For", "X-Real-Ip", "X-Request-Id",
		"Www-Authenticate", "Proxy-Authorization",
	}
	for _, s := range sensitive {
		if h.Get(s) != "" {
			t.Errorf("sensitive header %q should be filtered", s)
		}
	}
	if h.Get("Content-Type") == "" {
		t.Error("Content-Type should not be filtered")
	}
}

func TestApplyBackendHeaders(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/test", nil)
	headers := map[string]string{
		"X-Custom-Auth": "backend-token",
		"X-Tenant-ID":   "tenant-1",
	}
	ApplyBackendHeaders(req, headers)
	if req.Header.Get("X-Custom-Auth") != "backend-token" {
		t.Errorf("X-Custom-Auth = %q, want %q", req.Header.Get("X-Custom-Auth"), "backend-token")
	}
	if req.Header.Get("X-Tenant-ID") != "tenant-1" {
		t.Errorf("X-Tenant-ID = %q, want %q", req.Header.Get("X-Tenant-ID"), "tenant-1")
	}
}

func TestProxyRequest_Integration(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok"}`))
	}))
	defer backend.Close()

	backends := []*config.Backend{{URL: backend.URL, Weight: 1}}
	lb := balancer.NewRoundRobin(backends, nil)
	rt := NewRouter(&config.RoutingConfig{
		Retry: &config.RetryConfig{Enabled: false},
	}, lb, lb.AllBackends())

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	client := backend.Client()
	resp, _, err := rt.ProxyRequest(req, []byte(`{"model":"test"}`), "test", client)
	if err != nil {
		t.Fatalf("ProxyRequest: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
}

func TestProxyRequest_Fallback(t *testing.T) {
	fallback := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"fallback"}`))
	}))
	defer fallback.Close()

	backends := []*config.Backend{
		{URL: "http://127.0.0.1:1", Weight: 1},
		{URL: fallback.URL, Weight: 1},
	}
	lb := balancer.NewRoundRobin(backends, nil)
	rt := NewRouter(&config.RoutingConfig{
		Retry: &config.RetryConfig{Enabled: false},
		Fallback: []config.FallbackRule{
			{
				Models:   []string{"test-model"},
				Primary:  []string{"http://127.0.0.1:1"},
				Fallback: []string{fallback.URL},
			},
		},
	}, lb, lb.AllBackends())

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	client := &http.Client{Timeout: 1 * time.Second}
	resp, _, err := rt.ProxyRequest(req, []byte(`{"model":"test-model"}`), "test-model", client)
	if err != nil {
		t.Fatalf("ProxyRequest: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
}

func TestProxyRequest_AllFail(t *testing.T) {
	backends := []*config.Backend{}
	lb := balancer.NewRoundRobin(backends, nil)
	rt := NewRouter(&config.RoutingConfig{
		Retry: &config.RetryConfig{Enabled: false},
	}, lb, lb.AllBackends())

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	client := &http.Client{}
	_, _, err := rt.ProxyRequest(req, []byte(`{}`), "test", client)
	if err == nil {
		t.Error("expected error when all backends fail")
	}
}
