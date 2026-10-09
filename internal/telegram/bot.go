package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"jobstack/internal/db"
)

const defaultBotBaseURL = "https://api.telegram.org"

// HealthStatus reports reachability and readiness of the Telegram Bot API / proxy.
type HealthStatus struct {
	IsConfigured bool
	IsHealthy    bool
	Message      string
	Endpoint     string
}

// CheckHealth verifies reachability of the Telegram Bot API and transparent proxy.
func CheckHealth(ctx context.Context, baseURL string) HealthStatus {
	if baseURL == "" {
		baseURL = defaultBotBaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")

	client := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL, nil)
	if err != nil {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("Ошибка создания запроса: %v", err),
			Endpoint:     baseURL,
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("Telegram API недоступен (%s)", baseURL),
			Endpoint:     baseURL,
		}
	}
	_ = resp.Body.Close()

	return HealthStatus{
		IsConfigured: true,
		IsHealthy:    true,
		Message:      "Telegram API и прокси активны",
		Endpoint:     baseURL,
	}
}

// BotConfig holds configuration for the Telegram Bot API client.
type BotConfig struct {
	Token   string
	BaseURL string
	Timeout time.Duration
}

// Bot handles sending messages and daily digests via Telegram Bot API.
type Bot struct {
	token   string
	baseURL string
	client  *http.Client
}

// NewBot creates a new Telegram Bot API client.
func NewBot(cfg BotConfig) *Bot {
	baseURL := cfg.BaseURL
	if baseURL == "" {
		baseURL = defaultBotBaseURL
	}
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}

	return &Bot{
		token:   cfg.Token,
		baseURL: strings.TrimRight(baseURL, "/"),
		client: &http.Client{
			Timeout: timeout,
		},
	}
}

// SendMessage delivers a text message to a specific Telegram chat with retry fallback.
func (b *Bot) SendMessage(ctx context.Context, chatID int64, text, parseMode string) error {
	if b.token == "" {
		return fmt.Errorf("telegram bot token is not configured")
	}

	url := fmt.Sprintf("%s/bot%s/sendMessage", b.baseURL, b.token)

	payload := map[string]any{
		"chat_id": chatID,
		"text":    text,
	}
	if parseMode != "" {
		payload["parse_mode"] = parseMode
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("send message request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		// If Markdown formatting failed, retry once with plain text
		if parseMode != "" {
			slog.Warn("telegram send markdown failed, retrying in plain text", "status", resp.StatusCode, "body", string(respBody))
			return b.SendMessage(ctx, chatID, text, "")
		}
		return fmt.Errorf("telegram API error HTTP %d: %s", resp.StatusCode, string(respBody))
	}

	var tgResp struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(respBody, &tgResp); err == nil && !tgResp.OK {
		return fmt.Errorf("telegram API response error: %s", tgResp.Description)
	}

	return nil
}

// DeliverDigest sends the formatted digest and records it into the database store.
func (b *Bot) DeliverDigest(ctx context.Context, st *db.Store, chatID int64, digestText string) error {
	slog.Info("delivering digest to telegram chat", "chat_id", chatID, "chars", len([]rune(digestText)))

	err := b.SendMessage(ctx, chatID, digestText, "HTML")
	if err != nil {
		slog.Error("failed to deliver digest to telegram", "error", err)
		_, _ = st.SaveDigest(ctx, digestText, "failed")
		return fmt.Errorf("deliver digest: %w", err)
	}

	_, err = st.SaveDigest(ctx, digestText, "delivered")
	if err != nil {
		slog.Warn("failed to record digest in store", "error", err)
	}

	slog.Info("digest delivered and recorded successfully")
	return nil
}
