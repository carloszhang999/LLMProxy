package balancer

import (
	"testing"
	"time"

	"llmproxy/internal/config"
)

func TestNewRoundRobin(t *testing.T) {
	backends := []*config.Backend{
		{URL: "http://a", Weight: 1},
		{URL: "http://b", Weight: 1},
		{URL: "http://c", Weight: 1},
	}
	lb := NewRoundRobin(backends, nil)
	if lb == nil {
		t.Fatal("NewRoundRobin returned nil")
	}

	seen := map[string]int{}
	for i := 0; i < 30; i++ {
		b := lb.Next()
		if b == nil {
			t.Fatal("Next() returned nil")
		}
		seen[b.URL]++
	}
	for _, url := range []string{"http://a", "http://b", "http://c"} {
		if seen[url] != 10 {
			t.Errorf("url %s seen %d times, want 10", url, seen[url])
		}
	}
}

func TestNewRoundRobin_Empty(t *testing.T) {
	lb := NewRoundRobin(nil, nil)
	if b := lb.Next(); b != nil {
		t.Errorf("expected nil for empty backends, got %v", b)
	}
}

func TestNewRoundRobin_SingleBackend(t *testing.T) {
	backends := []*config.Backend{{URL: "http://only", Weight: 1}}
	lb := NewRoundRobin(backends, nil)
	for i := 0; i < 5; i++ {
		b := lb.Next()
		if b == nil || b.URL != "http://only" {
			t.Errorf("expected http://only, got %v", b)
		}
	}
}

func TestNewRoundRobin_UnhealthySkipped(t *testing.T) {
	backends := []*config.Backend{
		{URL: "http://a", Weight: 1},
		{URL: "http://b", Weight: 1},
	}
	lb := NewRoundRobin(backends, nil)

	b := lb.AllBackends()[0]
	lb.UpdateHealth(b, false)

	for i := 0; i < 10; i++ {
		selected := lb.Next()
		if selected == nil || selected.URL != "http://b" {
			t.Errorf("expected http://b (only healthy), got %v", selected)
		}
	}
}

func TestNewRoundRobin_AllUnhealthy(t *testing.T) {
	backends := []*config.Backend{
		{URL: "http://a", Weight: 1},
		{URL: "http://b", Weight: 1},
	}
	lb := NewRoundRobin(backends, nil)
	for _, b := range lb.AllBackends() {
		lb.UpdateHealth(b, false)
	}
	if b := lb.Next(); b != nil {
		t.Errorf("expected nil when all unhealthy, got %v", b)
	}
}

func TestAllHealthy(t *testing.T) {
	backends := []*config.Backend{
		{URL: "http://a", Weight: 1},
		{URL: "http://b", Weight: 1},
		{URL: "http://c", Weight: 1},
	}
	lb := NewRoundRobin(backends, nil)

	healthy := lb.AllHealthy()
	if len(healthy) != 3 {
		t.Fatalf("AllHealthy() returned %d, want 3", len(healthy))
	}

	bs := lb.AllBackends()
	lb.UpdateHealth(bs[1], false)

	healthy = lb.AllHealthy()
	if len(healthy) != 2 {
		t.Fatalf("AllHealthy() after marking one unhealthy = %d, want 2", len(healthy))
	}
	for _, b := range healthy {
		if b.URL == "http://b" {
			t.Error("http://b should not be in healthy list")
		}
	}
}

func TestAllBackends(t *testing.T) {
	backends := []*config.Backend{
		{URL: "http://a", Weight: 1},
		{URL: "http://b", Weight: 2},
	}
	lb := NewRoundRobin(backends, nil)

	all := lb.AllBackends()
	if len(all) != 2 {
		t.Fatalf("AllBackends() returned %d, want 2", len(all))
	}
	if all[0].URL != "http://a" || all[1].URL != "http://b" {
		t.Errorf("AllBackends() URLs = %v", all)
	}
	if all[1].Weight != 2 {
		t.Errorf("Weight = %d, want 2", all[1].Weight)
	}
}

