package telegram

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"jobstack/internal/db"
)

var whitespaceRegex = regexp.MustCompile(`[^\S\r\n]+`)

// MessageInput contains raw Telegram message metadata and text.
type MessageInput struct {
	ChannelID       int64     `json:"channel_id"`
	ChannelUsername string    `json:"channel_username,omitempty"`
	Category        string    `json:"category,omitempty"`
	MessageID       int64     `json:"message_id"`
	Text            string    `json:"text"`
	Date            time.Time `json:"date"`
	Views           int       `json:"views,omitempty"`
	Forwards        int       `json:"forwards,omitempty"`
	IsService       bool      `json:"is_service,omitempty"`
}

// CleanText standardizes whitespace and newlines for consistent hashing.
func CleanText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	lines := strings.Split(text, "\n")
	var cleanedLines []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(whitespaceRegex.ReplaceAllString(line, " "))
		if trimmed != "" {
			cleanedLines = append(cleanedLines, trimmed)
		}
	}
	return strings.Join(cleanedLines, "\n")
}

// ComputeFingerprint calculates a SHA-256 hash of cleaned message text.
func ComputeFingerprint(text string) string {
	cleaned := CleanText(text)
	if cleaned == "" {
		return ""
	}
	hash := sha256.Sum256([]byte(cleaned))
	return hex.EncodeToString(hash[:])
}

// ParseMessageToRawAd transforms raw message metadata into a db.RawAd.
func ParseMessageToRawAd(msg MessageInput) (*db.RawAd, bool) {
	if msg.IsService {
		return nil, false
	}

	cleaned := CleanText(msg.Text)
	if cleaned == "" {
		return nil, false
	}

	fingerprint := ComputeFingerprint(cleaned)
	if fingerprint == "" {
		return nil, false
	}

	payloadBytes, err := json.Marshal(msg)
	if err != nil {
		return nil, false
	}

	rawID := fmt.Sprintf("tg:%d:%d", msg.ChannelID, msg.MessageID)
	tgID := fmt.Sprintf("%d:%d", msg.ChannelID, msg.MessageID)

	return &db.RawAd{
		ID:          rawID,
		Fingerprint: fingerprint,
		Source:      "telegram",
		TGID:        tgID,
		Category:    msg.Category,
		Payload:     string(payloadBytes),
		PublishedAt: msg.Date.UTC(),
	}, true
}

// IngestMessages parses a slice of raw messages and stores them in the database.
func IngestMessages(ctx context.Context, st *db.Store, messages []MessageInput) (int, error) {
	if len(messages) == 0 {
		return 0, nil
	}

	var rawAds []db.RawAd
	for _, m := range messages {
		if ad, ok := ParseMessageToRawAd(m); ok {
			rawAds = append(rawAds, *ad)
		}
	}

	if len(rawAds) == 0 {
		return 0, nil
	}

	return st.SaveRawAds(ctx, rawAds)
}
