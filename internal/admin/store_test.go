package admin

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"llmproxy/internal/mask"
)

func tempDB(t *testing.T) (*KeyStore, func()) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	ks, err := NewKeyStore(dbPath)
	if err != nil {
		t.Fatalf("NewKeyStore: %v", err)
	}
	return ks, func() { ks.Close() }
}

func TestNewKeyStore(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "sub", "test.db")
	ks, err := NewKeyStore(dbPath)
	if err != nil {
		t.Fatalf("NewKeyStore: %v", err)
	}
	defer ks.Close()
	if _, err := os.Stat(dbPath); os.IsNotExist(err) {
		t.Error("database file not created")
	}
}

func TestKeyStore_CRUD(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	key := &APIKey{
		Key:    "sk-test123",
		Name:   "test key",
		UserID: "user1",
		Status: KeyStatusActive,
	}
	if err := ks.Create(key); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if key.CreatedAt.IsZero() {
		t.Error("CreatedAt should be set")
	}

	got, err := ks.Get("sk-test123")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got == nil {
		t.Fatal("Get returned nil")
	}
	if got.Key != "sk-test123" {
		t.Errorf("Key = %q, want %q", got.Key, "sk-test123")
	}
	if got.Name != "test key" {
		t.Errorf("Name = %q, want %q", got.Name, "test key")
	}

	got.Name = "updated"
	if err := ks.Update(got); err != nil {
		t.Fatalf("Update: %v", err)
	}
	got2, _ := ks.Get("sk-test123")
	if got2.Name != "updated" {
		t.Errorf("Name after update = %q, want %q", got2.Name, "updated")
	}

	if err := ks.Delete("sk-test123"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	got3, _ := ks.Get("sk-test123")
	if got3 != nil {
		t.Error("Get after delete should return nil")
	}
}

func TestKeyStore_CreateDuplicate(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	key := &APIKey{Key: "sk-dup", Status: KeyStatusActive}
	if err := ks.Create(key); err != nil {
		t.Fatalf("Create: %v", err)
	}
	err := ks.Create(key)
	if err == nil {
		t.Error("expected error for duplicate key")
	}
	if !isConstraintError(err) {
		t.Errorf("expected constraint error, got: %v", err)
	}
}

func TestKeyStore_DeleteNonexistent(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	err := ks.Delete("nonexistent")
	if err == nil {
		t.Error("expected error for nonexistent key")
	}
}

func TestKeyStore_UpdateNonexistent(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	key := &APIKey{Key: "nonexistent", Status: KeyStatusActive}
	err := ks.Update(key)
	if err == nil {
		t.Error("expected error for nonexistent key")
	}
}

func TestKeyStore_List(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	for i := 0; i < 5; i++ {
		key := &APIKey{Key: "sk-list" + string(rune('0'+i)), Status: KeyStatusActive}
		if err := ks.Create(key); err != nil {
			t.Fatalf("Create: %v", err)
		}
	}

	keys, total, err := ks.List(0, 3)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if total != 5 {
		t.Errorf("total = %d, want 5", total)
	}
	if len(keys) != 3 {
		t.Errorf("len(keys) = %d, want 3", len(keys))
	}

	keys2, total2, _ := ks.List(3, 3)
	if total2 != 5 {
		t.Errorf("total2 = %d, want 5", total2)
	}
	if len(keys2) != 2 {
		t.Errorf("len(keys2) = %d, want 2", len(keys2))
	}
}

func TestKeyStore_ListNegativeOffset(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	key := &APIKey{Key: "sk-neg", Status: KeyStatusActive}
	ks.Create(key)

	keys, total, err := ks.List(-5, 10)
	if err != nil {
		t.Fatalf("List with negative offset: %v", err)
	}
	if total != 1 {
		t.Errorf("total = %d, want 1", total)
	}
	if len(keys) != 1 {
		t.Errorf("len(keys) = %d, want 1", len(keys))
	}
}

func TestKeyStore_UpdateFields(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	key := &APIKey{Key: "sk-uf", Name: "original", UserID: "u1", Status: KeyStatusActive}
	ks.Create(key)

	newName := "updated"
	newStatus := int(KeyStatusDisabled)
	updated, err := ks.UpdateFields("sk-uf", &newName, nil, &newStatus, nil, nil)
	if err != nil {
		t.Fatalf("UpdateFields: %v", err)
	}
	if updated.Name != "updated" {
		t.Errorf("Name = %q, want %q", updated.Name, "updated")
	}
	if updated.Status != KeyStatusDisabled {
		t.Errorf("Status = %d, want %d", updated.Status, KeyStatusDisabled)
	}
	if updated.UserID != "u1" {
		t.Errorf("UserID = %q, want %q", updated.UserID, "u1")
	}
}

func TestKeyStore_UpdateFields_NotFound(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	_, err := ks.UpdateFields("nonexistent", nil, nil, nil, nil, nil)
	if err == nil {
		t.Error("expected error for nonexistent key")
	}
}

func TestKeyStore_UpdateFields_TimeFields(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	key := &APIKey{Key: "sk-time", Status: KeyStatusActive}
	ks.Create(key)

	startsAt := "2025-01-01T00:00:00Z"
	expiresAt := "2025-12-31T23:59:59Z"
	updated, err := ks.UpdateFields("sk-time", nil, nil, nil, &startsAt, &expiresAt)
	if err != nil {
		t.Fatalf("UpdateFields: %v", err)
	}
	if updated.StartsAt == nil {
		t.Error("StartsAt should not be nil")
	}
	if updated.ExpiresAt == nil {
		t.Error("ExpiresAt should not be nil")
	}

	emptyStr := ""
	updated2, err := ks.UpdateFields("sk-time", nil, nil, nil, &emptyStr, &emptyStr)
	if err != nil {
		t.Fatalf("UpdateFields clear: %v", err)
	}
	if updated2.StartsAt != nil {
		t.Error("StartsAt should be nil after clearing")
	}
	if updated2.ExpiresAt != nil {
		t.Error("ExpiresAt should be nil after clearing")
	}
}

func TestKeyStore_UpdateFields_InvalidTime(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	key := &APIKey{Key: "sk-badtime", Status: KeyStatusActive}
	ks.Create(key)

	badTime := "not-a-time"
	_, err := ks.UpdateFields("sk-badtime", nil, nil, nil, &badTime, nil)
	if err == nil {
		t.Error("expected error for invalid time format")
	}
}

func TestKeyStore_SyncWithMode(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	keys := []*APIKey{
		{Key: "sk-sync1", Name: "sync1", Status: KeyStatusActive},
		{Key: "sk-sync2", Name: "sync2", Status: KeyStatusActive},
	}
	if err := ks.SyncWithMode(keys, SyncModeFull); err != nil {
		t.Fatalf("SyncWithMode full: %v", err)
	}
	got, _ := ks.Get("sk-sync1")
	if got == nil {
		t.Error("sk-sync1 should exist after full sync")
	}

	keys2 := []*APIKey{
		{Key: "sk-sync3", Name: "sync3", Status: KeyStatusActive},
	}
	if err := ks.SyncWithMode(keys2, SyncModeIncremental); err != nil {
		t.Fatalf("SyncWithMode incremental: %v", err)
	}
	got2, _ := ks.Get("sk-sync1")
	if got2 == nil {
		t.Error("sk-sync1 should still exist after incremental sync")
	}
	got3, _ := ks.Get("sk-sync3")
	if got3 == nil {
		t.Error("sk-sync3 should exist after incremental sync")
	}
}

func TestKeyStore_SyncWithMode_FullReplaces(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	ks.Create(&APIKey{Key: "sk-old", Status: KeyStatusActive})

	keys := []*APIKey{
		{Key: "sk-new", Status: KeyStatusActive},
	}
	ks.SyncWithMode(keys, SyncModeFull)

	got, _ := ks.Get("sk-old")
	if got != nil {
		t.Error("sk-old should be deleted after full sync")
	}
	got2, _ := ks.Get("sk-new")
	if got2 == nil {
		t.Error("sk-new should exist after full sync")
	}
}

func TestIsConstraintError(t *testing.T) {
	tests := []struct {
		err  string
		want bool
	}{
		{"UNIQUE constraint failed: api_keys.key", true},
		{"PRIMARY KEY constraint failed", true},
		{"constraint failed: something", true},
		{"duplicate key value", true},
		{"some other error", false},
		{"", false},
	}
	for _, tt := range tests {
		got := isConstraintError(&testError{msg: tt.err})
		if got != tt.want {
			t.Errorf("isConstraintError(%q) = %v, want %v", tt.err, got, tt.want)
		}
	}
}

type testError struct {
	msg string
}

func (e *testError) Error() string { return e.msg }

func TestKeyPrefix(t *testing.T) {
	tests := []struct {
		key  string
		want string
	}{
		{"sk-1234567890", "sk-1"},
		{"abc", "****"},
		{"", "****"},
	}
	for _, tt := range tests {
		got := mask.KeyPrefix(tt.key)
		if got != tt.want {
			t.Errorf("mask.KeyPrefix(%q) = %q, want %q", tt.key, got, tt.want)
		}
	}
}

func TestParseRFC3339(t *testing.T) {
	_, err := parseRFC3339("2025-01-01T00:00:00Z")
	if err != nil {
		t.Errorf("parseRFC3339 valid: %v", err)
	}
	_, err = parseRFC3339("invalid")
	if err == nil {
		t.Error("expected error for invalid time")
	}
}

func TestServer_handleCreate(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	srv := NewServer(ks, "test-token", "")

	tests := []struct {
		name       string
		token      string
		body       any
		wantStatus int
	}{
		{"no token", "", map[string]any{"key": "sk-test"}, http.StatusUnauthorized},
		{"bad token", "bad-token", map[string]any{"key": "sk-test"}, http.StatusForbidden},
		{"valid", "test-token", map[string]any{"key": "sk-test", "status": 0}, http.StatusOK},
		{"duplicate", "test-token", map[string]any{"key": "sk-test", "status": 0}, http.StatusConflict},
		{"empty key", "test-token", map[string]any{"key": "", "status": 0}, http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, _ := json.Marshal(tt.body)
			req := httptest.NewRequest(http.MethodPost, "/admin/keys/create", io.NopCloser(bytes.NewReader(body)))
			if tt.token != "" {
				req.Header.Set("X-Admin-Token", tt.token)
			}
			w := httptest.NewRecorder()
			srv.registerRoutes(http.NewServeMux())
			http.HandlerFunc(func(mux *http.ServeMux) http.HandlerFunc {
				return func(w http.ResponseWriter, r *http.Request) {
					srv.authMiddleware(srv.handleCreate)(w, r)
				}
			}(http.NewServeMux())).ServeHTTP(w, req)

			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
		})
	}
}

