package digest_test

import (
	"strings"
	"testing"

	"jobstack/internal/classifier"
	"jobstack/internal/digest"
	"jobstack/internal/store"
)

func sampleJobs() []classifier.ScoredJob {
	return []classifier.ScoredJob{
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
}

func TestFormat_BuiltinDefaultTemplate(t *testing.T) {
	jobs := sampleJobs()
	text := digest.Format(jobs, "")

	if !strings.Contains(text, "<b>Рекомендую</b>") {
		t.Error("expected '<b>Рекомендую</b>' section header")
	}
	if !strings.Contains(text, "<b>Можно рассмотреть</b>") {
		t.Error("expected '<b>Можно рассмотреть</b>' section header")
	}
	if !strings.Contains(text, "<b>На всякий случай</b>") {
		t.Error("expected '<b>На всякий случай</b>' section header")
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

func TestFormat_CustomGoTemplate(t *testing.T) {
	jobs := sampleJobs()
	customTmpl := `🌟 Top: {{ range .Recommended }}{{ .Title }} at {{ .Employer }} -> {{ .OriginURL }}{{ end }}`

	text := digest.Format(jobs, customTmpl)

	if !strings.Contains(text, "🌟 Top:") {
		t.Errorf("expected rendered custom template prefix, got: %s", text)
	}
	if !strings.Contains(text, "Lead Product Manager at Fintech Startup -> https://t.me/c/101/1") {
		t.Errorf("expected rendered custom template content, got: %s", text)
	}
}

func TestFormat_InvalidCustomTemplateFallback(t *testing.T) {
	jobs := sampleJobs()
	invalidTmpl := `{{ .BrokenSyntax`

	text := digest.Format(jobs, invalidTmpl)

	if !strings.Contains(text, "<b>Рекомендую</b>") {
		t.Error("expected fallback to default template on syntax error")
	}
}

func TestFormat_EmptyTierPlaceholder(t *testing.T) {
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

	if !strings.Contains(text, "<b>Рекомендую</b>") {
		t.Error("expected '<b>Рекомендую</b>' section")
	}
	if !strings.Contains(text, "Нет подходящих вакансий.") {
		t.Error("expected empty placeholder for unpopulated tiers")
	}
}

func TestFormat_CharacterLimitStrictEnforcement(t *testing.T) {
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
