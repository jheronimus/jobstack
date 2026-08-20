package digest_test

import (
	"strings"
	"testing"

	"jobstack/internal/classifier"
	"jobstack/internal/digest"
	"jobstack/internal/store"
)

func TestFormatDigest_ThreeTiers(t *testing.T) {
	jobs := []classifier.ScoredJob{
		{
			Job: store.Job{
				AdsID:    "tg:101:1",
				Title:    "Lead Product Manager",
				Employer: "Fintech Startup",
				WorkMode: "remote",
				Salary:   "300 000 – 400 000 ₽",
				Body:     "- Управление продуктом\n- Запуск новых фичей",
			},
			Score:     95,
			Tier:      classifier.TierRecommended,
			FitReason: "Отличный матч по роли и домену финтех.",
			OriginURL: "https://t.me/c/101/1",
		},
		{
			Job: store.Job{
				AdsID:    "hh:202",
				Title:    "Product Manager",
				Employer: "E-com Platform",
				WorkMode: "hybrid",
				Salary:   "от 250 000 ₽",
				Body:     "- Развитие корзины и чекаута",
			},
			Score:     75,
			Tier:      classifier.TierConsider,
			FitReason: "Хороший опыт, но гибридный формат.",
			OriginURL: "https://hh.ru/vacancy/202",
		},
		{
			Job: store.Job{
				AdsID:    "tg:303:3",
				Title:    "Маркетинговый аналитик",
				Employer: "Agency X",
				WorkMode: "remote",
				Body:     "- Анализ каналов трафика",
			},
			Score:     55,
			Tier:      classifier.TierFallback,
			FitReason: "Смежная аналитическая позиция.",
			OriginURL: "https://t.me/c/303/3",
		},
	}

	text := digest.Format(jobs, "")

	if !strings.Contains(text, "Рекомендую") {
		t.Error("expected 'Рекомендую' section")
	}
	if !strings.Contains(text, "Можно рассмотреть") {
		t.Error("expected 'Можно рассмотреть' section")
	}
	if !strings.Contains(text, "На всякий случай") {
		t.Error("expected 'На всякий случай' section")
	}
	if !strings.Contains(text, "Fintech Startup") {
		t.Error("expected Fintech Startup job details")
	}
	if !strings.Contains(text, "https://t.me/c/101/1") {
		t.Error("expected origin link in digest")
	}
	if !strings.Contains(text, "https://hh.ru/vacancy/202") {
		t.Error("expected HH vacancy link in digest")
	}
}

func TestFormatDigest_EmptyTierPlaceholder(t *testing.T) {
	jobs := []classifier.ScoredJob{
		{
			Job: store.Job{
				AdsID:    "tg:101:1",
				Title:    "Head of Product",
				Employer: "ScaleUp",
				WorkMode: "remote",
			},
			Score:     92,
			Tier:      classifier.TierRecommended,
			FitReason: "Сильный управленческий матч.",
		},
	}

	text := digest.Format(jobs, "")

	if !strings.Contains(text, "Рекомендую") {
		t.Error("expected 'Рекомендую' section")
	}
	if !strings.Contains(text, "Нет подходящих вакансий.") {
		t.Error("expected empty placeholder for unpopulated tiers")
	}
}

func TestFormatDigest_CharacterLimitStrictEnforcement(t *testing.T) {
	var manyJobs []classifier.ScoredJob
	for i := 1; i <= 30; i++ {
		manyJobs = append(manyJobs, classifier.ScoredJob{
			Job: store.Job{
				AdsID:    "tg:999:1",
				Title:    "Senior Product Growth Manager with Long Description",
				Employer: "Very Big International Enterprise Corporation Limited",
				WorkMode: "remote worldwide",
				Salary:   "500 000 – 700 000 ₽",
				Body:     "- Много обязанностей и требований пункт 1\n- Пункт 2 с описанием задач\n- Пункт 3 с требованиями к стеку и опыту",
			},
			Score:     90 - i,
			Tier:      classifier.TierRecommended,
			FitReason: "Детальное обоснование соответствия кандидата требованиям вакансии и культуре компании.",
			OriginURL: "https://t.me/c/999/1",
		})
	}

	text := digest.Format(manyJobs, "")

	if len([]rune(text)) > 4096 {
		t.Fatalf("digest length exceeds Telegram 4096 character limit: %d chars", len([]rune(text)))
	}

	if !strings.Contains(text, "вакансий") {
		t.Error("expected truncation notice when jobs exceed limit")
	}
}

func TestEscapeMarkdownV2(t *testing.T) {
	raw := "Hello! This is *bold* & _italic_ with [link](url) and 3.5% + $100 - tax."
	escaped := digest.EscapeMarkdownV2(raw)

	specialChars := []string{"!", "*", "_", "[", "]", "(", ")", ".", "+", "-", "$"}
	for _, ch := range specialChars {
		if strings.Contains(escaped, ch) && !strings.Contains(escaped, `\`+ch) {
			t.Errorf("expected character %q to be escaped with backslash in %q", ch, escaped)
		}
	}
}
