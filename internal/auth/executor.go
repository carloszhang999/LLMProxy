package auth

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"llmproxy/internal/admin"
	"llmproxy/internal/config"
)

type AuthResult struct {
	Allow      bool           `json:"allow"`
	Message    string         `json:"message,omitempty"`
	StatusCode int            `json:"status_code"`
	StatusName string         `json:"status_name"`
	Metadata   map[string]any `json:"metadata,omitempty"`
}

func (r *AuthResult) HTTPStatusCode() int {
	if r.StatusCode > 0 {
		return r.StatusCode
	}
	if r.Allow {
		return 200
	}
	return 403
}

type ProviderResult struct {
	Found bool
	Data  map[string]any
	Error error
}

type Executor struct {
	config      *PipelineConfig
	providers   []Provider
	keyStore    *admin.KeyStore
	statusCodes *config.StatusCodes
}

func NewExecutor(cfg *PipelineConfig, keyStore *admin.KeyStore, statusCodes *config.StatusCodes) (*Executor, error) {
	if cfg == nil || !cfg.Enabled {
		return nil, nil
	}

	e := &Executor{
		config:      cfg,
		providers:   make([]Provider, 0),
		keyStore:    keyStore,
		statusCodes: statusCodes,
	}

	for _, pc := range cfg.Providers {
		if !pc.Enabled {
			continue
		}
		p, err := e.createProvider(pc)
		if err != nil {
			return nil, fmt.Errorf("创建 Provider [%s] 失败: %w", pc.Name, err)
		}
		e.providers = append(e.providers, p)
		slog.Info("鉴权管道: 已加载 Provider", "name", pc.Name, "type", p.Type())
	}

	if len(e.providers) == 0 {
		return nil, fmt.Errorf("鉴权管道: 没有启用的 Provider")
	}

	slog.Info("鉴权管道: 已加载 Provider", "count", len(e.providers), "mode", cfg.Mode)
	return e, nil
}

func (e *Executor) createProvider(cfg *ProviderConfig) (Provider, error) {
	switch cfg.Type {
	case ProviderTypeBuiltin:
		if e.keyStore == nil {
			return nil, fmt.Errorf("builtin provider 需要 KeyStore 实例，请确保已启用 admin")
		}
		return NewBuiltinProvider(cfg.Name, e.keyStore), nil
	case ProviderTypeHTTP:
		return NewHTTPProvider(cfg.Name, cfg.Config)
	default:
		return nil, fmt.Errorf("未知的 Provider 类型: %s (支持 builtin, http)", cfg.Type)
	}
}

func (e *Executor) Execute(ctx context.Context, apiKey string) (*AuthResult, error) {
	metadata := make(map[string]any)
	anyMatched := false
	anyError := false

	for _, p := range e.providers {
		result := p.Query(ctx, apiKey)

		if result.Error != nil {
			anyError = true
			slog.Warn("鉴权管道: Provider 查询错误", "provider", p.Name(), "error", result.Error)
			continue
		}
		if !result.Found {
			slog.Debug("鉴权管道: Provider 未找到 Key", "provider", p.Name())
			continue
		}

		anyMatched = true
		authResult := e.defaultAuthLogic(result.Data)

		for k, v := range authResult.Metadata {
			metadata[k] = v
		}

		switch e.config.Mode {
		case PipelineModeFirstMatch:
			if authResult.Allow {
				slog.Info("鉴权管道: Provider 验证通过", "provider", p.Name(), "mode", "first_match")
			} else {
				slog.Warn("鉴权管道: Provider 验证拒绝", "provider", p.Name(), "message", authResult.Message)
			}
			authResult.Metadata = metadata
			return authResult, nil

		case PipelineModeAll:
			if !authResult.Allow {
				slog.Warn("鉴权管道: Provider 验证拒绝", "provider", p.Name(), "message", authResult.Message)
				return authResult, nil
			}
			slog.Info("鉴权管道: Provider 验证通过，继续下一个", "provider", p.Name())
		}
	}

	if e.config.Mode == PipelineModeAll && anyMatched {
		return &AuthResult{Allow: true, Metadata: metadata}, nil
	}

	if !anyMatched && anyError {
		return &AuthResult{
			Allow:      false,
			StatusCode: 503,
			StatusName: "SERVICE_UNAVAILABLE",
			Message:    "所有鉴权服务不可用",
		}, nil
	}

	return e.buildStatusResult("NOT_FOUND", admin.KeyStatusActive), nil
}

