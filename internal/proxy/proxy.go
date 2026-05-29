package proxy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"sync"
	"time"

	"llmproxy/internal/apierr"
	"llmproxy/internal/balancer"
	"llmproxy/internal/config"
	"llmproxy/internal/router"
)

var hopByHopHeaders = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"TE":                  true,
	"Trailers":            true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
}

var streamBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 4096)
		return &buf
	},
}

type RequestBody struct {
	Model  string `json:"model"`
	Stream bool   `json:"stream"`
}

type HandlerOptions struct {
	Config       *config.Config
	LoadBalancer balancer.LoadBalancer
	Router       *router.Router
}

type Handler struct {
	config       *config.Config
	loadBalancer balancer.LoadBalancer
	rt           *router.Router
	client       *http.Client
}

func NewHandlerWithOptions(opts *HandlerOptions) http.HandlerFunc {
	h := &Handler{
		config:       opts.Config,
		loadBalancer: opts.LoadBalancer,
		rt:           opts.Router,
		client:       newClient(opts.Config),
	}
	return h.ServeHTTP
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	if isInternalPath(path) {
		http.NotFound(w, r)
		return
	}

	if r.Method == "GET" && path == "/v1/models" {
		h.aggregateModels(w, r, path)
		return
	}

	if r.Method != "POST" && r.Method != "GET" {
		apierr.WriteJSON(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "Method not allowed")
		return
	}

	maxBody := 50 * 1024 * 1024
	if h.config.Server != nil && h.config.Server.MaxRequestBody > 0 {
		maxBody = h.config.Server.MaxRequestBody
	}
	lr := io.LimitReader(r.Body, int64(maxBody)+1)
	bodyBytes, err := io.ReadAll(lr)
	_ = r.Body.Close()
	if err != nil {
		slog.Error("读取请求体失败", "error", err)
		apierr.WriteJSON(w, http.StatusBadRequest, "BAD_REQUEST", "Bad request")
		return
	}
	if len(bodyBytes) > maxBody {
		apierr.WriteJSON(w, http.StatusRequestEntityTooLarge, "REQUEST_TOO_LARGE", "Request body too large")
		return
	}

	if len(bodyBytes) == 0 && r.Method == "GET" {
		bodyBytes = []byte("{}")
	}

	contentType := r.Header.Get("Content-Type")
	isMultipart := strings.HasPrefix(contentType, "multipart/form-data")

	var model string
	var isStream bool

	if isMultipart {
		model = extractModelFromMultipartBytes(bodyBytes, contentType)
	} else {
		var reqBody RequestBody
		if len(bodyBytes) > 0 {
			_ = json.Unmarshal(bodyBytes, &reqBody)
		}
		model = reqBody.Model
		isStream = reqBody.Stream
	}

	if route := matchCustomRoute(path, r.Method, h.config); route != nil {
		h.handleCustomRoute(w, r, bodyBytes, route)
		return
	}

	var resp *http.Response
	var backend *balancer.Backend
	var proxyErr error
	startTime := time.Now()

	if h.rt != nil {
		resp, backend, proxyErr = h.rt.ProxyRequest(r, bodyBytes, model, h.client)
	} else {
		backend = h.loadBalancer.Next()
		if backend == nil {
			slog.Warn("没有可用的健康后端")
			apierr.WriteJSON(w, http.StatusServiceUnavailable, "NO_HEALTHY_BACKEND", "No healthy backend")
			return
		}
		resp, proxyErr = h.proxyPost(r, backend.URL+path, bodyBytes, backend.Headers)
	}

	if proxyErr != nil {
		slog.Error("后端请求失败", "error", proxyErr)
		h.loadBalancer.RecordResult(backend, time.Since(startTime), proxyErr)
		apierr.WriteJSON(w, http.StatusBadGateway, "BACKEND_ERROR", "Backend error")
		return
	}
	defer func() { _ = resp.Body.Close() }()

	h.loadBalancer.RecordResult(backend, time.Since(startTime), nil)

	slog.Info("请求转发到后端", "backend", backend.URL, "model", model, "stream", isStream)
	writeResponse(w, resp, isStream)
}

func (h *Handler) handleCustomRoute(w http.ResponseWriter, r *http.Request, bodyBytes []byte, route *config.CustomRoute) {
	targetPath := r.URL.Path
	if route.Strip {
		targetPath = strings.TrimPrefix(r.URL.Path, route.Path)
		if targetPath == "" {
			targetPath = "/"
		}
	}

	targetURL := route.Backend + targetPath
	if r.URL.RawQuery != "" {
		targetURL += "?" + r.URL.RawQuery
	}

	resp, err := h.proxyRequest(r, r.Method, targetURL, bodyBytes, r.Header, route.Headers)
	if err != nil {
		slog.Error("自定义路由请求失败", "error", err)
		apierr.WriteJSON(w, http.StatusBadGateway, "BACKEND_ERROR", "Backend error")
		return
	}
	defer func() { _ = resp.Body.Close() }()

	copyResponse(w, resp)
}