func TestServer_handleGet(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	ks.Create(&APIKey{Key: "sk-gettest", Status: KeyStatusActive})
	srv := NewServer(ks, "test-token", "")

	tests := []struct {
		name       string
		body       any
		wantStatus int
	}{
		{"found", map[string]any{"key": "sk-gettest"}, http.StatusOK},
		{"not found", map[string]any{"key": "sk-nope"}, http.StatusNotFound},
		{"empty key", map[string]any{"key": ""}, http.StatusBadRequest},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, _ := json.Marshal(tt.body)
			req := httptest.NewRequest(http.MethodPost, "/admin/keys/get", io.NopCloser(bytes.NewReader(body)))
			req.Header.Set("X-Admin-Token", "test-token")
			w := httptest.NewRecorder()
			srv.authMiddleware(srv.handleGet)(w, req)
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
		})
	}
}

func TestServer_handleDelete(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	ks.Create(&APIKey{Key: "sk-del", Status: KeyStatusActive})
	srv := NewServer(ks, "test-token", "")

	body, _ := json.Marshal(map[string]any{"key": "sk-del"})
	req := httptest.NewRequest(http.MethodPost, "/admin/keys/delete", io.NopCloser(bytes.NewReader(body)))
	req.Header.Set("X-Admin-Token", "test-token")
	w := httptest.NewRecorder()
	srv.authMiddleware(srv.handleDelete)(w, req)
	if w.Code != http.StatusOK {
		t.Errorf("status = %d, want %d", w.Code, http.StatusOK)
	}

	got, _ := ks.Get("sk-del")
	if got != nil {
		t.Error("key should be deleted")
	}
}

