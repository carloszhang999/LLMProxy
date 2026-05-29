package admin

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"llmproxy/internal/mask"
)

type Server struct {
	keyStore     *KeyStore
	token        string
	listen       string
	server       *http.Server
	adminLimiter *adminRateLimiter
}

const adminMaxRequests = 30

type adminRateLimiter struct {
	mu       sync.Mutex
	requests map[string]int
	limit    int
}

func newAdminRateLimiter(limit int) *adminRateLimiter {
	rl := &adminRateLimiter{
		requests: make(map[string]int),
		limit:    limit,
	}
	go rl.resetLoop()
	return rl
}

func (rl *adminRateLimiter) allow(ip string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rl.requests[ip] >= rl.limit {
		return false
	}
	rl.requests[ip]++
	return true
}

func (rl *adminRateLimiter) resetLoop() {
	ticker := time.NewTicker(time.Minute)
	for range ticker.C {
		rl.mu.Lock()
		rl.requests = make(map[string]int)
		rl.mu.Unlock()
	}
}

func NewServer(keyStore *KeyStore, token string, listen string) *Server {
	if listen == "" {
		listen = ":8080"
	}
	return &Server{
		keyStore:     keyStore,
		token:        token,
		listen:       listen,
		adminLimiter: newAdminRateLimiter(adminMaxRequests),
	}
}

func (s *Server) Start() error {
	mux := http.NewServeMux()
	s.registerRoutes(mux)

	s.server = &http.Server{
		Addr:         s.listen,
		Handler:      mux,
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 60 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	slog.Info("Admin API 服务器启动", "listen", s.listen)
	return s.server.ListenAndServe()
}

func (s *Server) Stop() error {
	if s.server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return s.server.Shutdown(ctx)
	}
	return nil
}

func (s *Server) RegisterRoutes(mux *http.ServeMux) {
	s.registerRoutes(mux)
	slog.Info("Admin API 路由已注册到主服务器")
}

func (s *Server) registerRoutes(mux *http.ServeMux) {
	routes := map[string]http.HandlerFunc{
		"/admin/keys/create": s.handleCreate,
		"/admin/keys/update": s.handleUpdate,
		"/admin/keys/delete": s.handleDelete,
		"/admin/keys/get":    s.handleGet,
		"/admin/keys/list":   s.handleList,
		"/admin/keys/sync":   s.handleSync,
	}
	for path, handler := range routes {
		mux.HandleFunc(path, s.authMiddleware(handler))
	}
}

func (s *Server) authMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			s.writeError(w, http.StatusMethodNotAllowed, "只允许 POST 请求")
			return
		}
		if !s.adminLimiter.allow(r.RemoteAddr) {
			s.writeError(w, http.StatusTooManyRequests, "请求过于频繁，请稍后再试")
			return
		}
		token := r.Header.Get("X-Admin-Token")
		if token == "" {
			s.writeError(w, http.StatusUnauthorized, "缺少 X-Admin-Token 头")
			return
		}
		if subtle.ConstantTimeCompare([]byte(token), []byte(s.token)) != 1 {
			s.writeError(w, http.StatusForbidden, "无效的 Token")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		next(w, r)
	}
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req CreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, http.StatusBadRequest, "请求解析失败: "+err.Error())
		return
	}
	if req.Key == "" {
		s.writeError(w, http.StatusBadRequest, "key 不能为空")
		return
	}

	key := &APIKey{
		Key:    req.Key,
		Name:   req.Name,
		UserID: req.UserID,
		Status: KeyStatus(req.Status),
	}

	if req.StartsAt != "" {
		startsAt, err := parseRFC3339(req.StartsAt)
		if err != nil {
			s.writeError(w, http.StatusBadRequest, "starts_at 格式错误，请使用 RFC3339 格式")
			return
		}
		key.StartsAt = &startsAt
	}

	if req.ExpiresAt != "" {
		expiresAt, err := parseRFC3339(req.ExpiresAt)
		if err != nil {
			s.writeError(w, http.StatusBadRequest, "expires_at 格式错误，请使用 RFC3339 格式")
			return
		}
		key.ExpiresAt = &expiresAt
	}

	if err := s.keyStore.Create(key); err != nil {
		if isConstraintError(err) {
			s.writeError(w, http.StatusConflict, "Key 已存在")
			return
		}
		s.writeError(w, http.StatusInternalServerError, "创建失败: "+err.Error())
		return
	}
	s.writeSuccess(w, "创建成功", key)
}