func TestUpdateHealth(t *testing.T) {
	backends := []*config.Backend{{URL: "http://a", Weight: 1}}
	lb := NewRoundRobin(backends, nil)

	b := lb.AllBackends()[0]
	if !b.IsHealthy() {
		t.Error("should start healthy")
	}
	lb.UpdateHealth(b, false)
	if b.IsHealthy() {
		t.Error("should be unhealthy after UpdateHealth(false)")
	}
	lb.UpdateHealth(b, true)
	if !b.IsHealthy() {
		t.Error("should be healthy after UpdateHealth(true)")
	}
}

func TestNewWeighted(t *testing.T) {
	backends := []*config.Backend{
		{URL: "http://a", Weight: 3},
		{URL: "http://b", Weight: 1},
	}
	lb := NewWeighted(backends, nil)
	if lb == nil {
		t.Fatal("NewWeighted returned nil")
	}

	counts := map[string]int{}
	for i := 0; i < 40; i++ {
		b := lb.Next()
		if b == nil {
			t.Fatal("Next() returned nil")
		}
		counts[b.URL]++
	}
	if counts["http://a"] <= counts["http://b"] {
		t.Errorf("expected http://a to be selected more than http://b, got a=%d b=%d", counts["http://a"], counts["http://b"])
	}
}

func TestNewWeighted_Empty(t *testing.T) {
	lb := NewWeighted(nil, nil)
	if b := lb.Next(); b != nil {
		t.Errorf("expected nil for empty backends, got %v", b)
	}
}

func TestNewLeastConnections(t *testing.T) {
	backends := []*config.Backend{
		{URL: "http://a", Weight: 1},
		{URL: "http://b", Weight: 1},
	}
	lb := NewLeastConnections(backends, nil)
	if lb == nil {
		t.Fatal("NewLeastConnections returned nil")
	}

	b1 := lb.Next()
	b2 := lb.Next()
	if b1 == nil || b2 == nil {
		t.Fatal("Next() returned nil")
	}
	if b1.URL == b2.URL {
		t.Errorf("expected different backends for least connections, got same: %s", b1.URL)
	}

	lb.RecordResult(b1, 0, nil)
	b3 := lb.Next()
	if b3 == nil {
		t.Fatal("Next() returned nil after RecordResult")
	}
	if b3.URL != b1.URL {
		t.Errorf("expected %s (freed), got %s", b1.URL, b3.URL)
	}
}

func TestNewLatencyBased(t *testing.T) {
	backends := []*config.Backend{
		{URL: "http://a", Weight: 1},
		{URL: "http://b", Weight: 1},
	}
	lb := NewLatencyBased(backends, nil)
	if lb == nil {
		t.Fatal("NewLatencyBased returned nil")
	}

	b1 := lb.Next()
	if b1 == nil {
		t.Fatal("Next() returned nil")
	}

	lb.RecordResult(b1, 10*time.Millisecond, nil)

	b2 := lb.Next()
	if b2 == nil {
		t.Fatal("Next() returned nil")
	}
}

func TestBackendHeaders(t *testing.T) {
	backends := []*config.Backend{
		{URL: "http://a", Weight: 1, Headers: map[string]string{"Authorization": "Bearer test"}},
	}
	lb := NewRoundRobin(backends, nil)

	b := lb.Next()
	if b == nil {
		t.Fatal("Next() returned nil")
	}
	if b.Headers["Authorization"] != "Bearer test" {
		t.Errorf("Headers[Authorization] = %q, want Bearer test", b.Headers["Authorization"])
	}
}

func TestDefaultWeight(t *testing.T) {
	backends := []*config.Backend{
		{URL: "http://a", Weight: 0},
		{URL: "http://b", Weight: -1},
	}
	lb := NewRoundRobin(backends, nil)

	all := lb.AllBackends()
	for _, b := range all {
		if b.Weight != 1 {
			t.Errorf("Weight = %d, want 1 (default)", b.Weight)
		}
	}
}
