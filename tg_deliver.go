package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
)

// BOT DIGEST DELIVERY
// ============================================================================
func (c *TGClient) Send(ctx context.Context, message string) error {
	if c.BotToken == "" {
		return errors.New("telegram bot token is empty")
	}
	if c.ChatID == 0 {
		return errors.New("telegram chat ID is zero")
	}

	return c.sendMessage(ctx, c.ChatID, message, "HTML")
}

func (c *TGClient) sendMessage(ctx context.Context, chatID int64, text, parseMode string) error {
	baseURL := c.BotBaseURL
	if baseURL == "" {
		baseURL = DefaultBotBaseURL
	}

	payload := map[string]any{
		"chat_id": chatID,
		"text":    text,
	}
	if parseMode != "" {
		payload["parse_mode"] = parseMode
	}

	jsonBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	apiURL := fmt.Sprintf("%s/bot%s/sendMessage", baseURL, c.BotToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(jsonBytes))
	if err != nil {
		return fmt.Errorf("create send request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("send message: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		if parseMode != "" {
			slog.Warn("telegram HTML parse error, retrying as plain text", "status", resp.StatusCode)
			return c.sendMessage(ctx, chatID, text, "")
		}
		return fmt.Errorf("telegram API error HTTP %d: %s", resp.StatusCode, string(respBody))
	}

	var tgResp struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(respBody, &tgResp); err == nil && !tgResp.OK {
		return fmt.Errorf("telegram API error: %s", tgResp.Description)
	}

	return nil
}