func (s *Server) handleUpdate(w http.ResponseWriter, r *http.Request) {
	var req UpdateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, http.StatusBadRequest, "请求解析失败: "+err.Error())
		return
	}
	if req.Key == "" {
		s.writeError(w, http.StatusBadRequest, "key 不能为空")
		return
	}

	updatedKey, err := s.keyStore.UpdateFields(req.Key, req.Name, req.UserID, req.Status, req.StartsAt, req.ExpiresAt)
	if err != nil {
		if errors.Is(err, ErrKeyNotFound) {
			s.writeError(w, http.StatusNotFound, err.Error())
			return
		}
		if errors.Is(err, ErrInvalidFormat) {
			s.writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.writeError(w, http.StatusInternalServerError, "更新失败: "+err.Error())
		return
	}
	s.writeSuccess(w, "更新成功", updatedKey)
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	var req DeleteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, http.StatusBadRequest, "请求解析失败: "+err.Error())
		return
	}
	if req.Key == "" {
		s.writeError(w, http.StatusBadRequest, "key 不能为空")
		return
	}
	if err := s.keyStore.Delete(req.Key); err != nil {
		if errors.Is(err, ErrKeyNotFound) {
			s.writeError(w, http.StatusNotFound, "Key 不存在")
			return
		}
		s.writeError(w, http.StatusInternalServerError, "删除失败: "+err.Error())
		return
	}
	s.writeSuccess(w, "删除成功", nil)
}

func (s *Server) handleGet(w http.ResponseWriter, r *http.Request) {
	var req GetRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, http.StatusBadRequest, "请求解析失败: "+err.Error())
		return
	}
	if req.Key == "" {
		s.writeError(w, http.StatusBadRequest, "key 不能为空")
		return
	}
	key, err := s.keyStore.Get(req.Key)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "查询失败: "+err.Error())
		return
	}
	if key == nil {
		s.writeError(w, http.StatusNotFound, "Key 不存在")
		return
	}
	s.writeSuccess(w, "查询成功", key)
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	var req ListRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, http.StatusBadRequest, "请求解析失败: "+err.Error())
		return
	}
	if req.Limit <= 0 {
		req.Limit = 20
	}
	if req.Limit > 100 {
		req.Limit = 100
	}
	keys, total, err := s.keyStore.List(req.Offset, req.Limit)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "查询失败: "+err.Error())
		return
	}
	if !req.ShowFullKey {
		for _, k := range keys {
			k.Key = mask.KeyPrefix(k.Key) + "****"
		}
	}
	s.writeSuccess(w, "查询成功", ListResponse{Keys: keys, Total: total})
}

func (s *Server) handleSync(w http.ResponseWriter, r *http.Request) {
	var req SyncRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, http.StatusBadRequest, "请求解析失败: "+err.Error())
		return
	}

	mode := SyncModeFull
	if req.Mode != "" {
		switch req.Mode {
		case "full":
			mode = SyncModeFull
		case "incremental":
			mode = SyncModeIncremental
		default:
			s.writeError(w, http.StatusBadRequest, "mode 无效，应为 full 或 incremental")
			return
		}
	}

	keys := make([]*APIKey, 0, len(req.Keys))
	for i, item := range req.Keys {
		if item.Key == "" {
			s.writeError(w, http.StatusBadRequest, fmt.Sprintf("keys[%d].key 不能为空", i))
			return
		}

		key := &APIKey{
			Key:    item.Key,
			Name:   item.Name,
			UserID: item.UserID,
			Status: KeyStatus(item.Status),
		}

		if item.StartsAt != "" {
			startsAt, err := parseRFC3339(item.StartsAt)
			if err != nil {
				s.writeError(w, http.StatusBadRequest, fmt.Sprintf("keys[%d].starts_at 格式错误", i))
				return
			}
			key.StartsAt = &startsAt
		}

		if item.ExpiresAt != "" {
			expiresAt, err := parseRFC3339(item.ExpiresAt)
			if err != nil {
				s.writeError(w, http.StatusBadRequest, fmt.Sprintf("keys[%d].expires_at 格式错误", i))
				return
			}
			key.ExpiresAt = &expiresAt
		}

		keys = append(keys, key)
	}

	if err := s.keyStore.SyncWithMode(keys, mode); err != nil {
		s.writeError(w, http.StatusInternalServerError, "同步失败: "+err.Error())
		return
	}

	modeStr := "全量覆盖"
	if mode == SyncModeIncremental {
		modeStr = "增量更新"
	}
	s.writeSuccess(w, fmt.Sprintf("同步成功，共 %d 个 Key（%s）", len(keys), modeStr), nil)
}

func (s *Server) writeSuccess(w http.ResponseWriter, message string, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	if err := json.NewEncoder(w).Encode(Response{Success: true, Message: message, Data: data}); err != nil {
		slog.Error("写入响应失败", "error", err)
	}
}

func (s *Server) writeError(w http.ResponseWriter, code int, message string) {
	s.writeErrorCode(w, code, "", message)
}

func (s *Server) writeErrorCode(w http.ResponseWriter, httpCode int, errCode, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(httpCode)
	if errCode == "" {
		errCode = http.StatusText(httpCode)
	}
	if err := json.NewEncoder(w).Encode(Response{Success: false, Error: &ErrorBody{Code: errCode, Message: message}}); err != nil {
		slog.Error("写入错误响应失败", "error", err)
	}
}
