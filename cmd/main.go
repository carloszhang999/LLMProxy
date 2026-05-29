package main

import (
	"context"
	"crypto/tls"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"llmproxy/internal/admin"
	"llmproxy/internal/auth"
	"llmproxy/internal/balancer"
	"llmproxy/internal/config"
	"llmproxy/internal/middleware"
	"llmproxy/internal/proxy"
	"llmproxy/internal/ratelimit"
	"llmproxy/internal/router"
)

type app struct {
	cfg          *config.Config
	loadBalancer balancer.LoadBalancer
	router       *router.Router
	keyStore     *admin.KeyStore
	adminServer  *admin.Server
	authExecutor *auth.Executor
	limiter      ratelimit.RateLimiter
	healthCancel context.CancelFunc
	adminErrCh   chan error
}

func main() {
	configPath := flag.String("config", "config.yaml", "配置文件路径")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		slog.Error("加载配置失败", "error", err)
		os.Exit(1)
	}

	app := &app{cfg: cfg}

	if err := app.initComponents(); err != nil {
		slog.Error("初始化组件失败", "error", err)
		os.Exit(1)
	}

	server := app.buildServer()
	errCh := app.startServer(server)
	app.gracefulShutdown(server, errCh)

	slog.Info("服务器已关闭")
}

func (a *app) initComponents() error {
	a.initLoadBalancer()
	a.initRouter()
	if err := a.initAdmin(); err != nil {
		return err
	}
	if err := a.initAuth(); err != nil {
		return err
	}
	a.initRateLimiter()
	return nil
}

func (a *app) initLoadBalancer() {
	strategy := "round_robin"
	if a.cfg.Routing != nil && a.cfg.Routing.LoadBalance != "" {
		strategy = a.cfg.Routing.LoadBalance
	}

	strategyNames := map[string]string{
		"least_connections": "最少连接数",
		"latency_based":     "延迟优先",
		"weighted":          "加权轮询",
		"round_robin":       "轮询",
	}

	switch strategy {
	case "least_connections":
		a.loadBalancer = balancer.NewLeastConnections(a.cfg.Backends, a.cfg.HealthCheck)
	case "latency_based":
		a.loadBalancer = balancer.NewLatencyBased(a.cfg.Backends, a.cfg.HealthCheck)
	case "weighted":
		a.loadBalancer = balancer.NewWeighted(a.cfg.Backends, a.cfg.HealthCheck)
	default:
		a.loadBalancer = balancer.NewRoundRobin(a.cfg.Backends, a.cfg.HealthCheck)
	}

	name := strategyNames[strategy]
	slog.Info("负载均衡策略: " + name)
	slog.Info("后端数量", "count", len(a.cfg.Backends))
}

func (a *app) initRouter() {
	if a.cfg.Routing == nil || !a.cfg.Routing.Enabled {
		return
	}
	a.router = router.NewRouter(a.cfg.Routing, a.loadBalancer, a.loadBalancer.AllBackends())
	slog.Info("智能路由已启用")
	if a.cfg.Routing.Retry != nil && a.cfg.Routing.Retry.Enabled {
		slog.Info("自动重试已启用", "max_retries", a.cfg.Routing.Retry.MaxRetries)
	}
	if len(a.cfg.Routing.Fallback) > 0 {
		slog.Info("故障转移规则", "count", len(a.cfg.Routing.Fallback))
	}
}

func (a *app) initAdmin() error {
	if a.cfg.Admin == nil || !a.cfg.Admin.Enabled {
		return nil
	}

	var err error
	a.keyStore, err = admin.NewKeyStore(a.cfg.Admin.DBPath)
	if err != nil {
		return err
	}
	slog.Info("KeyStore 已初始化", "path", a.cfg.Admin.DBPath)

	if a.cfg.Admin.Token == "" {
		slog.Warn("Admin API 已启用但未配置 token，Admin API 服务器未启动")
		return nil
	}

	if a.cfg.Admin.Listen == "" {
		a.adminServer = admin.NewServer(a.keyStore, a.cfg.Admin.Token, "")
		slog.Info("Admin API 将挂载到主服务器")
	} else {
		a.adminServer = admin.NewServer(a.keyStore, a.cfg.Admin.Token, a.cfg.Admin.Listen)
		a.adminErrCh = make(chan error, 1)
		go func() {
			if err := a.adminServer.Start(); err != nil && err != http.ErrServerClosed {
				slog.Error("Admin API 服务器启动失败", "error", err)
				a.adminErrCh <- err
			}
		}()
		slog.Info("Admin API 已启动", "listen", a.cfg.Admin.Listen)
	}
	return nil
}

func (a *app) initAuth() error {
	if a.cfg.Auth == nil || !a.cfg.Auth.Enabled {
		return nil
	}

	pipelineCfg := auth.FromConfig(a.cfg.Auth)
	var err error
	a.authExecutor, err = auth.NewExecutor(pipelineCfg, a.keyStore, a.cfg.Auth.StatusCodes)
	if err != nil {
		return err
	}
	slog.Info("鉴权管道已启用")
	return nil
}