func TestServer_handleList(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	for i := 0; i < 3; i++ {
		ks.Create(&APIKey{Key: "sk-list" + string(rune('0'+i)), Status: KeyStatusActive})
	}
	srv := NewServer(ks, "test-token", "")

	body, _ := json.Marshal(map[string]any{"offset": 0, "limit": 10})
	req := httptest.NewRequest(http.MethodPost, "/admin/keys/list", io.NopCloser(bytes.NewReader(body)))
	req.Header.Set("X-Admin-Token", "test-token")
	w := httptest.NewRecorder()
	srv.authMiddleware(srv.handleList)(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", w.Code, http.StatusOK)
	}

	var resp Response
	json.Unmarshal(w.Body.Bytes(), &resp)
	lr := resp.Data.(map[string]any)
	keys := lr["keys"].([]any)
	if len(keys) != 3 {
		t.Errorf("len(keys) = %d, want 3", len(keys))
	}
}

func TestServer_handleUpdate(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	ks.Create(&APIKey{Key: "sk-upd", Name: "original", Status: KeyStatusActive})
	srv := NewServer(ks, "test-token", "")

	newName := "updated"
	body, _ := json.Marshal(map[string]any{
		"key":  "sk-upd",
		"name": newName,
	})
	req := httptest.NewRequest(http.MethodPost, "/admin/keys/update", io.NopCloser(bytes.NewReader(body)))
	req.Header.Set("X-Admin-Token", "test-token")
	w := httptest.NewRecorder()
	srv.authMiddleware(srv.handleUpdate)(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body: %s", w.Code, http.StatusOK, w.Body.String())
	}

	var resp Response
	json.Unmarshal(w.Body.Bytes(), &resp)
	data := resp.Data.(map[string]any)
	if data["name"] != "updated" {
		t.Errorf("name = %v, want updated", data["name"])
	}
}

