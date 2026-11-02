package digest_test

import (
	"fmt"
	"strings"
	"testing"

	"jobstack/internal/digest"
	"jobstack/internal/model"
)

func intPtr(v int) *int {
	return &v
}

func sampleJobs() []model.Job {
	return []model.Job{
		{
			AdsID:     "tg:101:1",
			Title:     "Lead Product Manager",
			Employer:  "Fintech Startup",
			WorkMode:  "remote",
			Salary:    "300 000 – 400 000 ₽",
			Body:      "- Управление продуктом\n- Запуск новых фичей",
			Score:     intPtr(95),
			FitReason: "Отличный матч по роли и домену финтех.",
			TGID:      "101:1",
		},
		{
			AdsID:     "hh:202",
			Title:     "Product Manager",
			Employer:  "E-com Platform",
			WorkMode:  "hybrid",
			Salary:    "от 250 000 ₽",
			Body:      "- Развитие корзины и чекаута",
			Score:     intPtr(75),
			FitReason: "Хороший опыт, но гибридный формат.",
			HHID:      "202",
		},
		{
			AdsID:     "tg:303:3",
			Title:     "Маркетинговый аналитик",
			Employer:  "Agency X",
			WorkMode:  "remote",
			Body:      "- Анализ каналов трафика",
			Score:     intPtr(55),
			FitReason: "Смежная аналитическая позиция.",
			TGID:      "303:3",
		},
	}
}

func TestFormat_BuiltinDefaultTemplate(t *testing.T) {
	jobs := sampleJobs()
	text := digest.FormatFull(jobs)

	if !strings.Contains(text, "<b><a href=\"https://t.me/c/101/1\">Lead Product Manager (95%)</a></b>") {
		t.Errorf("expected Lead Product Manager link header in digest, got: %s", text)
	}
	if !strings.Contains(text, "<b><a href=\"https://hh.ru/vacancy/202\">Product Manager (75%)</a></b>") {
		t.Errorf("expected Product Manager link header in digest, got: %s", text)
	}
	if !strings.Contains(text, "<b><a href=\"https://t.me/c/303/3\">Маркетинговый аналитик (55%)</a></b>") {
		t.Errorf("expected Marketing Analyst link header in digest, got: %s", text)
	}
	if !strings.Contains(text, "Fintech Startup") {
		t.Error("expected Fintech Startup job details")
	}
	if !strings.Contains(text, "• Управление продуктом") || !strings.Contains(text, "• Запуск новых фичей") {
		t.Errorf("expected rewritten description bullets in digest, got: %s", text)
	}
	if strings.Contains(text, "Отличный матч по роли и домену финтех.") {
		t.Errorf("expected reasoning excerpt to be excluded from digest, got: %s", text)
	}
}

func TestFormatFull_RendersAllWithoutLimits(t *testing.T) {
	jobs := sampleJobs()
	text := digest.FormatFull(jobs)

	if !strings.Contains(text, "Lead Product Manager (95%)") {
		t.Errorf("expected Lead Product Manager in full digest, got: %s", text)
	}
	if !strings.Contains(text, "Fintech Startup") {
		t.Errorf("expected Fintech Startup in full digest, got: %s", text)
	}
}

func TestFormat_EmptyJobsPlaceholder(t *testing.T) {
	jobs := []model.Job{}
	text := digest.FormatFull(jobs)

	if !strings.Contains(text, "Нет подходящих вакансий (с оценкой 70%+).") {
		t.Error("expected empty placeholder when no jobs available")
	}
}

func TestFormat_DualLinkWithTelegramOrigin(t *testing.T) {
	score := 90
	jobs := []model.Job{
		{
			AdsID:     "hh:123456",
			Title:     "Head of Marketing",
			Employer:  "Fintech Bank",
			WorkMode:  "remote",
			Salary:    "от 400 000 ₽",
			HHID:      "123456",
			TGID:      "-100111222333:88",
			Score:     &score,
			FitReason: "Прямое попадание в роль.",
		},
	}

	text := digest.FormatFull(jobs)

	expectedHeader := `<b><a href="https://hh.ru/vacancy/123456">Head of Marketing (90%)</a></b> (<a href="https://t.me/c/111222333/88">TG</a>)`
	if !strings.Contains(text, expectedHeader) {
		t.Errorf("expected dual link header in digest, got: %s", text)
	}
}

