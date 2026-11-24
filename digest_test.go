package main

import (
	"strings"
	"testing"
)

func TestFormatFull(t *testing.T) {
	cases := []struct {
		name        string
		jobs        []Job
		wantContain []string
		wantAbsent  []string
	}{
		{
			name:        "empty jobs",
			jobs:        nil,
			wantContain: []string{"Нет подходящих вакансий."},
		},
		{
			name: "headhunter job",
			jobs: []Job{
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
			},
			wantContain: []string{"Product Manager", "Москва", "https://hh.ru/vacancy/123"},
			wantAbsent:  []string{"%"},
		},
		{
			name: "html escaping preserves wrapper tags",
			jobs: []Job{
				{
					AdsID:      "tg:456",
					Title:      "C++ & Go Lead <Remote>",
					Employer:   "Acme & Co",
					Body:       "Tech: <script> & tags",
					TGID:       "-100123:456",
					IsEligible: true,
				},
			},
			wantContain: []string{
				"C++ &amp; Go Lead &lt;Remote&gt;",
				"Acme &amp; Co",
				"&lt;script&gt; &amp; tags",
				`<b><a href="https://t.me/c/123/456">`,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := FormatFull(tc.jobs)
			for _, sub := range tc.wantContain {
				if !strings.Contains(out, sub) {
					t.Errorf("output missing %q:\n%s", sub, out)
				}
			}
			for _, sub := range tc.wantAbsent {
				if strings.Contains(out, sub) {
					t.Errorf("output unexpectedly contains %q:\n%s", sub, out)
				}
			}
		})
	}
}

func TestSplitTextChunks(t *testing.T) {
	longLine := strings.Repeat("A", 2000)
	vacancy := strings.Repeat("X", 1500)

	cases := []struct {
		name         string
		text         string
		wantMinChunk int
		wantMaxLen   int
		wantJoiner   string
	}{
		{
			name:         "splits long lines under telegram limit",
			text:         longLine + "\n" + longLine + "\n" + longLine,
			wantMinChunk: 2,
			wantMaxLen:   4096,
		},
		{
			name:         "preserves vacancy boundaries",
			text:         vacancy + "\n\n" + vacancy + "\n\n" + vacancy,
			wantMinChunk: 2,
			wantMaxLen:   4000,
			wantJoiner:   "\n\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chunks := SplitTextChunks(tc.text)
			if len(chunks) < tc.wantMinChunk {
				t.Fatalf("got %d chunks, want >= %d", len(chunks), tc.wantMinChunk)
			}
			for i, c := range chunks {
				if len(c) > tc.wantMaxLen {
					t.Fatalf("chunk %d len=%d exceeds %d", i, len(c), tc.wantMaxLen)
				}
			}
			if tc.wantJoiner != "" && !strings.Contains(chunks[0], tc.wantJoiner) {
				t.Errorf("chunk 0 missing %q", tc.wantJoiner)
			}
		})
	}
}

func TestInBatchDeduplication(t *testing.T) {
	history := make(map[string]bool)
	job1 := Job{AdsID: "tg:100:1", Title: "Product Manager", Employer: "Yandex"}
	job2 := Job{AdsID: "tg:200:2", Title: "Product Manager", Employer: "Yandex"}

	if IsJobDelivered(job1, history) {
		t.Fatal("job1 should not be delivered yet")
	}
	RecordJobInHistory(job1, history)

	if !IsJobDelivered(job2, history) {
		t.Fatal("job2 from another channel should be detected as duplicate")
	}
}