func TestServer_authMiddleware_Method(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	srv := NewServer(ks, "test-token", "")

	req := httptest.NewRequest(http.MethodGet, "/admin/keys/get", nil)
	req.Header.Set("X-Admin-Token", "test-token")
	w := httptest.NewRecorder()
	srv.authMiddleware(srv.handleGet)(w, req)
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want %d", w.Code, http.StatusMethodNotAllowed)
	}
}

func TestServer_handleSync(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	srv := NewServer(ks, "test-token", "")

	body, _ := json.Marshal(map[string]any{
		"mode": "full",
		"keys": []map[string]any{
			{"key": "sk-sync1", "status": 0},
			{"key": "sk-sync2", "status": 0},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/admin/keys/sync", io.NopCloser(bytes.NewReader(body)))
	req.Header.Set("X-Admin-Token", "test-token")
	w := httptest.NewRecorder()
	srv.authMiddleware(srv.handleSync)(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d, body: %s", w.Code, http.StatusOK, w.Body.String())
	}

	got, _ := ks.Get("sk-sync1")
	if got == nil {
		t.Error("sk-sync1 should exist")
	}
}

func TestMigrateSchema(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	if err := ks.migrateSchema(); err != nil {
		t.Fatalf("migrateSchema: %v", err)
	}
}

func TestAPIKey_TimeFields(t *testing.T) {
	ks, cleanup := tempDB(t)
	defer cleanup()

	now := time.Now()
	expiresAt := now.Add(24 * time.Hour)
	key := &APIKey{
		Key:       "sk-time",
		Status:    KeyStatusActive,
		StartsAt:  &now,
		ExpiresAt: &expiresAt,
	}
	ks.Create(key)

	got, _ := ks.Get("sk-time")
	if got.StartsAt == nil {
		t.Error("StartsAt should not be nil")
	}
	if got.ExpiresAt == nil {
		t.Error("ExpiresAt should not be nil")
	}
}
