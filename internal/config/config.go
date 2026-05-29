package config

import (
	"fmt"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

var validLoadBalanceStrategies = map[string]bool{
	"round_robin":       true,
	"weighted":          true,
	"least_connections": true,
	"latency_based":     true,
}

type ServerConfig struct {
	Listen         string        `yaml:"listen"`
	ReadTimeout    time.Duration `yaml:"read_timeout"`
	WriteTimeout   time.Duration `yaml:"write_timeout"`
	IdleTimeout    time.Duration `yaml:"idle_timeout"`
	MaxHeaderBytes int           `yaml:"max_header_bytes"`
	MaxRequestBody int           `yaml:"max_request_body"`
	CORS           *CORSConfig   `yaml:"cors"`
	TLS            *TLSConfig    `yaml:"tls"`
}

type CORSConfig struct {
	Enabled          bool     `yaml:"enabled"`
	AllowedOrigins   []string `yaml:"allowed_origins"`
	AllowedMethods   []string `yaml:"allowed_methods"`
	AllowedHeaders   []string `yaml:"allowed_headers"`
	AllowCredentials bool     `yaml:"allow_credentials"`
	MaxAge           int      `yaml:"max_age"`
}

type TLSConfig struct {
	Enabled  bool   `yaml:"enabled"`
	CertFile string `yaml:"cert_file"`
	KeyFile  string `yaml:"key_file"`
}

type Backend struct {
	URL     string            `yaml:"url"`
	Weight  int               `yaml:"weight"`
	Headers map[string]string `yaml:"headers"`
}

type CustomRoute struct {
	Path    string            `yaml:"path"`
	Methods []string          `yaml:"methods"`
	Backend string            `yaml:"backend"`
	Headers map[string]string `yaml:"headers"`
	Strip   bool              `yaml:"strip"`
}

type RoutingConfig struct {
	Enabled      bool           `yaml:"enabled"`
	LoadBalance  string         `yaml:"load_balance"`
	Timeout      time.Duration  `yaml:"timeout"`
	Retry        *RetryConfig   `yaml:"retry"`
	Fallback     []FallbackRule `yaml:"fallback"`
	CustomRoutes []CustomRoute  `yaml:"custom_routes"`
}

type RetryConfig struct {
	Enabled     bool          `yaml:"enabled"`
	MaxRetries  int           `yaml:"max_retries"`
	InitialWait time.Duration `yaml:"initial_wait"`
	MaxWait     time.Duration `yaml:"max_wait"`
	Multiplier  float64       `yaml:"multiplier"`
}

type FallbackRule struct {
	Models   []string `yaml:"models"`
	Primary  []string `yaml:"primary"`
	Fallback []string `yaml:"fallback"`
}

type AuthConfig struct {
	Enabled     bool            `yaml:"enabled"`
	Mode        string          `yaml:"mode"`
	SkipPaths   []string        `yaml:"skip_paths"`
	HeaderNames []string        `yaml:"header_names"`
	Pipeline    []*AuthProvider `yaml:"pipeline"`
	StatusCodes *StatusCodes    `yaml:"status_codes"`
}

type StatusCodeConfig struct {
	Allow    bool   `yaml:"allow"`
	HttpCode int    `yaml:"http_code"`
	Message  string `yaml:"message"`
}

type StatusCodes struct {
	Active        *StatusCodeConfig `yaml:"active"`
	Disabled      *StatusCodeConfig `yaml:"disabled"`
	Expired       *StatusCodeConfig `yaml:"expired"`
	QuotaExceeded *StatusCodeConfig `yaml:"quota_exceeded"`
	NotFound      *StatusCodeConfig `yaml:"not_found"`
}

type AuthProvider struct {
	Name    string         `yaml:"name"`
	Type    string         `yaml:"type"`
	Enabled bool           `yaml:"enabled"`
	Config  map[string]any `yaml:"config"`
}

type RateLimitConfig struct {
	Enabled bool         `yaml:"enabled"`
	Global  *GlobalLimit `yaml:"global"`
	PerKey  *KeyLimit    `yaml:"per_key"`
}

type GlobalLimit struct {
	Enabled           bool `yaml:"enabled"`
	RequestsPerSecond int  `yaml:"requests_per_second"`
	BurstSize         int  `yaml:"burst_size"`
}

type KeyLimit struct {
	Enabled           bool `yaml:"enabled"`
	RequestsPerSecond int  `yaml:"requests_per_second"`
	MaxConcurrent     int  `yaml:"max_concurrent"`
	BurstSize         int  `yaml:"burst_size"`
}

type HealthCheckConfig struct {
	Enabled        bool          `yaml:"enabled"`
	Interval       time.Duration `yaml:"interval"`
	Path           string        `yaml:"path"`
	ExpectedStatus int           `yaml:"expected_status"`
}

type AdminConfig struct {
	Enabled bool   `yaml:"enabled"`
	Token   string `yaml:"token"`
	Listen  string `yaml:"listen"`
	DBPath  string `yaml:"db_path"`
}

type Config struct {
	Server      *ServerConfig      `yaml:"server"`
	Backends    []*Backend         `yaml:"backends"`
	Auth        *AuthConfig        `yaml:"auth"`
	Admin       *AdminConfig       `yaml:"admin"`
	RateLimit   *RateLimitConfig   `yaml:"rate_limit"`
	Routing     *RoutingConfig     `yaml:"routing"`
	HealthCheck *HealthCheckConfig `yaml:"health_check"`
}

const defaultListen = ":8000"

func (c *Config) GetListen() string {
	if c.Server != nil && c.Server.Listen != "" {
		return c.Server.Listen
	}
	return defaultListen
}

func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读取配置文件失败: %w", err)
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("解析配置文件失败: %w", err)
	}

	cfg.applyDefaults()

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("配置验证失败: %w", err)
	}

	return &cfg, nil
}

