package ratelimit

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"llmproxy/internal/auth"
	"llmproxy/internal/config"
	"llmproxy/internal/mask"
)

func TestTokenBucket_AllowWithinBurst(t *testing.T) {
	limiter := NewMemoryRateLimiter()
	defer limiter.Close()

	allowed, remaining, _, err := limiter.AllowN("test-key", 10, 1, 1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !allowed {
		t.Error("first request should be allowed")
	}
	if remaining != 9 {
		t.Errorf("remaining = %d, want 9 (burst=10, consumed 1, left 9)", remaining)
	}
}

func TestTokenBucket_ExceedBurst(t *testing.T) {
	limiter := NewMemoryRateLimiter()
	defer limiter.Close()

	for i := 0; i < 10; i++ {
		limiter.AllowN("test-key", 10, 1, 1)
	}

	allowed, _, retryAfter, _ := limiter.AllowN("test-key", 10, 1, 1)
	if allowed {
		t.Error("request exceeding burst should be rejected")
	}
	if retryAfter < time.Second {
		t.Errorf("retryAfter = %v, want >= 1s", retryAfter)
	}
}

func TestTokenBucket_TokenRefill(t *testing.T) {
	limiter := NewMemoryRateLimiter()
	defer limiter.Close()

	for i := 0; i < 10; i++ {
		limiter.AllowN("test-key", 10, 10, 1)
	}

	allowed, _, _, _ := limiter.AllowN("test-key", 10, 10, 1)
	if allowed {
		t.Error("should be rate limited")
	}

	time.Sleep(200 * time.Millisecond)

	allowed, _, _, _ = limiter.AllowN("test-key", 10, 10, 1)
	if !allowed {
		t.Error("should be allowed after token refill")
	}
}

func TestTokenBucket_RetryAfterCalculation(t *testing.T) {
	limiter := NewMemoryRateLimiter()
	defer limiter.Close()

	for i := 0; i < 5; i++ {
		limiter.AllowN("test-key", 5, 1, 1)
	}

	_, _, retryAfter, _ := limiter.AllowN("test-key", 5, 1, 1)
	if retryAfter < time.Second {
		t.Errorf("retryAfter = %v, want >= 1s for rate=1", retryAfter)
	}
}

func TestTokenBucket_RemainingCeil(t *testing.T) {
	limiter := NewMemoryRateLimiter()
	defer limiter.Close()

	limiter.AllowN("test-key", 10, 1, 1)

	remaining, err := limiter.Remaining("test-key")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if remaining < 0 {
		t.Errorf("remaining = %d, want >= 0", remaining)
	}
}

func TestTokenBucket_RemainingKeyNotFound(t *testing.T) {
	limiter := NewMemoryRateLimiter()
	defer limiter.Close()

	_, err := limiter.Remaining("nonexistent")
	if err == nil {
		t.Error("expected error for nonexistent key")
	}
}

func TestConcurrentIncrementDecrement(t *testing.T) {
	limiter := NewMemoryRateLimiter()
	defer limiter.Close()

	count, _ := limiter.IncrementConcurrent("test-key")
	if count != 1 {
		t.Errorf("first increment = %d, want 1", count)
	}

	count, _ = limiter.IncrementConcurrent("test-key")
	if count != 2 {
		t.Errorf("second increment = %d, want 2", count)
	}

	_ = limiter.DecrementConcurrent("test-key")
	count, _ = limiter.IncrementConcurrent("test-key")
	if count != 2 {
		t.Errorf("after decrement+increment = %d, want 2", count)
	}
}

func TestConcurrentDecrementNotBelowZero(t *testing.T) {
	limiter := NewMemoryRateLimiter()
	defer limiter.Close()

	_ = limiter.DecrementConcurrent("test-key")
	count, _ := limiter.IncrementConcurrent("test-key")
	if count != 1 {
		t.Errorf("after decrement on empty + increment = %d, want 1", count)
	}
}

func TestCleanupExpiredBuckets(t *testing.T) {
	limiter := NewMemoryRateLimiter().(*MemoryRateLimiter)
	defer limiter.Close()

	limiter.AllowN("old-key", 10, 1, 1)

	bucket, ok := limiter.getBucket("old-key")
	if !ok {
		t.Fatal("bucket should exist")
	}
	bucket.lastAccess = time.Now().Add(-31 * time.Minute)

	limiter.cleanup()

	_, ok = limiter.getBucket("old-key")
	if ok {
		t.Error("expired bucket should be cleaned up")
	}
}

func TestCleanupKeepsActiveBuckets(t *testing.T) {
	limiter := NewMemoryRateLimiter().(*MemoryRateLimiter)
	defer limiter.Close()

	limiter.AllowN("active-key", 10, 1, 1)

	limiter.cleanup()

	_, ok := limiter.getBucket("active-key")
	if !ok {
		t.Error("active bucket should not be cleaned up")
	}
}

func TestCleanupExpiredConcurrent(t *testing.T) {
	limiter := NewMemoryRateLimiter().(*MemoryRateLimiter)
	defer limiter.Close()

	limiter.IncrementConcurrent("old-concurrent")
	limiter.DecrementConcurrent("old-concurrent")

	entry, ok := limiter.getConcurrentEntry("old-concurrent")
	if !ok {
		t.Fatal("concurrent entry should exist")
	}
	entry.lastAccess = time.Now().Add(-31 * time.Minute)

	limiter.cleanup()

	_, ok = limiter.getConcurrentEntry("old-concurrent")
	if ok {
		t.Error("expired zero-count concurrent entry should be cleaned up")
	}
}

func TestCleanupKeepsActiveConcurrent(t *testing.T) {
	limiter := NewMemoryRateLimiter().(*MemoryRateLimiter)
	defer limiter.Close()

	limiter.IncrementConcurrent("active-concurrent")

	limiter.cleanup()

	_, ok := limiter.getConcurrentEntry("active-concurrent")
	if !ok {
		t.Error("active concurrent entry should not be cleaned up")
	}
}

func TestCleanupKeepsNonZeroConcurrent(t *testing.T) {
	limiter := NewMemoryRateLimiter().(*MemoryRateLimiter)
	defer limiter.Close()

	limiter.IncrementConcurrent("busy-key")

	entry, _ := limiter.getConcurrentEntry("busy-key")
	entry.lastAccess = time.Now().Add(-31 * time.Minute)

	limiter.cleanup()

	_, ok := limiter.getConcurrentEntry("busy-key")
	if !ok {
		t.Error("non-zero concurrent entry should not be cleaned up even if expired")
	}
}

func TestRateLimitMiddleware_GlobalAllowed(t *testing.T) {
	limiter := NewMemoryRateLimiter()
	defer limiter.Close()

	cfg := &config.RateLimitConfig{
		Enabled: true,
		Global: &config.GlobalLimit{
			Enabled:           true,
			RequestsPerSecond: 100,
			BurstSize:         200,
		},
	}

	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	})

	handler := RateLimitMiddleware(limiter, cfg, next)
	req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if !called {
		t.Error("next handler should be called when rate limit allows")
	}
}

