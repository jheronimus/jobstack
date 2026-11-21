package main

import (
	"strings"
	"testing"
)

func TestIsEligibleLocation(t *testing.T) {
	tests := []struct {
		name     string
		country  string
		town     string
		workMode string
		want     bool
	}{
		{"Foreign country remote", "Cyprus", "Limassol", "remote", false},
		{"Foreign country onsite", "USA", "New York", "office", false},
		{"Russia remote anywhere", "Россия", "Казань", "remote", true},
		{"Russia remote empty town", "Россия", "", "удаленка", true},
		{"Russia Moscow onsite", "Россия", "Москва", "office", true},
		{"Russia Moscow hybrid", "РФ", "город Москва", "гибрид", true},
		{"Russia SPb onsite", "Россия", "Санкт-Петербург", "on-site", false},
		{"Russia SPb hybrid", "Россия", "Санкт-Петербург", "hybrid", false},
		{"Inferred Moscow without country", "", "Москва", "office", true},
		{"Inferred remote without country", "", "", "remote", true},
		{"Inferred other town onsite", "", "Новосибирск", "office", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := IsEligibleLocation(tt.country, tt.town, tt.workMode)
			if got != tt.want {
				t.Errorf("IsEligibleLocation(%q, %q, %q) = %v, want %v", tt.country, tt.town, tt.workMode, got, tt.want)
			}
		})
	}
}

func TestMatchEmployers(t *testing.T) {
	if !MatchEmployers("Яндекс", "ООО Яндекс") && !MatchEmployers(CleanEmployerKey("ООО Яндекс"), CleanEmployerKey("Яндекс")) {
		t.Errorf("expected clean employer match")
	}
	if !MatchEmployers(CleanEmployerKey("Т-Банк"), CleanEmployerKey("ТБанк")) {
		t.Errorf("expected hyphenless employer match for Т-Банк vs ТБанк")
	}
	if MatchEmployers("Google", "Microsoft") {
		t.Errorf("expected mismatch")
	}
}

func TestMatchTitles(t *testing.T) {
	if !MatchTitles("Арт-директор", "АртДиректор") {
		t.Errorf("expected match for Арт-директор vs АртДиректор")
	}
	if !MatchTitles("Веб-дизайнер", "Вебдизайнер") {
		t.Errorf("expected match for Веб-дизайнер vs Вебдизайнер")
	}
	if !MatchTitles("Product Manager", "product manager") {
		t.Errorf("expected match for case differences")
	}
	if MatchTitles("Product Manager", "Project Manager") {
		t.Errorf("expected mismatch for Product vs Project Manager")
	}
}

func TestURLs(t *testing.T) {
	job := Job{
		AdsID: "hh:12345",
		HHID:  "12345",
		TGID:  "-100123456:789",
	}
	if job.HHURL() != "https://hh.ru/vacancy/12345" {
		t.Errorf("unexpected HH URL: %s", job.HHURL())
	}
	if job.TGURL() != "https://t.me/c/123456/789" {
		t.Errorf("unexpected TG URL: %s", job.TGURL())
	}
	if job.PrimaryURL() != "https://hh.ru/vacancy/12345" {
		t.Errorf("unexpected primary URL: %s", job.PrimaryURL())
	}
	if job.SecondaryTGURL() != "https://t.me/c/123456/789" {
		t.Errorf("unexpected secondary TG URL: %s", job.SecondaryTGURL())
	}

	data, err := job.MarshalJSON()
	if err != nil {
		t.Fatalf("marshal error: %v", err)
	}
	jsonStr := string(data)
	if !strings.Contains(jsonStr, `"hh_url":"https://hh.ru/vacancy/12345"`) {
		t.Errorf("expected hh_url in json, got: %s", jsonStr)
	}
	if !strings.Contains(jsonStr, `"tg_url":"https://t.me/c/123456/789"`) {
		t.Errorf("expected tg_url in json, got: %s", jsonStr)
	}
}
