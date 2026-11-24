package main

import (
	"os"
	"strings"
	"testing"
)

func TestIsEligibleLocation(t *testing.T) {
	cases := []struct {
		name     string
		country  string
		town     string
		workMode string
		want     bool
	}{
		{"foreign remote", "Cyprus", "Limassol", "remote", false},
		{"foreign onsite", "USA", "New York", "office", false},
		{"russia remote anywhere", "Россия", "Казань", "remote", true},
		{"russia remote empty town", "Россия", "", "удаленка", true},
		{"russia empty town onsite (moscow fallback)", "Россия", "", "office", true},
		{"russia moscow onsite", "Россия", "Москва", "office", true},
		{"russia moscow hybrid", "РФ", "город Москва", "гибрид", true},
		{"russia spb onsite", "Россия", "Санкт-Петербург", "on-site", false},
		{"russia spb hybrid", "Россия", "Санкт-Петербург", "hybrid", false},
		{"inferred moscow without country", "", "Москва", "office", true},
		{"inferred remote without country", "", "", "remote", true},
		{"inferred empty town hybrid", "", "", "hybrid", true},
		{"inferred other town onsite", "", "Новосибирск", "office", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsEligibleLocation(tc.country, tc.town, tc.workMode); got != tc.want {
				t.Errorf("IsEligibleLocation(%q, %q, %q) = %v, want %v", tc.country, tc.town, tc.workMode, got, tc.want)
			}
		})
	}
}