func (h *Handler) aggregateModels(w http.ResponseWriter, r *http.Request, path string) {
	backends := h.loadBalancer.AllHealthy()
	if len(backends) == 0 {
		apierr.WriteJSON(w, http.StatusServiceUnavailable, "NO_HEALTHY_BACKEND", "No healthy backend")
		return
	}

	type result struct {
		data []modelItem
		err  error
	}

	results := make(chan result, len(backends))
	for _, backend := range backends {
		go func(b *balancer.Backend) {
			resp, err := h.proxyGet(r, b.URL+path, b.Headers)
			if err != nil {
				results <- result{err: err}
				return
			}
			defer func() { _ = resp.Body.Close() }()

			if resp.StatusCode != http.StatusOK {
				results <- result{err: fmt.Errorf("backend %s returned %d", b.URL, resp.StatusCode)}
				return
			}

			var models modelsResponse
			if err := json.NewDecoder(resp.Body).Decode(&models); err != nil {
				results <- result{err: err}
				return
			}
			results <- result{data: models.Data}
		}(backend)
	}

	seen := make(map[string]struct{})
	var allModels []modelItem
	for i := 0; i < len(backends); i++ {
		res := <-results
		if res.err != nil {
			slog.Warn("聚合模型列表失败", "error", res.err)
			continue
		}
		for _, m := range res.data {
			if _, ok := seen[m.ID]; !ok {
				seen[m.ID] = struct{}{}
				allModels = append(allModels, m)
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(modelsResponse{
		Object: "list",
		Data:   allModels,
	})
}

func (h *Handler) proxyGet(r *http.Request, targetURL string, headers map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(r.Context(), "GET", targetURL, nil)
	if err != nil {
		return nil, fmt.Errorf("创建 GET 请求失败: %w", err)
	}
	req.Header = r.Header.Clone()
	router.FilterSensitiveHeaders(req.Header)
	router.ApplyBackendHeaders(req, headers)
	return h.client.Do(req)
}

func (h *Handler) proxyPost(r *http.Request, targetURL string, body []byte, headers map[string]string) (*http.Response, error) {
	return h.proxyRequestWithContext(r, "POST", targetURL, body, r.Header, headers)
}

func (h *Handler) proxyRequest(r *http.Request, method, targetURL string, body []byte, header http.Header, headers map[string]string) (*http.Response, error) {
	return h.proxyRequestWithContext(r, method, targetURL, body, header, headers)
}

func (h *Handler) proxyRequestWithContext(r *http.Request, method, targetURL string, body []byte, header http.Header, headers map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(r.Context(), method, targetURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header = header.Clone()
	router.FilterSensitiveHeaders(req.Header)
	router.ApplyBackendHeaders(req, headers)
	return h.client.Do(req)
}

func newClient(cfg *config.Config) *http.Client {
	timeout := 60 * time.Second
	if cfg.Routing != nil && cfg.Routing.Timeout > 0 {
		timeout = cfg.Routing.Timeout
	}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			MaxIdleConns:        100,
			MaxIdleConnsPerHost: 10,
			IdleConnTimeout:     90 * time.Second,
		},
	}
}

func extractModelFromMultipartBytes(body []byte, contentType string) string {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return ""
	}
	boundary := params["boundary"]
	if boundary == "" {
		return ""
	}
	mr := multipart.NewReader(bytes.NewReader(body), boundary)
	for {
		part, err := mr.NextPart()
		if err != nil {
			break
		}
		if part.FormName() == "model" {
			var buf bytes.Buffer
			if _, err := io.Copy(&buf, part); err != nil {
				return ""
			}
			return strings.TrimSpace(buf.String())
		}
		io.Copy(io.Discard, part)
	}
	return ""
}

func matchCustomRoute(path, method string, cfg *config.Config) *config.CustomRoute {
	if cfg.Routing == nil {
		return nil
	}
	for i := range cfg.Routing.CustomRoutes {
		route := &cfg.Routing.CustomRoutes[i]
		if !strings.HasPrefix(path, route.Path) {
			continue
		}
		if len(route.Methods) > 0 {
			found := false
			for _, m := range route.Methods {
				if strings.EqualFold(m, method) {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		return route
	}
	return nil
}

func isInternalPath(path string) bool {
	return path == "/health" || strings.HasPrefix(path, "/admin/")
}

func writeResponse(w http.ResponseWriter, resp *http.Response, isStream bool) {
	if isStream {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(resp.StatusCode)

		flusher, _ := w.(http.Flusher)
		ctx := resp.Request.Context()
		bufPtr := streamBufPool.Get().(*[]byte)
		defer streamBufPool.Put(bufPtr)
		buf := *bufPtr
	loop:
		for {
			n, readErr := resp.Body.Read(buf)
			if n > 0 {
				if _, err := w.Write(buf[:n]); err != nil {
					break
				}
				if flusher != nil {
					flusher.Flush()
				}
			}
			if readErr != nil {
				break
			}
			select {
			case <-ctx.Done():
				break loop
			default:
			}
		}
		return
	}

	copyResponseHeaders(w, resp)
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

func copyResponse(w http.ResponseWriter, resp *http.Response) {
	copyResponseHeaders(w, resp)
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

func copyResponseHeaders(w http.ResponseWriter, resp *http.Response) {
	for k, v := range resp.Header {
		if hopByHopHeaders[k] {
			continue
		}
		w.Header()[k] = v
	}
}

type modelsResponse struct {
	Object string      `json:"object"`
	Data   []modelItem `json:"data"`
}

type modelItem struct {
	ID     string `json:"id"`
	Object string `json:"object"`
}