func (c *Config) Validate() error {
	if len(c.Backends) == 0 {
		return fmt.Errorf("backends 不能为空")
	}
	for i, b := range c.Backends {
		if b.URL == "" {
			return fmt.Errorf("backends[%d].url 不能为空", i)
		}
	}

	if c.Server != nil {
		if c.Server.ReadTimeout < 0 {
			return fmt.Errorf("server.read_timeout 不能为负数")
		}
		if c.Server.WriteTimeout < 0 {
			return fmt.Errorf("server.write_timeout 不能为负数")
		}
		if c.Server.IdleTimeout < 0 {
			return fmt.Errorf("server.idle_timeout 不能为负数")
		}
		if c.Server.MaxHeaderBytes < 0 {
			return fmt.Errorf("server.max_header_bytes 不能为负数")
		}
		if c.Server.MaxRequestBody < 0 {
			return fmt.Errorf("server.max_request_body 不能为负数")
		}
		if c.Server.TLS != nil && c.Server.TLS.Enabled {
			if c.Server.TLS.CertFile == "" {
				return fmt.Errorf("server.tls.cert_file 不能为空")
			}
			if c.Server.TLS.KeyFile == "" {
				return fmt.Errorf("server.tls.key_file 不能为空")
			}
		}
	}

	if c.Routing != nil && c.Routing.Enabled {
		if !validLoadBalanceStrategies[c.Routing.LoadBalance] {
			return fmt.Errorf("routing.load_balance 无效: %q (支持: round_robin, weighted, least_connections, latency_based)", c.Routing.LoadBalance)
		}
		if c.Routing.Timeout < 0 {
			return fmt.Errorf("routing.timeout 不能为负数")
		}
		if c.Routing.Retry != nil && c.Routing.Retry.Enabled {
			if c.Routing.Retry.MaxRetries < 0 {
				return fmt.Errorf("routing.retry.max_retries 不能为负数")
			}
			if c.Routing.Retry.Multiplier < 1.0 {
				return fmt.Errorf("routing.retry.multiplier 不能小于 1.0")
			}
		}
		for i, route := range c.Routing.CustomRoutes {
			if route.Path == "" {
				return fmt.Errorf("routing.custom_routes[%d].path 不能为空", i)
			}
			if route.Backend == "" {
				return fmt.Errorf("routing.custom_routes[%d].backend 不能为空", i)
			}
		}
	}

	if c.Auth != nil && c.Auth.Enabled {
		if c.Auth.Mode != "" && c.Auth.Mode != "first_match" && c.Auth.Mode != "all" {
			return fmt.Errorf("auth.mode 无效: %q (支持: first_match, all)", c.Auth.Mode)
		}
	}

	if c.Admin != nil && c.Admin.Enabled {
		if c.Admin.Listen != "" && c.Admin.Listen == c.GetListen() {
			return fmt.Errorf("admin.listen 不能与 server.listen 相同")
		}
	}

	if c.RateLimit != nil && c.RateLimit.Enabled {
		if c.RateLimit.Global != nil && c.RateLimit.Global.Enabled {
			if c.RateLimit.Global.RequestsPerSecond <= 0 {
				return fmt.Errorf("rate_limit.global.requests_per_second 必须大于 0")
			}
		}
		if c.RateLimit.PerKey != nil && c.RateLimit.PerKey.Enabled {
			if c.RateLimit.PerKey.RequestsPerSecond <= 0 {
				return fmt.Errorf("rate_limit.per_key.requests_per_second 必须大于 0")
			}
		}
	}

	if c.HealthCheck != nil && c.HealthCheck.Enabled {
		if c.HealthCheck.Interval <= 0 {
			return fmt.Errorf("health_check.interval 必须大于 0")
		}
	}

	return nil
}