func TestMatchEmployersAndTitles(t *testing.T) {
	t.Run("employers", func(t *testing.T) {
		cases := []struct {
			a, b string
			want bool
		}{
			{CleanEmployerKey("ООО Яндекс"), CleanEmployerKey("Яндекс"), true},
			{CleanEmployerKey("Т-Банк"), CleanEmployerKey("ТБанк"), true},
			{"Google", "Microsoft", false},
		}
		for _, tc := range cases {
			if got := MatchEmployers(tc.a, tc.b); got != tc.want {
				t.Errorf("MatchEmployers(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		}
	})

	t.Run("titles", func(t *testing.T) {
		cases := []struct {
			a, b string
			want bool
		}{
			{"Арт-директор", "АртДиректор", true},
			{"Веб-дизайнер", "Вебдизайнер", true},
			{"Product Manager", "product manager", true},
			{"Product Manager", "Project Manager", false},
		}
		for _, tc := range cases {
			if got := MatchTitles(tc.a, tc.b); got != tc.want {
				t.Errorf("MatchTitles(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
		}
	})
}

func TestJobURLsAndHelpers(t *testing.T) {
	job := Job{
		AdsID:     "hh:12345",
		HHID:      "12345",
		TGID:      "-100123456:789",
		Body:      "  some text description  ",
		ExtraURLs: "https://hh.ru/1, https://hh.ru/2",
	}

	if got := job.HHURL(); got != "https://hh.ru/vacancy/12345" {
		t.Errorf("HHURL() = %q", got)
	}
	if got := job.TGURL(); got != "https://t.me/c/123456/789" {
		t.Errorf("TGURL() = %q", got)
	}
	if got := job.PrimaryURL(); got != "https://hh.ru/vacancy/12345" {
		t.Errorf("PrimaryURL() = %q", got)
	}
	if got := job.SecondaryTGURL(); got != "https://t.me/c/123456/789" {
		t.Errorf("SecondaryTGURL() = %q", got)
	}
	if got := job.DisplayTitle(); got != "Вакансия" {
		t.Errorf("DisplayTitle() empty = %q, want Вакансия", got)
	}
	job.Title = "Marketing Lead"
	if got := job.DisplayTitle(); got != "Marketing Lead" {
		t.Errorf("DisplayTitle() = %q, want Marketing Lead", got)
	}
	if got := job.Description(); got != "some text description" {
		t.Errorf("Description() = %q", got)
	}
	links := job.ExtraLinks()
	if len(links) != 2 || links[0].Label != "зеркало 1" || links[1].URL != "https://hh.ru/2" {
		t.Errorf("ExtraLinks() = %+v", links)
	}

	data, err := job.MarshalJSON()
	if err != nil {
		t.Fatalf("MarshalJSON: %v", err)
	}
	jsonStr := string(data)
	if !strings.Contains(jsonStr, `"hh_url":"https://hh.ru/vacancy/12345"`) || !strings.Contains(jsonStr, `"tg_url":"https://t.me/c/123456/789"`) {
		t.Errorf("MarshalJSON missing computed URLs: %s", jsonStr)
	}
}

func TestRawAdMetadata_FromFixtures(t *testing.T) {
	hhPayload, err := os.ReadFile("testdata/hh_ad.json")
	if err != nil {
		t.Fatalf("read testdata/hh_ad.json: %v", err)
	}
	tgPayload, err := os.ReadFile("testdata/tg_ad_single.json")
	if err != nil {
		t.Fatalf("read testdata/tg_ad_single.json: %v", err)
	}

	cases := []struct {
		name      string
		ad        RawAd
		wantLabel string
		wantURL   string
		wantSnip  string
	}{
		{
			name:      "real headhunter ad",
			ad:        RawAd{ID: "hh:136456452", Source: "headhunter", HHID: "136456452", Payload: string(hhPayload)},
			wantLabel: "HH: Technical Product Owner",
			wantURL:   "https://hh.ru/vacancy/136456452",
			wantSnip:  "Technical Product Owner",
		},
		{
			name:      "real telegram ad",
			ad:        RawAd{ID: "tg:1841503274:2917", Source: "telegram", TGID: "-1001841503274:2917", Payload: string(tgPayload)},
			wantLabel: "TG: -1001841503274:2917",
			wantURL:   "https://t.me/c/1841503274/2917",
			wantSnip:  "Первый жёлтый листик",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			label, url, snippet := tc.ad.Metadata()
			if label != tc.wantLabel {
				t.Errorf("label = %q, want %q", label, tc.wantLabel)
			}
			if url != tc.wantURL {
				t.Errorf("url = %q, want %q", url, tc.wantURL)
			}
			if !strings.Contains(snippet, tc.wantSnip) {
				t.Errorf("snippet %q does not contain %q", snippet, tc.wantSnip)
			}
		})
	}
}

func TestSanitizeTown(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", ""},
		{"simple moscow", "Москва", "Москва"},
		{"whitespace", "  Москва  ", "Москва"},
		{"abbreviation", "МСК", "Москва"},
		{"city prefix", "г. Москва", "Москва"},
		{"spb", "Санкт-Петербург", "Санкт-Петербург"},
		{"quoted", `"Москва"`, "Москва"},
		{"reasoning leak", "Москва (МСК)\n(График работы: 09:00 - 18:00 по МСК... Поправка: Я поставлю town = \"Москва\".)", "Москва"},
		{"remote reasoning", "Удалённо (не указан конкретный город, но работа по удалённому графику...)", ""},
		{"unspecified", "не указан в тексте", ""},
		{"markdown wrapped", "*Москва*", "Москва"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SanitizeTown(tc.in); got != tc.want {
				t.Errorf("SanitizeTown(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestSanitizeSummary(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"simple bullets", "• Пункт 1\n• Пункт 2", "• Пункт 1\n• Пункт 2"},
		{
			"markdown asterisks and bullets",
			"* • Работа в сфере цифрового маркетинга.\n* • Управление блогерами.\n* • Разработка стратегии.\n* *",
			"• Работа в сфере цифрового маркетинга.\n• Управление блогерами.\n• Разработка стратегии.",
		},
		{
			"wrapped in asterisks",
			"*Развивать и актуализировать бренд-платформу, разрабатывать стратегии.*",
			"Развивать и актуализировать бренд-платформу, разрабатывать стратегии.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SanitizeSummary(tc.in); got != tc.want {
				t.Errorf("SanitizeSummary(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
