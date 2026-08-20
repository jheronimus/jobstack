package telegram

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/auth/qrlogin"
	"github.com/gotd/td/tg"
)

// SessionStatus reports the state of the Telegram session.
type SessionStatus struct {
	HasSessionFile bool
	IsAuthorized   bool
	SessionPath    string
	Message        string
}

// CheckSessionStatus inspects the config dir for a session file and returns its status.
func CheckSessionStatus(configDir string) SessionStatus {
	candidates := []string{
		filepath.Join(configDir, "telegram.session"),
		filepath.Join(configDir, "session.session"),
		filepath.Join(configDir, "anon.session"),
	}

	foundPath := ""
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && fi.Size() > 0 {
			foundPath = c
			break
		}
	}

	if foundPath == "" {
		return SessionStatus{
			HasSessionFile: false,
			IsAuthorized:   false,
			Message:        "Сессия Telegram не найдена. Требуется авторизация.",
		}
	}

	return SessionStatus{
		HasSessionFile: true,
		IsAuthorized:   true,
		SessionPath:    foundPath,
		Message:        "Сессия Telegram активна и авторизована.",
	}
}

// QRAuthSession represents an active QR authentication attempt.
type QRAuthSession struct {
	URL        string
	Token      string
	ExpiresAt  time.Time
	IsComplete bool
	Error      error
}

// AuthManager coordinates Telegram MTProto authentication flows.
type AuthManager struct {
	mu            sync.Mutex
	activeQR      *QRAuthSession
	phoneCodeHash map[string]string
}

// NewAuthManager creates a new AuthManager instance.
func NewAuthManager() *AuthManager {
	return &AuthManager{
		phoneCodeHash: make(map[string]string),
	}
}

// StartPhoneAuth initiates sending an authorization code to the specified phone number.
func (m *AuthManager) StartPhoneAuth(ctx context.Context, cfg ClientConfig, phone string) (string, error) {
	phone = strings.TrimSpace(phone)
	if phone == "" {
		return "", errors.New("номер телефона не может быть пустым")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	client, _, err := createAuthClient(cfg)
	if err != nil {
		return "", err
	}

	var codeHash string
	err = client.Run(ctx, func(ctx context.Context) error {
		authClient := client.Auth()
		sentCode, err := authClient.SendCode(ctx, phone, auth.SendCodeOptions{})
		if err != nil {
			return fmt.Errorf("send code: %w", err)
		}
		if sc, ok := sentCode.(*tg.AuthSentCode); ok {
			codeHash = sc.PhoneCodeHash
			m.phoneCodeHash[phone] = codeHash
		}
		return nil
	})

	if err != nil {
		return "", fmt.Errorf("phone auth: %w", err)
	}

	return codeHash, nil
}

// SubmitPhoneCode completes authentication using the received SMS/Telegram verification code.
func (m *AuthManager) SubmitPhoneCode(ctx context.Context, cfg ClientConfig, phone, code, password string) error {
	phone = strings.TrimSpace(phone)
	code = strings.TrimSpace(code)
	if phone == "" || code == "" {
		return errors.New("телефон и проверочный код обязательны")
	}

	m.mu.Lock()
	phoneCodeHash := m.phoneCodeHash[phone]
	m.mu.Unlock()

	client, _, err := createAuthClient(cfg)
	if err != nil {
		return err
	}

	return client.Run(ctx, func(ctx context.Context) error {
		authClient := client.Auth()
		_, err := authClient.SignIn(ctx, phone, code, phoneCodeHash)
		if errors.Is(err, auth.ErrPasswordAuthNeeded) {
			if password == "" {
				return errors.New("требуется 2FA пароль (двухфакторная аутентификация)")
			}
			_, err = authClient.Password(ctx, password)
		}
		if err != nil {
			return fmt.Errorf("sign in: %w", err)
		}

		slog.Info("Telegram user signed in successfully via phone code")
		return nil
	})
}

// GetQRAuth initiates or returns the current active QR login state.
func (m *AuthManager) GetQRAuth(ctx context.Context, cfg ClientConfig) (*QRAuthSession, error) {
	m.mu.Lock()
	if m.activeQR != nil && time.Now().Before(m.activeQR.ExpiresAt) && !m.activeQR.IsComplete {
		defer m.mu.Unlock()
		return m.activeQR, nil
	}

	qrSession := &QRAuthSession{
		ExpiresAt: time.Now().Add(60 * time.Second),
	}
	m.activeQR = qrSession
	m.mu.Unlock()

	client, dispatcher, err := createAuthClient(cfg)
	if err != nil {
		return nil, err
	}

	loggedIn := qrlogin.OnLoginToken(dispatcher)

	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()

		_ = client.Run(bgCtx, func(ctx context.Context) error {
			qrObj := client.QR()
			show := func(ctx context.Context, token qrlogin.Token) error {
				m.mu.Lock()
				qrSession.URL = token.URL()
				qrSession.Token = token.String()
				qrSession.ExpiresAt = token.Expires()
				m.mu.Unlock()
				return nil
			}

			_, err := qrObj.Auth(ctx, loggedIn, show)
			m.mu.Lock()
			defer m.mu.Unlock()

			if err != nil {
				qrSession.Error = err
				slog.Warn("QR login finished with notice", "error", err)
				return err
			}

			qrSession.IsComplete = true
			slog.Info("Telegram QR login succeeded")
			return nil
		})
	}()

	// Wait up to 3 seconds for initial QR URL token generation
	for i := 0; i < 30; i++ {
		time.Sleep(100 * time.Millisecond)
		m.mu.Lock()
		if qrSession.URL != "" || qrSession.Error != nil {
			m.mu.Unlock()
			break
		}
		m.mu.Unlock()
	}

	return qrSession, nil
}

func createAuthClient(cfg ClientConfig) (*telegram.Client, tg.UpdateDispatcher, error) {
	if cfg.AppID == 0 || cfg.AppHash == "" {
		return nil, tg.UpdateDispatcher{}, errors.New("TG_API_ID and TG_API_HASH must be configured")
	}

	dispatcher := tg.NewUpdateDispatcher()
	opts := telegram.Options{
		UpdateHandler: dispatcher,
	}
	if cfg.SessionPath != "" {
		_ = os.MkdirAll(filepath.Dir(cfg.SessionPath), 0o755)
		opts.SessionStorage = &telegram.FileSessionStorage{
			Path: cfg.SessionPath,
		}
	}

	client := telegram.NewClient(cfg.AppID, cfg.AppHash, opts)
	return client, dispatcher, nil
}
