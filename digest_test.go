package main

import (
	"strings"
	"testing"
)

func TestDigest_FormatFull(t *testing.T) {
	jobs := []Job{
		{
			AdsID:      "hh:123",
			Title:      "Product Manager",
			Employer:   "Yandex",
			Town:       "Москва",
			WorkMode:   "hybrid",
			Salary:     "250 000 руб.",
			Body:       "• Ответственность за продукт\n• Работа с командой",
			HHID:       "123",
			IsEligible: true,
		},
	}

	out := FormatFull(jobs)
	if !strings.Contains(out, "Product Manager") {
		t.Fatalf("expected title in digest output: %s", out)
	}
	if strings.Contains(out, "%") {
		t.Fatalf("unexpected percentage score in digest output: %s", out)
	}
	if !strings.Contains(out, "Москва") {
		t.Fatalf("expected town in digest output: %s", out)
	}
	if !strings.Contains(out, "https://hh.ru/vacancy/123") {
		t.Fatalf("expected vacancy url in digest output: %s", out)
	}
}

func TestDigest_FormatEmpty(t *testing.T) {
	out := FormatFull(nil)
	if !strings.Contains(out, "Нет подходящих вакансий.") {
		t.Fatalf("unexpected empty text: %s", out)
	}
}

func TestDigest_SplitChunks(t *testing.T) {
	longLine := strings.Repeat("A", 2000)
	text := longLine + "\n" + longLine + "\n" + longLine

	chunks := SplitTextChunks(text)
	if len(chunks) < 2 {
		t.Fatalf("expected text to be split into chunks, got %d", len(chunks))
	}
	for i, c := range chunks {
		if len(c) > 4096 {
			t.Fatalf("chunk %d exceeds 4096 bytes: len=%d", i, len(c))
		}
	}
}

func TestDigest_FormatEscaping(t *testing.T) {
	jobs := []Job{
		{
			AdsID:      "tg:456",
			Title:      "C++ & Go Lead <Remote>",
			Employer:   "Acme & Co",
			Body:       "Tech: <script> & tags",
			TGID:       "-100123:456",
			IsEligible: true,
		},
	}
	out := FormatFull(jobs)
	if !strings.Contains(out, "C++ &amp; Go Lead &lt;Remote&gt;") {
		t.Fatalf("expected escaped title, got: %s", out)
	}
	if !strings.Contains(out, "Acme &amp; Co") {
		t.Fatalf("expected escaped employer, got: %s", out)
	}
	if !strings.Contains(out, "&lt;script&gt; &amp; tags") {
		t.Fatalf("expected escaped description body, got: %s", out)
	}
	if !strings.Contains(out, "<b><a href=\"https://t.me/c/123/456\">") {
		t.Fatalf("expected unescaped HTML tag wrapper, got: %s", out)
	}
}

func TestDigest_InBatchDeduplication(t *testing.T) {
	history := make(map[string]bool)
	job1 := Job{
		AdsID:    "tg:100:1",
		Title:    "Product Manager",
		Employer: "Yandex",
	}
	job2 := Job{
		AdsID:    "tg:200:2",
		Title:    "Product Manager",
		Employer: "Yandex",
	}

	if IsJobDelivered(job1, history) {
		t.Fatalf("job1 should not be delivered yet")
	}
	RecordJobInHistory(job1, history)

	// job2 from a different channel should now be caught as duplicate
	if !IsJobDelivered(job2, history) {
		t.Fatalf("job2 should be detected as in-batch duplicate of job1")
	}
}

func TestDigest_SplitVacancyBoundaries(t *testing.T) {
	vacancy := strings.Repeat("X", 1500)
	text := vacancy + "\n\n" + vacancy + "\n\n" + vacancy

	chunks := SplitTextChunks(text)
	if len(chunks) != 2 {
		t.Fatalf("expected 2 chunks, got %d", len(chunks))
	}
	for i, c := range chunks {
		if len(c) > 4000 {
			t.Fatalf("chunk %d exceeds 4000: len=%d", i, len(c))
		}
	}
	// First chunk should contain 2 vacancies separated by \n\n
	if !strings.Contains(chunks[0], "\n\n") {
		t.Fatalf("expected chunk 0 to keep full vacancies joined by \\n\\n")
	}
}
