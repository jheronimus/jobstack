package model_test

import (
	"testing"
	"time"

	"jobstack/internal/model"
)

func TestCleanTextKey(t *testing.T) {
	cases := []struct {
		input    string
		expected string
	}{
		{"  Product   Manager! ", "product manager"},
		{"Senior Go-Developer (Remote)", "senior go developer remote"},
		{"Руководитель проектов / Project Manager", "руководитель проектов project manager"},
	}

	for _, tc := range cases {
		got := model.CleanTextKey(tc.input)
		if got != tc.expected {
			t.Errorf("CleanTextKey(%q) = %q; want %q", tc.input, got, tc.expected)
		}
	}
}

func TestCleanEmployerKey(t *testing.T) {
	cases := []struct {
		input    string
		expected string
	}{
		{"ООО Яндекс", "яндекс"},
		{"ПАО Сбербанк", "сбербанк"},
		{"ИП Иванов И.И.", "иванов и и"},
		{"Компания Авито", "авито"},
	}

	for _, tc := range cases {
		got := model.CleanEmployerKey(tc.input)
		if got != tc.expected {
			t.Errorf("CleanEmployerKey(%q) = %q; want %q", tc.input, got, tc.expected)
		}
	}
}

func TestMatchEmployers(t *testing.T) {
	if !model.MatchEmployers("яндекс", "яндекс") {
		t.Error("expected matching identical employers")
	}
	if !model.MatchEmployers("сбер", "сбербанк") {
		t.Error("expected matching substring employers")
	}
	if !model.MatchEmployers("тинькофф", "тинькоффа") {
		t.Error("expected matching inflection employers")
	}
	if model.MatchEmployers("яндекс", "озон") {
		t.Error("expected false for distinct employers")
	}
}

func TestJobURLs(t *testing.T) {
	score := 85
	now := time.Now()
	j := model.Job{
		AdsID:     "tg:-100123456:789",
		Title:     "Lead",
		Employer:  "Acme",
		Score:     &score,
		TGID:      "-100123456:789",
		RankedAt:  &now,
		ExtraURLs: "https://hh.ru/vacancy/111, https://t.me/c/999/1",
	}

	if j.PrimaryURL() != "https://t.me/c/123456/789" {
		t.Errorf("unexpected PrimaryURL: %s", j.PrimaryURL())
	}
	if len(j.ExtraURLList()) != 2 {
		t.Errorf("expected 2 extra urls, got %d", len(j.ExtraURLList()))
	}
	if j.ScoreVal() != 85 {
		t.Errorf("expected score 85, got %d", j.ScoreVal())
	}
}
