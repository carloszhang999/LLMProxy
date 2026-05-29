package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"llmproxy/internal/admin"
	"llmproxy/internal/config"
)

type ProviderType string

const (
	ProviderTypeBuiltin ProviderType = "builtin"
	ProviderTypeHTTP    ProviderType = "http"
)

type PipelineMode string

const (
	PipelineModeFirstMatch PipelineMode = "first_match"
	PipelineModeAll        PipelineMode = "all"
)

type ProviderConfig struct {
	Name    string         `yaml:"name"`
	Type    ProviderType   `yaml:"type"`
	Enabled bool           `yaml:"enabled"`
	Config  map[string]any `yaml:"config"`
}

type PipelineConfig struct {
	Enabled     bool              `yaml:"enabled"`
	HeaderNames []string          `yaml:"header_names"`
	SkipPaths   []string          `yaml:"skip_paths"`
	Mode        PipelineMode      `yaml:"mode"`
	Providers   []*ProviderConfig `yaml:"pipeline"`
}

func FromConfig(cfg *config.AuthConfig) *PipelineConfig {
	if cfg == nil || !cfg.Enabled {
		return nil
	}

	pc := &PipelineConfig{
		Enabled:     true,
		HeaderNames: cfg.HeaderNames,
		SkipPaths:   cfg.SkipPaths,
		Mode:        PipelineMode(cfg.Mode),
	}
	if pc.Mode == "" {
		pc.Mode = PipelineModeFirstMatch
	}

	if len(cfg.Pipeline) > 0 {
		for _, p := range cfg.Pipeline {
			pc.Providers = append(pc.Providers, &ProviderConfig{
				Name:    p.Name,
				Type:    ProviderType(p.Type),
				Enabled: p.Enabled,
				Config:  p.Config,
			})
		}
	} else {
		pc.Providers = append(pc.Providers, &ProviderConfig{
			Name:    "default_builtin",
			Type:    ProviderTypeBuiltin,
			Enabled: true,
		})
	}

	return pc
}

type Provider interface {
	Name() string
	Type() ProviderType
	Query(ctx context.Context, apiKey string) *ProviderResult
	Close() error
}

type BuiltinProvider struct {
	name     string
	keyStore *admin.KeyStore
}

func NewBuiltinProvider(name string, keyStore *admin.KeyStore) Provider {
	return &BuiltinProvider{name: name, keyStore: keyStore}
}

func (b *BuiltinProvider) Name() string       { return b.name }
func (b *BuiltinProvider) Type() ProviderType { return ProviderTypeBuiltin }
func (b *BuiltinProvider) Close() error       { return nil }

func (b *BuiltinProvider) Query(ctx context.Context, apiKey string) *ProviderResult {
	key, err := b.keyStore.Get(apiKey)
	if err != nil {
		return &ProviderResult{Found: false, Error: err}
	}
	if key == nil {
		return &ProviderResult{Found: false}
	}

	data := map[string]any{
		"status":     int(key.Status),
		"created_at": key.CreatedAt.Unix(),
		"updated_at": key.UpdatedAt.Unix(),
	}
	if key.Name != "" {
		data["name"] = key.Name
	}
	if key.UserID != "" {
		data["user_id"] = key.UserID
	}
	if key.StartsAt != nil {
		data["starts_at"] = key.StartsAt.Unix()
	}
	if key.ExpiresAt != nil {
		data["expires_at"] = key.ExpiresAt.Unix()
	}

	return &ProviderResult{Found: true, Data: data}
}

type HTTPProvider struct {
	name     string
	endpoint string
	method   string
	headers  map[string]string
	client   *http.Client
}

type httpAuthRequest struct {
	APIKey string `json:"api_key"`
}

type httpAuthResponse struct {
	Allow      bool           `json:"allow"`
	Message    string         `json:"message,omitempty"`
	StatusName string         `json:"status_name,omitempty"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

func NewHTTPProvider(name string, cfg map[string]any) (Provider, error) {
	endpoint, _ := cfg["endpoint"].(string)
	if endpoint == "" {
		return nil, fmt.Errorf("http provider [%s] 缺少 endpoint 配置", name)
	}

	method, _ := cfg["method"].(string)
	if method == "" {
		method = "POST"
	}

	timeout := 5 * time.Second
	if ts, ok := cfg["timeout"].(string); ok {
		if d, err := time.ParseDuration(ts); err == nil {
			timeout = d
		}
	}

	var headers map[string]string
	if h, ok := cfg["headers"].(map[string]any); ok {
		headers = make(map[string]string, len(h))
		for k, v := range h {
			if s, ok := v.(string); ok {
				headers[k] = s
			}
		}
	}

	return &HTTPProvider{
		name:     name,
		endpoint: endpoint,
		method:   method,
		headers:  headers,
		client:   &http.Client{Timeout: timeout},
	}, nil
}

func (h *HTTPProvider) Name() string       { return h.name }
func (h *HTTPProvider) Type() ProviderType { return ProviderTypeHTTP }

func (h *HTTPProvider) Query(ctx context.Context, apiKey string) *ProviderResult {
	bodyBytes, err := json.Marshal(httpAuthRequest{APIKey: apiKey})
	if err != nil {
		return &ProviderResult{Found: false, Error: fmt.Errorf("序列化请求失败: %w", err)}
	}

	req, err := http.NewRequestWithContext(ctx, h.method, h.endpoint, bytes.NewReader(bodyBytes))
	if err != nil {
		return &ProviderResult{Found: false, Error: fmt.Errorf("创建请求失败: %w", err)}
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range h.headers {
		req.Header.Set(k, v)
	}

	resp, err := h.client.Do(req)
	if err != nil {
		return &ProviderResult{Found: false, Error: fmt.Errorf("请求鉴权服务失败: %w", err)}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound {
		return &ProviderResult{Found: false}
	}
	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(resp.Body)
		return &ProviderResult{Found: false, Error: fmt.Errorf("鉴权服务返回 %d: %s", resp.StatusCode, string(respBody))}
	}

	var authResp httpAuthResponse
	if err := json.NewDecoder(resp.Body).Decode(&authResp); err != nil {
		return &ProviderResult{Found: false, Error: fmt.Errorf("解析鉴权响应失败: %w", err)}
	}

	data := map[string]any{
		"allow":       authResp.Allow,
		"message":     authResp.Message,
		"status_name": authResp.StatusName,
	}
	for k, v := range authResp.Metadata {
		data[k] = v
	}
	return &ProviderResult{Found: true, Data: data}
}

func (h *HTTPProvider) Close() error {
	h.client.CloseIdleConnections()
	return nil
}
