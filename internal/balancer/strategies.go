package balancer

import (
	"sync/atomic"
	"time"

	"llmproxy/internal/config"
)

func NewRoundRobin(backends []*config.Backend, hc *config.HealthCheckConfig) LoadBalancer {
	b := newBase(backends, hc, "轮询")
	var current uint64
	b.nextFunc = func(bs []*Backend) *Backend {
		if len(bs) == 0 {
			return nil
		}
		start := atomic.AddUint64(&current, 1)
		for i := 0; i < len(bs); i++ {
			idx := int((start + uint64(i)) % uint64(len(bs)))
			be := bs[idx]
			if be.IsHealthy() {
				return be
			}
		}
		return nil
	}
	return b
}

func NewWeighted(backends []*config.Backend, hc *config.HealthCheckConfig) LoadBalancer {
	b := newBase(backends, hc, "加权轮询")
	type weightedState struct {
		currentWeights map[string]int
	}
	state := &weightedState{
		currentWeights: make(map[string]int),
	}
	for _, be := range b.backends {
		state.currentWeights[be.URL] = 0
	}
	b.nextFunc = func(bs []*Backend) *Backend {
		if len(bs) == 0 {
			return nil
		}
		for _, bk := range bs {
			if _, ok := state.currentWeights[bk.URL]; !ok {
				state.currentWeights[bk.URL] = 0
			}
		}
		totalWeight := 0
		for _, bk := range bs {
			if bk.IsHealthy() {
				totalWeight += bk.Weight
				state.currentWeights[bk.URL] += bk.Weight
			}
		}
		if totalWeight == 0 {
			return nil
		}
		var selected *Backend
		maxW := -1
		for _, bk := range bs {
			if bk.IsHealthy() && state.currentWeights[bk.URL] > maxW {
				maxW = state.currentWeights[bk.URL]
				selected = bk
			}
		}
		if selected == nil {
			return nil
		}
		state.currentWeights[selected.URL] -= totalWeight
		return selected
	}
	return b
}

func NewLeastConnections(backends []*config.Backend, hc *config.HealthCheckConfig) LoadBalancer {
	b := newBase(backends, hc, "最少连接数")
	concurrent := make(map[string]int)
	for _, be := range b.backends {
		concurrent[be.URL] = 0
	}
	b.nextFunc = func(bs []*Backend) *Backend {
		var selected *Backend
		minConn := int(^uint(0) >> 1)
		for _, be := range bs {
			if !be.IsHealthy() {
				continue
			}
			if _, ok := concurrent[be.URL]; !ok {
				concurrent[be.URL] = 0
			}
			if c := concurrent[be.URL]; c < minConn {
				minConn = c
				selected = be
			}
		}
		if selected != nil {
			concurrent[selected.URL]++
		}
		return selected
	}
	b.recordFunc = func(be *Backend, _ time.Duration, _ error) {
		if _, ok := concurrent[be.URL]; ok && concurrent[be.URL] > 0 {
			concurrent[be.URL]--
		}
	}
	return b
}

func NewLatencyBased(backends []*config.Backend, hc *config.HealthCheckConfig) LoadBalancer {
	b := newBase(backends, hc, "延迟优先")
	latencies := make(map[string]time.Duration)
	for _, be := range b.backends {
		latencies[be.URL] = 100 * time.Millisecond
	}
	b.nextFunc = func(bs []*Backend) *Backend {
		var selected *Backend
		minLat := time.Duration(1<<63 - 1)
		for _, be := range bs {
			if !be.IsHealthy() {
				continue
			}
			lat := latencies[be.URL]
			if lat == 0 {
				lat = 100 * time.Millisecond
			}
			if lat < minLat {
				minLat = lat
				selected = be
			}
		}
		return selected
	}
	b.recordFunc = func(be *Backend, latency time.Duration, err error) {
		if err != nil {
			return
		}
		old := latencies[be.URL]
		if old == 0 {
			latencies[be.URL] = latency
		} else {
			const alpha = 0.3
			latencies[be.URL] = time.Duration(alpha*float64(latency) + (1-alpha)*float64(old))
		}
	}
	return b
}
