package ratelimit

import (
	"fmt"
	"log/slog"
	"net/http"
	"strconv"

	"llmproxy/internal/apierr"
	"llmproxy/internal/auth"
	"llmproxy/internal/config"
	"llmproxy/internal/mask"
)

func RateLimitMiddleware(limiter RateLimiter, cfg *config.RateLimitConfig, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cfg.Global != nil && cfg.Global.Enabled {
			burst := cfg.Global.BurstSize
			if burst <= 0 {
				burst = cfg.Global.RequestsPerSecond * 2
			}
			allowed, remaining, retryAfter, _ := limiter.AllowN("global", int64(burst), int64(cfg.Global.RequestsPerSecond), 1)
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(cfg.Global.RequestsPerSecond))
			w.Header().Set("X-RateLimit-Remaining", strconv.FormatInt(remaining, 10))
			if !allowed {
				w.Header().Set("Retry-After", strconv.FormatInt(int64(retryAfter.Seconds()), 10))
				slog.Warn("全局限流: 请求被拒绝")
				apierr.WriteJSON(w, http.StatusTooManyRequests, "RATE_LIMIT_EXCEEDED", "Global rate limit exceeded")
				return
			}
		}

		apiKey := auth.APIKeyFromContext(r.Context())
		if apiKey == "" {
			apiKey = auth.ExtractAPIKey(r.Header, nil)
		}
		if apiKey != "" && cfg.PerKey != nil && cfg.PerKey.Enabled {
			key := fmt.Sprintf("ratelimit:key:%s", apiKey)
			burst := cfg.PerKey.BurstSize
			if burst <= 0 {
				burst = cfg.PerKey.RequestsPerSecond * 2
			}
			allowed, remaining, retryAfter, _ := limiter.AllowN(key, int64(burst), int64(cfg.PerKey.RequestsPerSecond), 1)
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(cfg.PerKey.RequestsPerSecond))
			w.Header().Set("X-RateLimit-Remaining", strconv.FormatInt(remaining, 10))
			if !allowed {
				w.Header().Set("Retry-After", strconv.FormatInt(int64(retryAfter.Seconds()), 10))
				slog.Warn("Key 级限流: 请求被拒绝", "key", mask.Key(apiKey))
				apierr.WriteJSON(w, http.StatusTooManyRequests, "RATE_LIMIT_EXCEEDED", "Rate limit exceeded")
				return
			}

			if cfg.PerKey.MaxConcurrent > 0 {
				ck := fmt.Sprintf("concurrent:key:%s", apiKey)
				current, _ := limiter.IncrementConcurrent(ck)
				if current > int64(cfg.PerKey.MaxConcurrent) {
					_ = limiter.DecrementConcurrent(ck)
					slog.Warn("并发数限流: 请求被拒绝", "key", mask.Key(apiKey), "concurrent", current)
					apierr.WriteJSON(w, http.StatusTooManyRequests, "CONCURRENT_LIMIT_EXCEEDED", "Concurrent limit exceeded")
					return
				}
				defer func() { _ = limiter.DecrementConcurrent(ck) }()
			}
		}

		next.ServeHTTP(w, r)
	})
}
