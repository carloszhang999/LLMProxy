package router

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"llmproxy/internal/balancer"
	"llmproxy/internal/config"
)

type Router struct {
	config       *config.RoutingConfig
	loadBalancer balancer.LoadBalancer
	backendMap   map[string]*balancer.Backend
}

func NewRouter(cfg *config.RoutingConfig, loadBalancer balancer.LoadBalancer, backends []*balancer.Backend) *Router {
	backendMap := make(map[string]*balancer.Backend)
	for _, b := range backends {
		backendMap[b.URL] = b
	}
	return &Router{config: cfg, loadBalancer: loadBalancer, backendMap: backendMap}
}

func (r *Router) ProxyRequest(req *http.Request, bodyBytes []byte, model string, client *http.Client) (*http.Response, *balancer.Backend, error) {
	rule := r.findFallbackRule(model)
	if rule == nil {
		return r.proxyWithRetry(req, bodyBytes, nil, client)
	}

	healthyPrimaries := r.healthyBackends(rule.Primary)
	if len(healthyPrimaries) > 0 {
		selected := r.loadBalancer.SelectFrom(healthyPrimaries)
		if selected != nil {
			resp, backend, err := r.proxyWithRetry(req, bodyBytes, selected, client)
			if err == nil {
				return resp, backend, nil
			}
			slog.Warn("主后端失败", "url", selected.URL, "error", err)
		}
	}

	for _, fallbackURL := range rule.Fallback {
		backend := r.backendMap[fallbackURL]
		if backend == nil || !backend.IsHealthy() {
			continue
		}
		slog.Info("故障转移到", "url", fallbackURL)
		resp, backend, err := r.proxyWithRetry(req, bodyBytes, backend, client)
		if err == nil {
			return resp, backend, nil
		}
		slog.Warn("备用后端失败", "url", fallbackURL, "error", err)
	}

	return nil, nil, fmt.Errorf("所有后端均失败，模型: %s", model)
}

func (r *Router) healthyBackends(urls []string) []*balancer.Backend {
	var result []*balancer.Backend
	for _, u := range urls {
		if b, ok := r.backendMap[u]; ok && b.IsHealthy() {
			result = append(result, b)
		}
	}
	return result
}

func (r *Router) proxyWithRetry(req *http.Request, bodyBytes []byte, backend *balancer.Backend, client *http.Client) (*http.Response, *balancer.Backend, error) {
	var resp *http.Response
	var selected *balancer.Backend
	var lastErr error

	err := retryRequest(req.Context(), r.config.Retry, func() (int, error) {
		if backend == nil {
			selected = r.loadBalancer.Next()
			if selected == nil {
				return 503, fmt.Errorf("没有可用的健康后端")
			}
		} else {
			selected = backend
		}

		proxyReq, err := http.NewRequestWithContext(req.Context(), req.Method, selected.URL+req.URL.Path, bytes.NewReader(bodyBytes))
		if err != nil {
			return 0, err
		}
		proxyReq.Header = req.Header.Clone()
		FilterSensitiveHeaders(proxyReq.Header)
		ApplyBackendHeaders(proxyReq, selected.Headers)

		start := time.Now()
		resp, err = client.Do(proxyReq)
		r.loadBalancer.RecordResult(selected, time.Since(start), err)

		if err != nil {
			lastErr = err
			return 0, err
		}
		if resp.StatusCode >= 500 {
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			return resp.StatusCode, nil
		}
		if resp.StatusCode == 429 {
			lastErr = fmt.Errorf("HTTP 429")
			return resp.StatusCode, fmt.Errorf("rate limited by backend")
		}
		lastErr = nil
		return resp.StatusCode, nil
	})

	if err != nil {
		if lastErr != nil {
			return nil, selected, lastErr
		}
		return nil, selected, err
	}
	return resp, selected, nil
}

func (r *Router) findFallbackRule(model string) *config.FallbackRule {
	if r.config == nil || len(r.config.Fallback) == 0 {
		return nil
	}
	for i := range r.config.Fallback {
		rule := &r.config.Fallback[i]
		if len(rule.Models) == 0 {
			return rule
		}
		for _, m := range rule.Models {
			if m == model {
				return rule
			}
			if strings.HasSuffix(m, "*") && strings.HasPrefix(model, m[:len(m)-1]) {
				return rule
			}
		}
	}
	return nil
}

func shouldRetry(err error, statusCode int) bool {
	if err != nil {
		return true
	}
	return statusCode >= 500
}

func calculateBackoff(attempt int, cfg *config.RetryConfig) time.Duration {
	if attempt <= 0 {
		return 0
	}
	wait := float64(cfg.InitialWait)
	for i := 1; i < attempt; i++ {
		wait *= cfg.Multiplier
	}
	d := time.Duration(wait)
	if d > cfg.MaxWait {
		d = cfg.MaxWait
	}
	return d
}

func retryRequest(ctx context.Context, cfg *config.RetryConfig, fn func() (int, error)) error {
	if cfg == nil || !cfg.Enabled {
		_, err := fn()
		return err
	}

	var lastErr error
	var lastStatusCode int

	for attempt := 0; attempt <= cfg.MaxRetries; attempt++ {
		if attempt > 0 {
			wait := calculateBackoff(attempt, cfg)
			slog.Info("重试中", "attempt", attempt, "max_retries", cfg.MaxRetries, "wait", wait)
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return ctx.Err()
			}
		}

		statusCode, err := fn()
		lastStatusCode = statusCode
		lastErr = err

		if err == nil && statusCode >= 200 && statusCode < 300 {
			return nil
		}

		if !shouldRetry(err, statusCode) {
			return lastErr
		}
	}

	if lastErr != nil {
		return fmt.Errorf("重试失败: %w", lastErr)
	}
	return fmt.Errorf("重试失败: HTTP %d", lastStatusCode)
}

var sensitiveRequestHeaders = map[string]bool{
	"Authorization":       true,
	"Cookie":              true,
	"Set-Cookie":          true,
	"X-Admin-Token":       true,
	"X-Forwarded-For":     true,
	"X-Real-Ip":           true,
	"X-Request-Id":        true,
	"Www-Authenticate":    true,
	"Proxy-Authorization": true,
}

func FilterSensitiveHeaders(h http.Header) {
	for k := range h {
		if sensitiveRequestHeaders[k] {
			delete(h, k)
		}
	}
}

func ApplyBackendHeaders(req *http.Request, headers map[string]string) {
	for k, v := range headers {
		req.Header.Set(k, v)
	}
}