func TestRateLimitMiddleware_GlobalRejected(t *testing.T) {
	limiter := NewMemoryRateLimiter()
	defer limiter.Close()

	cfg := &config.RateLimitConfig{
		Enabled: true,
		Global: &config.GlobalLimit{
			Enabled:           true,
			RequestsPerSecond: 100,
			BurstSize:         2,
		},
	}

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	handler := RateLimitMiddleware(limiter, cfg, next)

	for i := 0; i < 3; i++ {
		req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if i < 2 {
			if w.Result().StatusCode == http.StatusTooManyRequests {
				t.Errorf("request %d should not be rejected", i+1)
			}
		}
	}

	req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Result().StatusCode != http.StatusTooManyRequests {
		t.Error("request exceeding burst should be rejected with 429")
	}

	retryAfter := w.Header().Get("Retry-After")
	if retryAfter == "" {
		t.Error("Retry-After header should be set on 429 response")
	}
}

func TestRateLimitMiddleware_PerKeyRateLimit(t *testing.T) {
	limiter := NewMemoryRateLimiter()
	defer limiter.Close()

	cfg := &config.RateLimitConfig{
		Enabled: true,
		PerKey: &config.KeyLimit{
			Enabled:           true,
			RequestsPerSecond: 10,
			BurstSize:         2,
		},
	}

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	handler := RateLimitMiddleware(limiter, cfg, next)

	for i := 0; i < 3; i++ {
		req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
		req.Header.Set("Authorization", "Bearer test-api-key-123")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
	}

	req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	req.Header.Set("Authorization", "Bearer test-api-key-123")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Result().StatusCode != http.StatusTooManyRequests {
		t.Error("should be rejected after exceeding per-key burst")
	}
}

