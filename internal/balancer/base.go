package balancer

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"llmproxy/internal/config"
)

type Backend struct {
	URL     string
	Weight  int
	Headers map[string]string
	Healthy atomic.Bool
}

func (b *Backend) IsHealthy() bool {
	return b.Healthy.Load()
}

func (b *Backend) SetHealthy(healthy bool) {
	b.Healthy.Store(healthy)
}

type LoadBalancer interface {
	Next() *Backend
	SelectFrom(candidates []*Backend) *Backend
	AllHealthy() []*Backend
	AllBackends() []*Backend
	UpdateHealth(backend *Backend, healthy bool)
	RecordResult(backend *Backend, latency time.Duration, err error)
	Start(ctx context.Context)
}

type BaseLoadBalancer struct {
	backends     []*Backend
	healthCheck  *config.HealthCheckConfig
	httpClient   *http.Client
	mu           sync.Mutex
	strategyName string
	nextFunc     func([]*Backend) *Backend
	recordFunc   func(*Backend, time.Duration, error)
	wg           sync.WaitGroup
	sem          chan struct{}
}

func newBase(backends []*config.Backend, hc *config.HealthCheckConfig, strategyName string) *BaseLoadBalancer {
	b := &BaseLoadBalancer{
		backends:     make([]*Backend, 0, len(backends)),
		healthCheck:  hc,
		httpClient:   &http.Client{Timeout: 3 * time.Second},
		strategyName: strategyName,
		sem:          make(chan struct{}, 10),
	}
	for _, be := range backends {
		if be == nil {
			continue
		}
		w := be.Weight
		if w <= 0 {
			w = 1
		}
		bk := &Backend{URL: be.URL, Weight: w, Headers: be.Headers}
		bk.SetHealthy(true)
		b.backends = append(b.backends, bk)
	}
	return b
}

func (b *BaseLoadBalancer) Next() *Backend {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.nextFunc(b.backends)
}

func (b *BaseLoadBalancer) SelectFrom(candidates []*Backend) *Backend {
	if len(candidates) == 0 {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.nextFunc(candidates)
}

func (b *BaseLoadBalancer) AllHealthy() []*Backend {
	b.mu.Lock()
	defer b.mu.Unlock()
	result := make([]*Backend, 0, len(b.backends))
	for _, be := range b.backends {
		if be.IsHealthy() {
			result = append(result, be)
		}
	}
	return result
}

func (b *BaseLoadBalancer) AllBackends() []*Backend {
	b.mu.Lock()
	defer b.mu.Unlock()
	result := make([]*Backend, len(b.backends))
	copy(result, b.backends)
	return result
}

func (b *BaseLoadBalancer) UpdateHealth(backend *Backend, healthy bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	old := backend.IsHealthy()
	backend.SetHealthy(healthy)
	if old != healthy {
		if healthy {
			slog.Info("后端恢复健康", "url", backend.URL)
		} else {
			slog.Warn("后端不健康", "url", backend.URL)
		}
	}
}

func (b *BaseLoadBalancer) RecordResult(backend *Backend, latency time.Duration, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.recordFunc != nil {
		b.recordFunc(backend, latency, err)
	}
}

func (b *BaseLoadBalancer) Start(ctx context.Context) {
	if b.healthCheck == nil {
		slog.Info("健康检查未配置，跳过")
		return
	}

	slog.Info("健康检查已启动", "strategy", b.strategyName, "interval", b.healthCheck.Interval)

	ticker := time.NewTicker(b.healthCheck.Interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			b.wg.Wait()
			slog.Info("健康检查已停止")
			return
		case <-ticker.C:
			b.checkHealth()
		}
	}
}

func (b *BaseLoadBalancer) checkHealth() {
	for _, backend := range b.backends {
		b.wg.Add(1)
		b.sem <- struct{}{}
		go func(bk *Backend) {
			defer b.wg.Done()
			defer func() { <-b.sem }()
			healthy := b.isHealthy(bk)
			b.UpdateHealth(bk, healthy)
		}(backend)
	}
}

func (b *BaseLoadBalancer) isHealthy(backend *Backend) bool {
	if b.healthCheck == nil {
		return true
	}
	path := b.healthCheck.Path
	if path == "" {
		path = "/health"
	}
	resp, err := b.httpClient.Get(backend.URL + path)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()

	expected := b.healthCheck.ExpectedStatus
	if expected <= 0 {
		expected = 200
	}
	return resp.StatusCode == expected
}
