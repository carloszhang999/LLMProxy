# LLMProxy

LLMProxy 是一个轻量级的大模型 API 网关，提供反向代理、负载均衡、鉴权、限流和智能路由等功能，帮助统一管理多个 LLM 后端服务。

## 功能特性

- **反向代理** — 透明代理 `/v1/chat/completions`、`/v1/completions`、`/v1/rerank`、`/v1/embeddings` 等 OpenAI 兼容接口
- **模型聚合** — `/v1/models` 自动聚合所有健康后端的模型列表并去重
- **负载均衡** — 支持轮询、加权轮询、最少连接数、延迟优先四种策略
- **智能路由** — 按 model 字段路由到指定后端，支持故障转移和自定义路由
- **自动重试** — 指数退避重试机制，可配置最大重试次数和等待时间
- **鉴权管道** — 支持内置 KeyStore 和外部 HTTP 鉴权服务，可组合多 Provider
- **限流** — 全局限流和 Key 级限流，支持并发数控制
- **健康检查** — 定期检测后端健康状态，自动摘除/恢复不健康节点
- **Admin API** — API Key 的增删改查和批量同步，支持独立监听或挂载主服务
- **CORS / TLS** — 可选的跨域配置和 HTTPS 支持

## 快速开始

### 编译

```bash
make build        # 编译服务端
make build-cli    # 编译 Admin CLI 工具
make all          # 编译全部
```

### 运行

```bash
make run
# 或
./llmproxy --config config.yaml
```

### Admin CLI

```bash
# 列出 Key（脱敏）
./llmctl -server http://localhost:8000 -token your-secure-admin-token list

# 列出 Key（显示完整 Key）
./llmctl -server http://localhost:8000 -token your-secure-admin-token list -full

# 创建 Key
./llmctl -token your-secure-admin-token create -key sk-test-123 -name test

# 查询 Key
./llmctl -token your-secure-admin-token get -key sk-test-123

# 更新 Key
./llmctl -token your-secure-admin-token update -key sk-test-123 -status 1

# 删除 Key
./llmctl -token your-secure-admin-token delete -key sk-test-123

# 批量同步
./llmctl -token your-secure-admin-token sync -file keys.json -mode incremental
```

也可通过环境变量配置：`LLMCTL_SERVER`、`LLMCTL_TOKEN`。

### Docker

```bash
make docker-build
make docker-run
```

## 配置说明

配置文件为 YAML 格式，通过 `--config` 参数指定路径，默认为 `config.yaml`。

### 完整配置示例

```yaml
server:
  listen: ":8000"
  read_timeout: 30s
  idle_timeout: 120s
  max_header_bytes: 1048576
  cors:
    enabled: true
    allowed_origins: ["*"]
    allowed_methods: [GET, POST, OPTIONS]
    allowed_headers: [Authorization, X-API-Key, Content-Type]
    allow_credentials: false
    max_age: 3600
  tls:
    enabled: true
    cert_file: /path/to/cert.pem
    key_file: /path/to/key.pem

backends:
  - url: "http://localhost:8001"
    weight: 5
    headers:                    # 转发时注入的自定义请求头（覆盖客户端同名头）
      Authorization: "Bearer backend-token-1"
  - url: "http://localhost:8002"
    weight: 5

admin:
  enabled: true
  token: "your-secure-admin-token"
  listen: ""                    # 留空挂载主服务，指定端口则独立监听
  db_path: "./data/keys.db"

auth:
  enabled: true
  mode: first_match             # first_match | all
  header_names: [Authorization, X-API-Key]
  skip_paths: [/health, /v1/models]
  pipeline:
    - name: builtin_auth
      type: builtin
      enabled: true
    - name: http_auth
      type: http
      enabled: true
      config:
        endpoint: "http://auth-service:9090/v1/auth/verify"
        method: "POST"
        timeout: "5s"
        headers:
          X-Service-Name: "llmproxy"
  status_codes:
    active:    { allow: true }
    disabled:  { allow: false, http_code: 403, message: "API Key 已被禁用" }
    expired:   { allow: false, http_code: 403, message: "API Key 已过期" }
    quota_exceeded: { allow: false, http_code: 429, message: "额度已用尽" }
    not_found: { allow: false, http_code: 401, message: "无效的 API Key" }

routing:
  enabled: true
  load_balance: round_robin     # round_robin | weighted | least_connections | latency_based
  timeout: 60s
  retry:
    enabled: true
    max_retries: 3
    initial_wait: 1s
    max_wait: 10s
    multiplier: 2.0
  fallback:
    - models: ["Qwen2.5-72B"]
      primary:                        # 支持多个 URL，匹配后按负载均衡策略选择
        - "http://localhost:8001"
        - "http://localhost:8002"
      fallback: []
    - models: ["LLaMA-3-70B"]
      primary:
        - "http://localhost:8002"
      fallback: ["http://localhost:8001"]
  custom_routes:
    - path: /api/search
      methods: [POST, GET]
      backend: "http://search-service:8080"
      headers:
        Authorization: "Bearer search-token"
      strip: false

rate_limit:
  enabled: true
  global:
    enabled: true
    requests_per_second: 100
    burst_size: 200
  per_key:
    enabled: true
    requests_per_second: 10
    max_concurrent: 5
    burst_size: 20

health_check:
  enabled: true
  interval: 30s
  path: /health
  expected_status: 200
```

