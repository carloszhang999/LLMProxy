package proxy

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"llmproxy/internal/balancer"
	"llmproxy/internal/config"
)

func TestIsInternalPath(t *testing.T) {
	if !isInternalPath("/health") {
		t.Error("/health should be internal")
	}
	if !isInternalPath("/admin/keys/create") {
		t.Error("/admin/ should be internal")
	}
	if isInternalPath("/v1/chat/completions") {
		t.Error("/v1/ should not be internal")
	}
}

func buildMultipartBody(t *testing.T, fields map[string]string) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for key, val := range fields {
		if err := w.WriteField(key, val); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), w.FormDataContentType()
}

func TestExtractModelFromMultipartBytes(t *testing.T) {
	body, contentType := buildMultipartBody(t, map[string]string{
		"model":  "whisper-1",
		"prompt": "transcribe this",
	})

	model := extractModelFromMultipartBytes(body, contentType)
	if model != "whisper-1" {
		t.Errorf("model = %q, want whisper-1", model)
	}
}

func TestExtractModelFromMultipartBytes_NoModel(t *testing.T) {
	body, contentType := buildMultipartBody(t, map[string]string{
		"prompt": "transcribe this",
	})

	model := extractModelFromMultipartBytes(body, contentType)
	if model != "" {
		t.Errorf("model = %q, want empty", model)
	}
}

func TestExtractModelFromMultipartBytes_InvalidContentType(t *testing.T) {
	model := extractModelFromMultipartBytes([]byte("data"), "application/json")
	if model != "" {
		t.Errorf("model = %q, want empty for non-multipart", model)
	}
}

func TestExtractModelFromMultipartBytes_EmptyBody(t *testing.T) {
	model := extractModelFromMultipartBytes(nil, "multipart/form-data; boundary=abc")
	if model != "" {
		t.Errorf("model = %q, want empty for empty body", model)
	}
}

func TestMatchCustomRoute(t *testing.T) {
	cfg := &config.Config{
		Routing: &config.RoutingConfig{
			CustomRoutes: []config.CustomRoute{
				{Path: "/custom", Backend: "http://custom-backend"},
				{Path: "/api/v2", Methods: []string{"POST"}, Backend: "http://v2-backend"},
			},
		},
	}

	route := matchCustomRoute("/custom/something", "GET", cfg)
	if route == nil || route.Backend != "http://custom-backend" {
		t.Error("should match /custom prefix")
	}

	route = matchCustomRoute("/api/v2/chat", "POST", cfg)
	if route == nil || route.Backend != "http://v2-backend" {
		t.Error("should match /api/v2 with POST method")
	}

	route = matchCustomRoute("/api/v2/chat", "GET", cfg)
	if route != nil {
		t.Error("should not match /api/v2 with GET method")
	}

	route = matchCustomRoute("/v1/chat", "POST", cfg)
	if route != nil {
		t.Error("should not match unmatched path")
	}
}

func TestMatchCustomRoute_NilRouting(t *testing.T) {
	cfg := &config.Config{}
	route := matchCustomRoute("/any", "GET", cfg)
	if route != nil {
		t.Error("expected nil with nil routing")
	}
}

func newTestHandler(lb balancer.LoadBalancer, cfg *config.Config) *Handler {
	if cfg == nil {
		cfg = &config.Config{}
	}
	return &Handler{
		config:       cfg,
		loadBalancer: lb,
		client:       newClient(cfg),
	}
}

func TestNewHandlerWithOptions_InternalPath(t *testing.T) {
	backends := []*config.Backend{{URL: "http://localhost:8081", Weight: 1}}
	loadBalancer := balancer.NewRoundRobin(backends, nil)

	opts := &HandlerOptions{
		Config:       &config.Config{},
		LoadBalancer: loadBalancer,
		Router:       nil,
	}
	handler := NewHandlerWithOptions(opts)

	req := httptest.NewRequest("GET", "/health", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Result().StatusCode != http.StatusNotFound {
		t.Errorf("internal path should return 404, got %d", w.Result().StatusCode)
	}
}

func TestNewHandlerWithOptions_MethodNotAllowed(t *testing.T) {
	backends := []*config.Backend{{URL: "http://localhost:8081", Weight: 1}}
	loadBalancer := balancer.NewRoundRobin(backends, nil)

	opts := &HandlerOptions{
		Config:       &config.Config{},
		LoadBalancer: loadBalancer,
		Router:       nil,
	}
	handler := NewHandlerWithOptions(opts)

	req := httptest.NewRequest("DELETE", "/v1/chat/completions", nil)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)

	if w.Result().StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("DELETE should return 405, got %d", w.Result().StatusCode)
	}
}

func TestCopyResponseHeaders(t *testing.T) {
	w := httptest.NewRecorder()
	resp := &http.Response{
		Header: http.Header{
			"Content-Type": []string{"application/json"},
			"X-Custom":     []string{"value"},
			"Connection":   []string{"keep-alive"},
		},
	}
	copyResponseHeaders(w, resp)

	if v := w.Header().Get("Content-Type"); v != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", v)
	}
	if v := w.Header().Get("X-Custom"); v != "value" {
		t.Errorf("X-Custom = %q, want value", v)
	}
	if v := w.Header().Get("Connection"); v != "" {
		t.Errorf("hop-by-hop Connection should be filtered, got %q", v)
	}
}

