package telegram_test

import (
	"testing"
	"time"

	"jobstack/internal/fetch/telegram"
)

func TestCleanChannelInput(t *testing.T) {
	tests := []struct {
		input    string
		expected string
	}{
		{"@product_jobs", "product_jobs"},
		{"product_jobs", "product_jobs"},
		{"https://t.me/product_jobs", "product_jobs"},
		{"http://t.me/product_jobs", "product_jobs"},
		{"t.me/product_jobs?start=123", "product_jobs"},
		{"https://t.me/product_jobs/456", "product_jobs"},
		{"  @marketing_lead  ", "marketing_lead"},
	}

	for _, tt := range tests {
		got := telegram.CleanChannelInput(tt.input)
		if got != tt.expected {
			t.Errorf("CleanChannelInput(%q) = %q; want %q", tt.input, got, tt.expected)
		}
	}
}

func TestFormatRelativeTime(t *testing.T) {
	now := time.Now().UTC()

	tests := []struct {
		name     string
		input    *time.Time
		expected string
	}{
		{"nil", nil, "Нет сообщений"},
		{"zero", &time.Time{}, "Нет сообщений"},
		{"just now", &now, "только что"},
	}

	for _, tt := range tests {
		got := telegram.FormatRelativeTime(tt.input)
		if got != tt.expected {
			t.Errorf("FormatRelativeTime(%s) = %q; want %q", tt.name, got, tt.expected)
		}
	}
}