func TestRateLimitMiddleware_PerKeyConcurrentLimit(t *testing.T) {
	limiter := NewMemoryRateLimiter()
	defer limiter.Close()

	cfg := &config.RateLimitConfig{
		Enabled: true,
		PerKey: &config.KeyLimit{
			Enabled:           true,
			RequestsPerSecond: 100,
			BurstSize:         200,
			MaxConcurrent:     2,
		},
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	statusCodes := []int{}

	blockCh := make(chan struct{})

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-blockCh
	})

	handler := RateLimitMiddleware(limiter, cfg, next)

	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
			req.Header.Set("Authorization", "Bearer test-key")
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			mu.Lock()
			statusCodes = append(statusCodes, w.Result().StatusCode)
			mu.Unlock()
		}()
	}

	time.Sleep(100 * time.Millisecond)

	close(blockCh)
	wg.Wait()

	rejected := 0
	for _, code := range statusCodes {
		if code == http.StatusTooManyRequests {
			rejected++
		}
	}
	if rejected == 0 {
		t.Error("at least one request should be rejected due to concurrent limit")
	}
}

func TestRateLimitMiddleware_NoAPIKeySkipsPerKey(t *testing.T) {
	limiter := NewMemoryRateLimiter()
	defer limiter.Close()

	cfg := &config.RateLimitConfig{
		Enabled: true,
		PerKey: &config.KeyLimit{
			Enabled:           true,
			RequestsPerSecond: 1,
			BurstSize:         1,
		},
	}

	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
	})

	handler := RateLimitMiddleware(limiter, cfg, next)

	for i := 0; i < 5; i++ {
		req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
	}

	if !called {
		t.Error("requests without API key should pass through per-key limit")
	}
}

func TestExtractRateLimitAPIKey_Bearer(t *testing.T) {
	h := http.Header{}
	h.Set("Authorization", "Bearer sk-1234567890")
	key := auth.ExtractAPIKey(h, nil)
	if key != "sk-1234567890" {
		t.Errorf("key = %q, want sk-1234567890", key)
	}
}

func TestExtractRateLimitAPIKey_XAPIKey(t *testing.T) {
	h := http.Header{}
	h.Set("X-API-Key", "my-key")
	key := auth.ExtractAPIKey(h, nil)
	if key != "my-key" {
		t.Errorf("key = %q, want my-key", key)
	}
}

func TestExtractRateLimitAPIKey_Empty(t *testing.T) {
	h := http.Header{}
	key := auth.ExtractAPIKey(h, nil)
	if key != "" {
		t.Errorf("key = %q, want empty", key)
	}
}

func TestMaskKey(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"short", "****"},
		{"sk-1234567890abcdef", "sk-1****cdef"},
		{"12345678", "****"},
		{"123456789", "1234****6789"},
	}
	for _, tt := range tests {
		got := mask.Key(tt.input)
		if got != tt.want {
			t.Errorf("mask.Key(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}

func TestRateLimitMiddleware_ResponseHeaders(t *testing.T) {
	limiter := NewMemoryRateLimiter()
	defer limiter.Close()

	cfg := &config.RateLimitConfig{
		Enabled: true,
		Global: &config.GlobalLimit{
			Enabled:           true,
			RequestsPerSecond: 100,
			BurstSize:         200,
		},
	}

	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	handler := RateLimitMiddleware(limiter, cfg, next)

	req := httptest.NewRequest("POST", "/v1/chat/completions", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if v := w.Header().Get("X-RateLimit-Limit"); v != "100" {
		t.Errorf("X-RateLimit-Limit = %q, want 100", v)
	}
	if v := w.Header().Get("X-RateLimit-Remaining"); v == "" {
		t.Error("X-RateLimit-Remaining should be set")
	}
}