### 配置项说明

| 配置项 | 说明 | 默认值 |
|--------|------|--------|
| `server.listen` | 监听地址 | `:8000` |
| `server.read_timeout` | 读超时 | `30s` |
| `server.idle_timeout` | 空闲超时 | `120s` |
| `server.max_header_bytes` | 最大请求头字节数 | `1048576` (1MB) |
| `backends[].headers` | 转发时注入的自定义请求头（如后端鉴权 Token） | 无 |
| `backends[].weight` | 后端权重 | `1` |
| `admin.db_path` | SQLite 数据库路径 | `./data/keys.db` |
| `auth.mode` | 鉴权模式：`first_match` 首个匹配即返回，`all` 全部通过才放行 | `first_match` |
| `routing.load_balance` | 负载均衡策略 | `round_robin` |
| `routing.timeout` | 路由超时 | `60s` |
| `routing.retry.max_retries` | 最大重试次数 | `3` |
| `routing.retry.initial_wait` | 首次重试等待 | `1s` |
| `routing.retry.max_wait` | 最大等待时间 | `10s` |
| `routing.retry.multiplier` | 退避倍数 | `2.0` |
| `health_check.interval` | 健康检查间隔 | `30s` |
| `health_check.path` | 健康检查路径 | `/health` |
| `health_check.expected_status` | 期望状态码 | `200` |

## 负载均衡策略

| 策略 | 配置值 | 说明 |
|------|--------|------|
| 轮询 | `round_robin` | 依次轮询健康后端 |
| 加权轮询 | `weighted` | 按 weight 权重分配请求 |
| 最少连接数 | `least_connections` | 优先选择当前连接数最少的后端 |
| 延迟优先 | `latency_based` | 优先选择平均延迟最低的后端（EMA 平滑） |

## 模型路由

通过 `routing.fallback` 配置按模型名称路由请求：

- `models` — 匹配的模型名列表，支持 `*` 通配符后缀（如 `qwen*`）
- `primary` — 主后端 URL 列表，**支持多个 URL，匹配后按负载均衡策略选择健康后端**
- `fallback` — 主后端全部失败时的备用后端列表，按顺序尝试

未匹配任何规则时，走全局负载均衡。

## 鉴权管道

支持两种 Provider 类型：

- **builtin** — 使用内置 SQLite KeyStore 管理 API Key，支持 Key 状态（活跃/禁用/过期/额度用尽）和有效期控制（`starts_at` 可选，`expires_at` 可选）
- **http** — 调用外部 HTTP 鉴权服务验证，可配置 endpoint、method、timeout 和自定义 headers

管道模式：

- `first_match` — 首个 Provider 返回结果即决定放行或拒绝
- `all` — 所有 Provider 均需通过才放行

## Admin API

所有接口均为 POST 方法，需在请求头中携带 `X-Admin-Token`。

| 接口 | 说明 |
|------|------|
| `/admin/keys/create` | 创建 API Key |
| `/admin/keys/update` | 更新 API Key |
| `/admin/keys/delete` | 删除 API Key |
| `/admin/keys/get` | 查询单个 API Key |
| `/admin/keys/list` | 分页查询 API Key 列表 |
| `/admin/keys/sync` | 批量同步 API Key（支持全量/增量） |

