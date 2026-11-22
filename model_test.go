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
		{"Russia empty town onsite (Moscow fallback)", "Россия", "", "office", true},
		{"Russia Moscow onsite", "Россия", "Москва", "office", true},
		{"Russia Moscow hybrid", "РФ", "город Москва", "гибрид", true},
		{"Russia SPb onsite", "Россия", "Санкт-Петербург", "on-site", false},
		{"Russia SPb hybrid", "Россия", "Санкт-Петербург", "hybrid", false},
		{"Inferred Moscow without country", "", "Москва", "office", true},
		{"Inferred remote without country", "", "", "remote", true},
		{"Inferred empty town hybrid (Moscow fallback)", "", "", "hybrid", true},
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

func TestJobHelperMethods(t *testing.T) {
	job := Job{
		AdsID:     "hh:999",
		Title:     "",
		Body:      "  some text description  ",
		ExtraURLs: "https://hh.ru/1, https://hh.ru/2",
	}
	if job.DisplayTitle() != "Вакансия" {
		t.Errorf("expected fallback title, got %q", job.DisplayTitle())
	}
	job.Title = "Marketing Lead"
	if job.DisplayTitle() != "Marketing Lead" {
		t.Errorf("expected title, got %q", job.DisplayTitle())
	}
	if job.OriginURL() != "https://hh.ru/vacancy/999" {
		t.Errorf("expected origin url, got %q", job.OriginURL())
	}
	if job.Description() != "some text description" {
		t.Errorf("expected trimmed description, got %q", job.Description())
	}
	links := job.ExtraLinks()
	if len(links) != 2 || links[0].Label != "зеркало 1" || links[1].URL != "https://hh.ru/2" {
		t.Errorf("unexpected extra links: %+v", links)
	}
}

func TestRawAdMetadata(t *testing.T) {
	tgAd := RawAd{
		ID:      "tg:100:200",
		Source:  "telegram",
		TGID:    "-100100:200",
		Payload: `{"channel":"marketing_jobs","text":"Senior Marketer needed","url":"https://t.me/marketing_jobs/200"}`,
	}
	label, url, snippet := tgAd.Metadata()
	if label != "@marketing_jobs" || url != "https://t.me/marketing_jobs/200" || snippet != "Senior Marketer needed" {
		t.Errorf("unexpected tg metadata: %s, %s, %s", label, url, snippet)
	}

	hhAd := RawAd{
		ID:      "hh:777",
		Source:  "headhunter",
		HHID:    "777",
		Payload: `{"title":"Product Director","url":"https://hh.ru/vacancy/777","description":"Leading the product org"}`,
	}
	label, url, snippet = hhAd.Metadata()
	if label != "HH: Product Director" || url != "https://hh.ru/vacancy/777" || snippet != "Leading the product org" {
		t.Errorf("unexpected hh metadata: %s, %s, %s", label, url, snippet)
	}
}