func (c *Config) applyDefaults() {
	c.applyServerDefaults()
	c.applyHealthCheckDefaults()
	c.applyRoutingDefaults()
	c.applyAuthDefaults()
	c.applyAdminDefaults()
	c.applyRateLimitDefaults()
}

func (c *Config) applyServerDefaults() {
	if c.Server == nil {
		c.Server = &ServerConfig{}
	}
	if c.Server.Listen == "" {
		c.Server.Listen = defaultListen
	}
	if c.Server.ReadTimeout == 0 {
		c.Server.ReadTimeout = 30 * time.Second
	}
	if c.Server.WriteTimeout == 0 {
		c.Server.WriteTimeout = 60 * time.Second
	}
	if c.Server.IdleTimeout == 0 {
		c.Server.IdleTimeout = 120 * time.Second
	}
	if c.Server.MaxHeaderBytes == 0 {
		c.Server.MaxHeaderBytes = 1 << 20
	}
	if c.Server.MaxRequestBody == 0 {
		c.Server.MaxRequestBody = 50 * 1024 * 1024
	}
}

func (c *Config) applyHealthCheckDefaults() {
	if hc := c.HealthCheck; hc != nil {
		if hc.Interval == 0 {
			hc.Interval = 30 * time.Second
		}
		if hc.Path == "" {
			hc.Path = "/health"
		}
		if hc.ExpectedStatus == 0 {
			hc.ExpectedStatus = 200
		}
	}
}

func (c *Config) applyRoutingDefaults() {
	if r := c.Routing; r != nil {
		if r.LoadBalance == "" {
			r.LoadBalance = "round_robin"
		}
		if r.Timeout == 0 {
			r.Timeout = 60 * time.Second
		}
		if retry := r.Retry; retry != nil && retry.Enabled {
			if retry.MaxRetries == 0 {
				retry.MaxRetries = 3
			}
			if retry.InitialWait == 0 {
				retry.InitialWait = 1 * time.Second
			}
			if retry.MaxWait == 0 {
				retry.MaxWait = 10 * time.Second
			}
			if retry.Multiplier == 0 {
				retry.Multiplier = 2.0
			}
		}
	}
}

func (c *Config) applyAuthDefaults() {
	if a := c.Auth; a != nil && a.Enabled {
		if a.Mode == "" {
			a.Mode = "first_match"
		}
		if a.StatusCodes == nil {
			a.StatusCodes = &StatusCodes{}
		}
		sc := a.StatusCodes
		if sc.Active == nil {
			sc.Active = &StatusCodeConfig{Allow: true}
		}
		if sc.Disabled == nil {
			sc.Disabled = &StatusCodeConfig{Allow: false, HttpCode: 403, Message: "API Key 已被禁用"}
		}
		if sc.Expired == nil {
			sc.Expired = &StatusCodeConfig{Allow: false, HttpCode: 403, Message: "API Key 已过期"}
		}
		if sc.QuotaExceeded == nil {
			sc.QuotaExceeded = &StatusCodeConfig{Allow: false, HttpCode: 429, Message: "额度已用尽"}
		}
		if sc.NotFound == nil {
			sc.NotFound = &StatusCodeConfig{Allow: false, HttpCode: 401, Message: "无效的 API Key"}
		}
	}
}

func (c *Config) applyAdminDefaults() {
	if adm := c.Admin; adm != nil && adm.Enabled {
		if adm.DBPath == "" {
			adm.DBPath = "./data/keys.db"
		}
	}
}

func (c *Config) applyRateLimitDefaults() {
	if rl := c.RateLimit; rl != nil && rl.Enabled {
		if rl.Global != nil && rl.Global.Enabled {
			if rl.Global.RequestsPerSecond <= 0 {
				rl.Global.RequestsPerSecond = 100
			}
			if rl.Global.BurstSize <= 0 {
				rl.Global.BurstSize = rl.Global.RequestsPerSecond * 2
			}
		}
		if rl.PerKey != nil && rl.PerKey.Enabled {
			if rl.PerKey.RequestsPerSecond <= 0 {
				rl.PerKey.RequestsPerSecond = 10
			}
			if rl.PerKey.BurstSize <= 0 {
				rl.PerKey.BurstSize = rl.PerKey.RequestsPerSecond * 2
			}
		}
	}
}