func (e *Executor) defaultAuthLogic(data map[string]any) *AuthResult {
	if status, ok := getInt64(data, "status"); ok {
		switch admin.KeyStatus(status) {
		case admin.KeyStatusActive:
		case admin.KeyStatusDisabled:
			return e.buildStatusResult("DISABLED", admin.KeyStatusDisabled)
		case admin.KeyStatusQuotaExceeded:
			return e.buildStatusResult("QUOTA_EXCEEDED", admin.KeyStatusQuotaExceeded)
		case admin.KeyStatusExpired:
			return e.buildStatusResult("EXPIRED", admin.KeyStatusExpired)
		default:
			return e.buildStatusResult("INVALID", admin.KeyStatusDisabled)
		}
	}

	if expiresAt, ok := getInt64(data, "expires_at"); ok && expiresAt > 0 {
		if time.Now().Unix() > expiresAt {
			return e.buildStatusResult("EXPIRED", admin.KeyStatusExpired)
		}
	}
	if startsAt, ok := getInt64(data, "starts_at"); ok && startsAt > 0 {
		if time.Now().Unix() < startsAt {
			return e.buildStatusResult("DISABLED", admin.KeyStatusDisabled)
		}
	}

	metadata := make(map[string]any)
	if userID, ok := data["user_id"]; ok {
		metadata["user_id"] = userID
	}
	if name, ok := data["name"]; ok {
		metadata["name"] = name
	}

	return &AuthResult{Allow: true, StatusCode: 200, StatusName: "ACTIVE", Metadata: metadata}
}

func (e *Executor) buildStatusResult(statusName string, keyStatus admin.KeyStatus) *AuthResult {
	sc := e.getStatusConfig(statusName)
	if sc != nil {
		return &AuthResult{
			Allow:      sc.Allow,
			Message:    sc.Message,
			StatusCode: sc.HttpCode,
			StatusName: statusName,
		}
	}
	def := defaultStatusConfig(statusName)
	return &AuthResult{
		Allow:      def.Allow,
		Message:    def.Message,
		StatusCode: def.HttpCode,
		StatusName: statusName,
	}
}

func defaultStatusConfig(statusName string) *config.StatusCodeConfig {
	switch statusName {
	case "ACTIVE":
		return &config.StatusCodeConfig{Allow: true}
	case "DISABLED", "INVALID":
		return &config.StatusCodeConfig{Allow: false, HttpCode: 403, Message: "API Key 已被禁用"}
	case "EXPIRED":
		return &config.StatusCodeConfig{Allow: false, HttpCode: 403, Message: "API Key 已过期"}
	case "QUOTA_EXCEEDED":
		return &config.StatusCodeConfig{Allow: false, HttpCode: 429, Message: "额度已用尽"}
	case "NOT_FOUND":
		return &config.StatusCodeConfig{Allow: false, HttpCode: 401, Message: "无效的 API Key"}
	default:
		return &config.StatusCodeConfig{Allow: false, HttpCode: 403, Message: "API Key 已被禁用"}
	}
}

func (e *Executor) getStatusConfig(statusName string) *config.StatusCodeConfig {
	if e.statusCodes == nil {
		return nil
	}
	switch statusName {
	case "ACTIVE":
		return e.statusCodes.Active
	case "DISABLED", "INVALID":
		return e.statusCodes.Disabled
	case "EXPIRED":
		return e.statusCodes.Expired
	case "QUOTA_EXCEEDED":
		return e.statusCodes.QuotaExceeded
	case "NOT_FOUND":
		return e.statusCodes.NotFound
	default:
		return e.statusCodes.Disabled
	}
}

func (e *Executor) Close() error {
	for _, p := range e.providers {
		if err := p.Close(); err != nil {
			slog.Warn("关闭 Provider 失败", "provider", p.Name(), "error", err)
		}
	}
	return nil
}

func (e *Executor) GetHeaderNames() []string {
	if e.config == nil {
		return nil
	}
	return e.config.HeaderNames
}

func (e *Executor) ShouldSkip(path string) bool {
	if e.config == nil || len(e.config.SkipPaths) == 0 {
		return false
	}
	for _, p := range e.config.SkipPaths {
		if path == p || strings.HasPrefix(path, p+"/") {
			return true
		}
	}
	return false
}

func getInt64(data map[string]any, key string) (int64, bool) {
	v, ok := data[key]
	if !ok {
		return 0, false
	}
	switch val := v.(type) {
	case int64:
		return val, true
	case int:
		return int64(val), true
	case float64:
		return int64(val), true
	case json.Number:
		if i, err := val.Int64(); err == nil {
			return i, true
		}
		return 0, false
	case string:
		var i int64
		if n, _ := fmt.Sscanf(val, "%d", &i); n == 1 {
			return i, true
		}
		return 0, false
	}
	return 0, false
}