func (a *app) initRateLimiter() {
	if a.cfg.RateLimit == nil || !a.cfg.RateLimit.Enabled {
		return
	}
	a.limiter = ratelimit.NewMemoryRateLimiter()
	slog.Info("限流已启用: 内存存储")
	if a.cfg.RateLimit.Global != nil && a.cfg.RateLimit.Global.Enabled {
		slog.Info("全局限流", "rps", a.cfg.RateLimit.Global.RequestsPerSecond)
	}
	if a.cfg.RateLimit.PerKey != nil && a.cfg.RateLimit.PerKey.Enabled {
		slog.Info("Key 级限流", "rps", a.cfg.RateLimit.PerKey.RequestsPerSecond)
	}
}

func (a *app) buildHandler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
	})

	if a.adminServer != nil && (a.cfg.Admin == nil || a.cfg.Admin.Listen == "") {
		a.adminServer.RegisterRoutes(mux)
	}

	proxyHandler := proxy.NewHandlerWithOptions(&proxy.HandlerOptions{
		Config:       a.cfg,
		LoadBalancer: a.loadBalancer,
		Router:       a.router,
	})

	var handler http.Handler = http.HandlerFunc(proxyHandler)

	if a.limiter != nil && a.cfg.RateLimit != nil && a.cfg.RateLimit.Enabled {
		handler = ratelimit.RateLimitMiddleware(a.limiter, a.cfg.RateLimit, handler)
	}
	if a.authExecutor != nil {
		handler = auth.Middleware(a.authExecutor, handler)
	}
	handler = middleware.LoggingMiddleware(handler)

	mux.Handle("/", handler)

	if a.cfg.Server != nil && a.cfg.Server.CORS != nil && a.cfg.Server.CORS.Enabled {
		return middleware.CORSMiddleware(a.cfg.Server.CORS, mux)
	}
	return mux
}

func (a *app) buildServer() *http.Server {
	handler := a.buildHandler()

	server := &http.Server{
		Addr:    a.cfg.GetListen(),
		Handler: handler,
	}
	if a.cfg.Server != nil {
		server.ReadTimeout = a.cfg.Server.ReadTimeout
		server.WriteTimeout = a.cfg.Server.WriteTimeout
		server.IdleTimeout = a.cfg.Server.IdleTimeout
		server.MaxHeaderBytes = a.cfg.Server.MaxHeaderBytes
	}

	if a.cfg.Server != nil && a.cfg.Server.TLS != nil && a.cfg.Server.TLS.Enabled {
		server.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}

	if a.cfg.HealthCheck != nil && a.cfg.HealthCheck.Enabled {
		ctx, cancel := context.WithCancel(context.Background())
		a.healthCancel = cancel
		go a.loadBalancer.Start(ctx)
	}

	return server
}

func (a *app) startServer(server *http.Server) chan error {
	errCh := make(chan error, 1)
	tlsEnabled := a.cfg.Server != nil && a.cfg.Server.TLS != nil && a.cfg.Server.TLS.Enabled

	go func() {
		if tlsEnabled {
			slog.Info("LLMProxy 已启动 (HTTPS)", "addr", a.cfg.GetListen())
			if err := server.ListenAndServeTLS(a.cfg.Server.TLS.CertFile, a.cfg.Server.TLS.KeyFile); err != nil && err != http.ErrServerClosed {
				slog.Error("服务器启动失败", "error", err)
				errCh <- err
				return
			}
		} else {
			slog.Info("LLMProxy 已启动", "addr", a.cfg.GetListen())
			if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				slog.Error("服务器启动失败", "error", err)
				errCh <- err
				return
			}
		}
		errCh <- nil
	}()
	return errCh
}

func (a *app) gracefulShutdown(server *http.Server, errCh chan error) {
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	select {
	case err := <-errCh:
		if err != nil {
			slog.Error("服务器异常退出", "error", err)
		}
	case err := <-a.adminErrCh:
		if err != nil {
			slog.Error("Admin API 服务器异常退出", "error", err)
		}
	case sig := <-quit:
		slog.Info("收到信号，正在关闭服务器...", "signal", sig)
	}

	if a.healthCancel != nil {
		a.healthCancel()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := server.Shutdown(ctx); err != nil {
		slog.Error("HTTP 服务器关闭失败", "error", err)
	}
	if a.authExecutor != nil {
		if err := a.authExecutor.Close(); err != nil {
			slog.Error("鉴权管道关闭失败", "error", err)
		}
	}
	if a.adminServer != nil {
		if err := a.adminServer.Stop(); err != nil {
			slog.Error("Admin API 服务器关闭失败", "error", err)
		}
	}
	if a.keyStore != nil {
		if err := a.keyStore.Close(); err != nil {
			slog.Error("KeyStore 关闭失败", "error", err)
		}
	}
	if a.limiter != nil {
		a.limiter.Close()
	}
}
