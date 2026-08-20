package telegram_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"path/filepath"
	"testing"

	"jobstack/internal/fetch/telegram"

	_ "modernc.org/sqlite"
)

func TestLoadTelethonSessionFile(t *testing.T) {
	tmpDir := t.TempDir()
	sessionPath := filepath.Join(tmpDir, "test.session")

	// 1. Create mock Telethon SQLite session file
	db, err := sql.Open("sqlite", sessionPath)
	if err != nil {
		t.Fatalf("create mock session db: %v", err)
	}

	const ddl = `
	CREATE TABLE sessions (
		server_address TEXT,
		port INTEGER,
		auth_key BLOB,
		takeout_id INTEGER
	);
	`
	if _, err := db.Exec(ddl); err != nil {
		t.Fatalf("create sessions table: %v", err)
	}

	// Generate fake 256-byte auth key
	mockAuthKey := make([]byte, 256)
	if _, err := rand.Read(mockAuthKey); err != nil {
		t.Fatalf("generate mock auth key: %v", err)
	}

	_, err = db.Exec("INSERT INTO sessions VALUES (?, ?, ?, 0);", "149.154.167.50", 443, mockAuthKey)
	if err != nil {
		t.Fatalf("insert mock session row: %v", err)
	}
	_ = db.Close()

	// 2. Load session using Go loader
	ctx := context.Background()
	sessData, err := telegram.LoadTelethonSession(ctx, sessionPath)
	if err != nil {
		t.Fatalf("LoadTelethonSession failed: %v", err)
	}

	if sessData == nil {
		t.Fatal("expected non-nil session.Data")
	}

	if sessData.Addr != "149.154.167.50:443" {
		t.Errorf("expected Addr '149.154.167.50:443', got %q", sessData.Addr)
	}

	if len(sessData.AuthKey) != 256 {
		t.Errorf("expected 256 bytes AuthKey, got %d", len(sessData.AuthKey))
	}

	if len(sessData.AuthKeyID) != 8 {
		t.Errorf("expected 8 bytes AuthKeyID, got %d", len(sessData.AuthKeyID))
	}
}
