package admin

import (
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"llmproxy/internal/mask"

	_ "modernc.org/sqlite"
)

var (
	ErrKeyNotFound   = errors.New("API Key 不存在")
	ErrInvalidFormat = errors.New("格式错误")
)

type KeyStatus int

const (
	KeyStatusActive        KeyStatus = 0
	KeyStatusDisabled      KeyStatus = 1
	KeyStatusQuotaExceeded KeyStatus = 2
	KeyStatusExpired       KeyStatus = 3
)

type APIKey struct {
	Key       string     `json:"key"`
	Name      string     `json:"name,omitempty"`
	UserID    string     `json:"user_id,omitempty"`
	Status    KeyStatus  `json:"status"`
	StartsAt  *time.Time `json:"starts_at,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

type KeyStore struct {
	db      *sql.DB
	dbPath  string
	mu      sync.RWMutex
	closeMu sync.Once
}

func NewKeyStore(dbPath string) (*KeyStore, error) {
	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("创建数据库目录失败: %w", err)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败: %w", err)
	}
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("数据库连接失败: %w", err)
	}

	store := &KeyStore{db: db, dbPath: dbPath}
	if err := store.initSchema(); err != nil {
		return nil, fmt.Errorf("初始化表结构失败: %w", err)
	}

	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		slog.Warn("设置 WAL 模式失败", "error", err)
	}

	slog.Info("KeyStore 已初始化", "db_path", dbPath)
	return store, nil
}

func (s *KeyStore) Create(key *APIKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	key.CreatedAt = now
	key.UpdatedAt = now

	_, err := s.db.Exec(`
		INSERT INTO api_keys (key, name, user_id, status, starts_at, expires_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		key.Key, key.Name, key.UserID, key.Status, key.StartsAt, key.ExpiresAt, key.CreatedAt, key.UpdatedAt)
	if err != nil {
		return fmt.Errorf("创建 API Key 失败: %w", err)
	}

	slog.Info("KeyStore: 已创建 Key", "prefix", mask.KeyPrefix(key.Key), "status", key.Status)
	return nil
}

func (s *KeyStore) Update(key *APIKey) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	key.UpdatedAt = time.Now()

	result, err := s.db.Exec(`
		UPDATE api_keys
		SET name = ?, user_id = ?, status = ?, starts_at = ?, expires_at = ?, updated_at = ?
		WHERE key = ?`,
		key.Name, key.UserID, key.Status, key.StartsAt, key.ExpiresAt, key.UpdatedAt, key.Key)
	if err != nil {
		return fmt.Errorf("更新 API Key 失败: %w", err)
	}

	rows, _ := result.RowsAffected()
	if rows == 0 {
		return ErrKeyNotFound
	}

	slog.Info("KeyStore: 已更新 Key", "prefix", mask.KeyPrefix(key.Key), "status", key.Status)
	return nil
}

func (s *KeyStore) Delete(keyStr string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	result, err := s.db.Exec(`DELETE FROM api_keys WHERE key = ?`, keyStr)
	if err != nil {
		return fmt.Errorf("删除 API Key 失败: %w", err)
	}

	rows, _ := result.RowsAffected()
	if rows == 0 {
		return ErrKeyNotFound
	}

	slog.Info("KeyStore: 已删除 Key", "prefix", mask.KeyPrefix(keyStr))
	return nil
}

func (s *KeyStore) Get(keyStr string) (*APIKey, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	row := s.db.QueryRow(`
		SELECT key, name, user_id, status, starts_at, expires_at, created_at, updated_at
		FROM api_keys WHERE key = ?`, keyStr)

	key, err := scanKey(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("查询 API Key 失败: %w", err)
	}
	return key, nil
}