func TestSplitTextChunks(t *testing.T) {
	// Empty text
	emptyChunks := digest.SplitTextChunks("")
	if len(emptyChunks) != 1 || !strings.Contains(emptyChunks[0], "Нет подходящих вакансий") {
		t.Fatalf("unexpected empty text chunks: %+v", emptyChunks)
	}

	// Normal text with multiple cards
	card1 := "<b>Card 1</b>\nDescription 1"
	card2 := "<b>Card 2</b>\nDescription 2"
	joined := card1 + "\n\n" + card2
	chunks := digest.SplitTextChunks(joined)
	if len(chunks) != 1 || chunks[0] != joined {
		t.Fatalf("expected single chunk for small cards, got: %+v", chunks)
	}

	// Large text splitting into multiple chunks
	bigCard := strings.Repeat("A", 2500)
	bigText := bigCard + "\n\n" + bigCard
	chunks = digest.SplitTextChunks(bigText)
	if len(chunks) != 2 {
		t.Fatalf("expected 2 chunks for large cards, got: %d", len(chunks))
	}

	// Text glued together with single newlines (digest #40 scenario)
	var sb strings.Builder
	for i := 0; i < 50; i++ {
		if i > 0 {
			sb.WriteString("\n")
		}
		sb.WriteString(fmt.Sprintf("<b><a href=\"https://example.com/%d\">Role %d (80%%)</a></b> · Company\n<i>Reason for match %d</i>", i, i, i))
	}
	gluedText := sb.String()
	if len([]rune(gluedText)) < 4000 {
		t.Fatalf("expected gluedText to exceed 4000 chars, got %d", len([]rune(gluedText)))
	}
	gluedChunks := digest.SplitTextChunks(gluedText)
	if len(gluedChunks) < 2 {
		t.Fatalf("expected glued text to be split into multiple chunks, got %d", len(gluedChunks))
	}
	for i, chunk := range gluedChunks {
		if runes := len([]rune(chunk)); runes > 3900 {
			t.Errorf("chunk %d exceeds 3900 runes: %d", i, runes)
		}
	}
}

func TestFormatFull_DoubleNewlineSeparation(t *testing.T) {
	score1 := 85
	score2 := 80
	jobs := []model.Job{
		{
			AdsID:     "hh:1001",
			Title:     "Product Manager",
			Score:     &score1,
			FitReason: "Great match",
		},
		{
			AdsID:     "hh:1002",
			Title:     "Lead Designer",
			Score:     &score2,
			FitReason: "Good design skills",
		},
	}
	rendered := digest.FormatFull(jobs)
	if !strings.Contains(rendered, "\n\n<b><a href=\"https://hh.ru/vacancy/1002\">") {
		t.Fatalf("expected double newline between jobs in FormatFull, got:\n%s", rendered)
	}
}

func TestIsJobDelivered(t *testing.T) {
	history := map[string]bool{
		"https://hh.ru/vacancy/12345": true,
		"hh:12345":                    true,
		"12345":                       true,
		"главный редактор|клерк ру":   true,
	}

	// 1. Match by Primary URL
	j1 := model.Job{
		AdsID:    "hh:12345",
		HHID:     "12345",
		Title:    "Another Title",
		Employer: "Another Employer",
	}
	if !digest.IsJobDelivered(j1, history) {
		t.Errorf("expected j1 to be detected as delivered by HHID/URL")
	}

	// 2. Match by normalized title and employer
	j2 := model.Job{
		AdsID:    "hh:99999",
		HHID:     "99999",
		Title:    "Главный редактор",
		Employer: "ООО «Клерк.Ру»",
	}
	if !digest.IsJobDelivered(j2, history) {
		t.Errorf("expected j2 to be detected as delivered by title+employer")
	}

	// 3. New un-delivered job
	j3 := model.Job{
		AdsID:    "hh:88888",
		HHID:     "88888",
		Title:    "Шеф-редактор",
		Employer: "Т—Ж",
	}
	if digest.IsJobDelivered(j3, history) {
		t.Errorf("expected j3 to NOT be detected as delivered")
	}
}