func TestWriteResponse_NonStream(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"result":"ok"}`))
	}))
	defer backend.Close()

	resp, _ := http.Get(backend.URL)
	defer resp.Body.Close()

	w := httptest.NewRecorder()
	writeResponse(w, resp, false)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
	}
	if w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", w.Header().Get("Content-Type"))
	}
	body := w.Body.String()
	if !strings.Contains(body, "ok") {
		t.Errorf("body = %q, should contain ok", body)
	}
}

func TestWriteResponse_Stream(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte("data: hello\n\n"))
		w.(http.Flusher).Flush()
	}))
	defer backend.Close()

	resp, _ := http.Get(backend.URL)
	defer resp.Body.Close()

	w := httptest.NewRecorder()
	writeResponse(w, resp, true)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
	}
	if w.Header().Get("Content-Type") != "text/event-stream" {
		t.Errorf("Content-Type = %q, want text/event-stream", w.Header().Get("Content-Type"))
	}
	if w.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", w.Header().Get("Cache-Control"))
	}
}

func TestAggregateModels(t *testing.T) {
	backend1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"object":"list","data":[{"id":"model-a","object":"model"},{"id":"model-b","object":"model"}]}`))
	}))
	defer backend1.Close()

	backend2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"object":"list","data":[{"id":"model-b","object":"model"},{"id":"model-c","object":"model"}]}`))
	}))
	defer backend2.Close()

	backends := []*config.Backend{
		{URL: backend1.URL, Weight: 1},
		{URL: backend2.URL, Weight: 1},
	}
	lb := balancer.NewRoundRobin(backends, nil)
	h := newTestHandler(lb, nil)

	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	w := httptest.NewRecorder()
	h.aggregateModels(w, req, "/v1/models")

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
	}
	body := w.Body.String()
	if !strings.Contains(body, "model-a") {
		t.Error("should contain model-a")
	}
	if !strings.Contains(body, "model-b") {
		t.Error("should contain model-b")
	}
	if !strings.Contains(body, "model-c") {
		t.Error("should contain model-c")
	}
}

func TestAggregateModels_NoBackends(t *testing.T) {
	backends := []*config.Backend{}
	lb := balancer.NewRoundRobin(backends, nil)
	h := newTestHandler(lb, nil)

	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	w := httptest.NewRecorder()
	h.aggregateModels(w, req, "/v1/models")

	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", w.Code, http.StatusServiceUnavailable)
	}
}

func TestHandleCustomRoute(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"custom":true}`))
	}))
	defer backend.Close()

	route := &config.CustomRoute{
		Path:    "/custom",
		Backend: backend.URL,
	}

	lb := balancer.NewRoundRobin(nil, nil)
	h := newTestHandler(lb, nil)

	req := httptest.NewRequest(http.MethodPost, "/custom/test", nil)
	req.Body = io.NopCloser(bytes.NewReader([]byte(`{}`)))
	w := httptest.NewRecorder()

	h.handleCustomRoute(w, req, []byte(`{}`), route)

	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
	}
}

func TestHandleCustomRoute_Strip(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/test" {
			t.Errorf("path = %q, want /test", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	route := &config.CustomRoute{
		Path:    "/custom",
		Backend: backend.URL,
		Strip:   true,
	}

	lb := balancer.NewRoundRobin(nil, nil)
	h := newTestHandler(lb, nil)

	req := httptest.NewRequest(http.MethodPost, "/custom/test", nil)
	w := httptest.NewRecorder()
	h.handleCustomRoute(w, req, nil, route)
}

func TestProxyRequestWithContext(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`ok`))
	}))
	defer backend.Close()

	h := newTestHandler(nil, nil)
	req := httptest.NewRequest(http.MethodPost, "/test", nil)
	resp, err := h.proxyRequestWithContext(req, http.MethodPost, backend.URL+"/test", []byte(`{}`), req.Header, nil)
	if err != nil {
		t.Fatalf("proxyRequestWithContext: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status = %d, want %d", resp.StatusCode, http.StatusOK)
	}
}

func TestProxyGet(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method = %q, want GET", r.Method)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	h := newTestHandler(nil, nil)
	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	resp, err := h.proxyGet(req, backend.URL+"/test", nil)
	if err != nil {
		t.Fatalf("proxyGet: %v", err)
	}
	defer resp.Body.Close()
}

func TestProxyPost(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %q, want POST", r.Method)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer backend.Close()

	h := newTestHandler(nil, nil)
	req := httptest.NewRequest(http.MethodPost, "/test", bytes.NewReader([]byte(`{}`)))
	resp, err := h.proxyPost(req, backend.URL+"/test", []byte(`{}`), nil)
	if err != nil {
		t.Fatalf("proxyPost: %v", err)
	}
	defer resp.Body.Close()
}

func TestCopyResponse(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Custom", "value")
		w.WriteHeader(http.StatusCreated)
		w.Write([]byte("created"))
	}))
	defer backend.Close()

	resp, _ := http.Get(backend.URL)
	defer resp.Body.Close()

	w := httptest.NewRecorder()
	copyResponse(w, resp)

	if w.Code != http.StatusCreated {
		t.Errorf("status = %d, want %d", w.Code, http.StatusCreated)
	}
	if w.Header().Get("X-Custom") != "value" {
		t.Errorf("X-Custom = %q, want value", w.Header().Get("X-Custom"))
	}
}