func (s *KeyStore) List(offset, limit int) ([]*APIKey, int, error) {
	if offset < 0 {
		offset = 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM api_keys`).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("查询总数失败: %w", err)
	}

	rows, err := s.db.Query(`
		SELECT key, name, user_id, status, starts_at, expires_at, created_at, updated_at
		FROM api_keys ORDER BY created_at DESC LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, 0, fmt.Errorf("查询 API Key 列表失败: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var keys []*APIKey
	for rows.Next() {
		key, err := scanKey(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("扫描行失败: %w", err)
		}
		keys = append(keys, key)
	}
	return keys, total, nil
}

type SyncMode string

const (
	SyncModeFull        SyncMode = "full"
	SyncModeIncremental SyncMode = "incremental"
)

func (s *KeyStore) SyncWithMode(keys []*APIKey, mode SyncMode) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("开始事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if mode == SyncModeFull {
		if _, err := tx.Exec(`DELETE FROM api_keys`); err != nil {
			return fmt.Errorf("清空表失败: %w", err)
		}
	}

	upsertSQL := `
		INSERT INTO api_keys (key, name, user_id, status, starts_at, expires_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`
	if mode == SyncModeIncremental {
		upsertSQL += `
		ON CONFLICT(key) DO UPDATE SET
			name = excluded.name, user_id = excluded.user_id, status = excluded.status,
			starts_at = excluded.starts_at, expires_at = excluded.expires_at, updated_at = excluded.updated_at`
	}

	stmt, err := tx.Prepare(upsertSQL)
	if err != nil {
		return fmt.Errorf("准备语句失败: %w", err)
	}
	defer func() { _ = stmt.Close() }()

	now := time.Now()
	for _, key := range keys {
		if key.CreatedAt.IsZero() {
			key.CreatedAt = now
		}
		key.UpdatedAt = now
		if _, err := stmt.Exec(key.Key, key.Name, key.UserID, key.Status, key.StartsAt, key.ExpiresAt, key.CreatedAt, key.UpdatedAt); err != nil {
			return fmt.Errorf("同步 API Key 失败: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交事务失败: %w", err)
	}

	slog.Info("KeyStore: 已同步 Key", "count", len(keys), "mode", string(mode))
	return nil
}

func (s *KeyStore) UpdateFields(key string, name, userID *string, status *int, startsAt, expiresAt *string) (*APIKey, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var curName, curUserID sql.NullString
	var curStatus sql.NullInt64
	var curStartsAt, curExpiresAt sql.NullTime

	err := s.db.QueryRow(`
		SELECT name, user_id, status, starts_at, expires_at
		FROM api_keys WHERE key = ?`, key).Scan(&curName, &curUserID, &curStatus, &curStartsAt, &curExpiresAt)
	if err == sql.ErrNoRows {
		return nil, ErrKeyNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("查询 API Key 失败: %w", err)
	}

	newName := curName.String
	newUserID := curUserID.String
	newStatus := int(curStatus.Int64)
	var newStartsAt, newExpiresAt *time.Time
	if curStartsAt.Valid {
		newStartsAt = &curStartsAt.Time
	}
	if curExpiresAt.Valid {
		newExpiresAt = &curExpiresAt.Time
	}

	if name != nil {
		newName = *name
	}
	if userID != nil {
		newUserID = *userID
	}
	if status != nil {
		newStatus = *status
	}
	if startsAt != nil {
		if *startsAt == "" {
			newStartsAt = nil
		} else {
			t, err := parseRFC3339(*startsAt)
			if err != nil {
				return nil, fmt.Errorf("starts_at %w: %v", ErrInvalidFormat, err)
			}
			newStartsAt = &t
		}
	}
	if expiresAt != nil {
		if *expiresAt == "" {
			newExpiresAt = nil
		} else {
			t, err := parseRFC3339(*expiresAt)
			if err != nil {
				return nil, fmt.Errorf("expires_at %w: %v", ErrInvalidFormat, err)
			}
			newExpiresAt = &t
		}
	}

	result, err := s.db.Exec(`
		UPDATE api_keys
		SET name = ?, user_id = ?, status = ?, starts_at = ?, expires_at = ?, updated_at = ?
		WHERE key = ?`,
		newName, newUserID, newStatus, newStartsAt, newExpiresAt, time.Now(), key)
	if err != nil {
		return nil, fmt.Errorf("更新 API Key 失败: %w", err)
	}
	rows, _ := result.RowsAffected()
	if rows == 0 {
		return nil, ErrKeyNotFound
	}

	updatedKey, err := s.getLocked(key)
	if err != nil {
		return nil, fmt.Errorf("查询更新后 Key 失败: %w", err)
	}
	return updatedKey, nil
}

func (s *KeyStore) getLocked(keyStr string) (*APIKey, error) {
	row := s.db.QueryRow(`
		SELECT key, name, user_id, status, starts_at, expires_at, created_at, updated_at
		FROM api_keys WHERE key = ?`, keyStr)
	return scanKey(row)
}

func (s *KeyStore) Close() error {
	var err error
	s.closeMu.Do(func() {
		if s.db != nil {
			err = s.db.Close()
		}
	})
	return err
}

type scanner interface {
	Scan(dest ...any) error
}

func scanKey(s scanner) (*APIKey, error) {
	var key APIKey
	var name, userID sql.NullString
	var startsAt, expiresAt sql.NullTime

	if err := s.Scan(&key.Key, &name, &userID, &key.Status, &startsAt, &expiresAt, &key.CreatedAt, &key.UpdatedAt); err != nil {
		return nil, err
	}

	if name.Valid {
		key.Name = name.String
	}
	if userID.Valid {
		key.UserID = userID.String
	}
	if startsAt.Valid {
		key.StartsAt = &startsAt.Time
	}
	if expiresAt.Valid {
		key.ExpiresAt = &expiresAt.Time
	}
	return &key, nil
}

func parseRFC3339(s string) (time.Time, error) {
	return time.Parse(time.RFC3339, s)
}

func isConstraintError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "UNIQUE constraint") ||
		strings.Contains(msg, "PRIMARY KEY") ||
		strings.Contains(msg, "constraint failed") ||
		strings.Contains(msg, "duplicate key")
}
