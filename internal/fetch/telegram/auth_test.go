package telegram_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"jobstack/internal/fetch/telegram"
)

func TestAuthManager_CheckSessionStatus(t *testing.T) {
	tempDir := t.TempDir()

	// Case 1: No session file
	status := telegram.CheckSessionStatus(tempDir)
	if status.IsAuthorized {
		t.Error("expected unauthorized when no session file exists")
	}

	// Case 2: Session file present
	sessionFile := filepath.Join(tempDir, "telegram.session")
	_ = os.WriteFile(sessionFile, []byte("dummy-session-content"), 0o600)

	status = telegram.CheckSessionStatus(tempDir)
	if !status.HasSessionFile {
		t.Error("expected session file to be detected")
	}
}

func TestAuthManager_PhoneAuthValidation(t *testing.T) {
	ctx := context.Background()
	mgr := telegram.NewAuthManager()

	// Invalid phone
	_, err := mgr.StartPhoneAuth(ctx, telegram.ClientConfig{}, "")
	if err == nil {
		t.Error("expected error on empty phone number")
	}
}