### 请求示例

**使用 llmctl CLI：**

```bash
# 创建 Key
./llmctl -token your-secure-admin-token create -key sk-test-123 -name test

# 创建 Key（带生效时间和过期时间）
./llmctl -token your-secure-admin-token create -key sk-test-456 -name scheduled \
  -starts-at 2025-06-01T00:00:00Z -expires-at 2025-12-31T23:59:59Z

# 查询 Key
./llmctl -token your-secure-admin-token get -key sk-test-123

# 列表查询
./llmctl -token your-secure-admin-token list

# 列表查询（显示完整 Key）
./llmctl -token your-secure-admin-token list -full
```

**使用 curl：**

```bash
# 创建 Key（starts_at 和 expires_at 为可选字段，RFC3339 格式）
curl -X POST http://localhost:8000/admin/keys/create \
  -H "X-Admin-Token: your-secure-admin-token" \
  -H "Content-Type: application/json" \
  -d '{"key":"sk-test-123","name":"test","status":0}'

# 创建 Key（带生效时间和过期时间）
curl -X POST http://localhost:8000/admin/keys/create \
  -H "X-Admin-Token: your-secure-admin-token" \
  -H "Content-Type: application/json" \
  -d '{"key":"sk-test-456","name":"scheduled","status":0,"starts_at":"2025-06-01T00:00:00Z","expires_at":"2025-12-31T23:59:59Z"}'

# 查询 Key
curl -X POST http://localhost:8000/admin/keys/get \
  -H "X-Admin-Token: your-secure-admin-token" \
  -H "Content-Type: application/json" \
  -d '{"key":"sk-test-123"}'

# 列表查询
curl -X POST http://localhost:8000/admin/keys/list \
  -H "X-Admin-Token: your-secure-admin-token" \
  -H "Content-Type: application/json" \
  -d '{"offset":0,"limit":20}'
```

## 项目结构

```
LLMProxy/
├── cmd/
│   ├── main.go              # 服务入口
│   └── llmctl/
│       └── main.go          # Admin CLI 工具
├── internal/
│   ├── admin/
│   │   ├── handler.go       # Admin API 路由与处理
│   │   ├── store.go         # KeyStore (SQLite CRUD)
│   │   ├── migrate.go       # 数据库迁移
│   │   └── types.go         # 请求/响应类型
│   ├── auth/
│   │   ├── provider.go      # Provider 接口与实现
│   │   ├── executor.go      # 鉴权管道执行器
│   │   └── middleware.go    # 鉴权中间件
│   ├── balancer/
│   │   ├── base.go          # 负载均衡基础结构
│   │   └── strategies.go    # 轮询/加权/最少连接/延迟策略
│   ├── config/
│   │   └── config.go        # 配置加载与默认值
│   ├── middleware/
│   │   └── middleware.go    # 通用中间件 (CORS, Recovery, Logging)
│   ├── proxy/
│   │   └── proxy.go         # 反向代理与流式转发
│   ├── ratelimit/
│   │   ├── limiter.go       # 分片限流器
│   │   └── middleware.go    # 限流中间件
│   └── router/
│       └── router.go        # 模型路由与故障转移
├── api/
│   └── openapi.yaml         # OpenAPI 规范
├── scripts/
│   └── test.sh              # 集成测试脚本
├── config.yaml              # 配置文件
├── Dockerfile               # Docker 构建
├── Makefile                 # 构建命令
├── go.mod
└── go.sum
```

## Make 命令

| 命令 | 说明 |
|------|------|
| `make build` | 编译服务端 |
| `make build-cli` | 编译 llmctl CLI 工具 |
| `make all` | 编译服务端和 CLI |
| `make run` | 本地运行 |
| `make test` | 运行测试 |
| `make clean` | 清理构建产物 |
| `make docker-build` | 构建 Docker 镜像 |
| `make docker-run` | 启动 Docker 容器 |
| `make deps` | 下载依赖 |
| `make fmt` | 格式化代码 |
| `make lint` | 静态检查 |

## 技术栈

- Go 1.24
- SQLite (modernc.org/sqlite) — 纯 Go 实现，无 CGO 依赖
- gopkg.in/yaml.v3 — YAML 配置解析
