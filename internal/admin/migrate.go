package admin

import (
	"fmt"
	"log/slog"
	"strings"
)

func (s *KeyStore) initSchema() error {
	schema := `
	CREATE TABLE IF NOT EXISTS api_keys (
		key TEXT PRIMARY KEY,
		name TEXT,
		user_id TEXT,
		status INTEGER NOT NULL DEFAULT 0,
		starts_at DATETIME,
		expires_at DATETIME,
		created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE INDEX IF NOT EXISTS idx_api_keys_status ON api_keys(status);
	CREATE INDEX IF NOT EXISTS idx_api_keys_user_id ON api_keys(user_id);
	`
	if _, err := s.db.Exec(schema); err != nil {
		return err
	}
	return s.migrateSchema()
}

func (s *KeyStore) migrateSchema() error {
	type migration struct {
		sql    string
		column string
		table  string
	}
	migrations := []migration{}

	existingCols := make(map[string]bool)
	rows, err := s.db.Query("PRAGMA table_info(api_keys)")
	if err != nil {
		return fmt.Errorf("查询表结构失败: %w", err)
	}
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dfltValue any
		if err := rows.Scan(&cid, &name, &typ, &notnull, &dfltValue, &pk); err == nil {
			existingCols[strings.ToLower(name)] = true
		}
	}
	rows.Close()

	for _, m := range migrations {
		if m.column != "" && m.table != "" {
			if existingCols[strings.ToLower(m.column)] {
				slog.Debug("迁移跳过，列已存在", "column", m.column)
				continue
			}
		}
		if _, err := s.db.Exec(m.sql); err != nil {
			if strings.Contains(err.Error(), "duplicate column") || strings.Contains(err.Error(), "already exists") {
				slog.Debug("迁移跳过，列已存在", "error", err)
				continue
			}
			return fmt.Errorf("执行迁移失败 (%s): %w", m.sql, err)
		}
		slog.Info("迁移已执行", "sql", m.sql)
	}
	return nil
}
