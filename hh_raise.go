package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// RESUME AUTO-RAISE
// ============================================================================

var (
	resumeBlockRe   = regexp.MustCompile(`(?s)<div[^>]*data-qa="resume"[^>]*>.*?</div>`)
	resumeIDRe      = regexp.MustCompile(`data-qa-id="([^"]+)"`)
	actionableBtnRe = regexp.MustCompile(`data-qa="resume-update-button"|Поднять в поиске`)
)

// RaiseResult reports the outcome of raising resumes on HeadHunter.
type RaiseResult struct {
	Discovered  int
	Actionable  int
	Raised      int
	NextTouchIn time.Duration
	Message     string
}

type hhResumeState struct {
	Attributes struct {
		Hash               string `json:"hash"`
		Title              string `json:"title"`
		CanTouch           bool   `json:"canTouch"`
		CanPublishOrUpdate bool   `json:"canPublishOrUpdate"`
		NextTouchAt        int64  `json:"nextTouchAt"`
	} `json:"_attributes"`
}

// Auth verifies whether the configured cookies represent an active, authenticated session.
func (c *HHClient) Auth(ctx context.Context) error {
	if strings.TrimSpace(c.Cookies) == "" {
		return errors.New("cookies are empty")
	}

	htmlContent, err := c.doGet(ctx, "/applicant/my_resumes", "")
	if err != nil {
		if errors.Is(err, ErrSessionExpired) {
			return ErrSessionExpired
		}
		return fmt.Errorf("connect to HeadHunter: %w", err)
	}

	if strings.Contains(htmlContent, "data-qa=\"account-login-form\"") ||
		strings.Contains(htmlContent, "action=\"/account/login\"") ||
		strings.Contains(htmlContent, "data-qa=\"account-captcha-form\"") {
		return ErrSessionExpired
	}

	return nil
}

// RaiseCVs finds all actionable CVs and raises them in search.
func (c *HHClient) RaiseCVs(ctx context.Context) (*RaiseResult, error) {
	if strings.TrimSpace(c.Cookies) == "" {
		return nil, errors.New("cookies not configured")
	}

	c.dwell(1.0, 2.0)
	htmlContent, err := c.doGet(ctx, "/applicant/my_resumes", "")
	if err != nil {
		return nil, fmt.Errorf("load my_resumes: %w", err)
	}

	if strings.Contains(htmlContent, "data-qa=\"account-login-form\"") || strings.Contains(htmlContent, "action=\"/account/login\"") {
		return nil, ErrSessionExpired
	}

	unescaped := html.UnescapeString(htmlContent)
	structuredResumes := extractApplicantResumes(unescaped)

	var actionableIDs []string
	var discovered int
	var minNextTouchAt int64

	if len(structuredResumes) > 0 {
		discovered = len(structuredResumes)
		for _, r := range structuredResumes {
			if r.Attributes.CanTouch && r.Attributes.Hash != "" {
				actionableIDs = append(actionableIDs, r.Attributes.Hash)
			} else if r.Attributes.NextTouchAt > 0 {
				if minNextTouchAt == 0 || r.Attributes.NextTouchAt < minNextTouchAt {
					minNextTouchAt = r.Attributes.NextTouchAt
				}
			}
		}
	} else {
		blocks := resumeBlockRe.FindAllString(htmlContent, -1)
		discovered = len(blocks)
		if discovered == 0 {
			ids := resumeIDRe.FindAllStringSubmatch(htmlContent, -1)
			discovered = len(ids)
		}

		for _, block := range blocks {
			if actionableBtnRe.MatchString(block) {
				if idMatch := resumeIDRe.FindStringSubmatch(block); len(idMatch) > 1 {
					actionableIDs = append(actionableIDs, idMatch[1])
				}
			}
		}

		if len(actionableIDs) == 0 && actionableBtnRe.MatchString(htmlContent) {
			for _, idMatch := range resumeIDRe.FindAllStringSubmatch(htmlContent, -1) {
				if len(idMatch) > 1 {
					actionableIDs = append(actionableIDs, idMatch[1])
				}
			}
		}
	}

	actionable := len(actionableIDs)
	raised := 0

	for _, resumeID := range actionableIDs {
		c.dwell(1.5, 3.5)
		slog.Info("attempting to raise resume on HeadHunter", "resume_id", resumeID)

		form := url.Values{"resume": {resumeID}}
		postURL := fmt.Sprintf("/applicant/resumes/touch?resume=%s", resumeID)
		_, err := c.doPost(ctx, postURL, "/applicant/my_resumes", form)
		if err != nil {
			slog.Warn("raise request notice", "resume_id", resumeID, "error", err)
			continue
		}
		raised++
		c.dwell(2.0, 4.0)
	}

	var nextTouchIn time.Duration
	var msg string

	if actionable > 0 {
		msg = fmt.Sprintf("Обнаружено %d резюме, доступно для поднятия %d, успешно поднято %d.", discovered, actionable, raised)
	} else if minNextTouchAt > 0 {
		nextTouchIn = time.Until(time.UnixMilli(minNextTouchAt))
		if nextTouchIn > 0 {
			msg = fmt.Sprintf("Обнаружено %d резюме, все активны. Ближайшее поднятие через %s.", discovered, formatDuration(nextTouchIn))
		} else {
			msg = fmt.Sprintf("Обнаружено %d резюме, доступно для поднятия 0.", discovered)
		}
	} else {
		msg = fmt.Sprintf("Обнаружено %d резюме, доступно для поднятия 0.", discovered)
	}

	return &RaiseResult{
		Discovered:  discovered,
		Actionable:  actionable,
		Raised:      raised,
		NextTouchIn: nextTouchIn,
		Message:     msg,
	}, nil
}

func extractApplicantResumes(unescaped string) []hhResumeState {
	idx := strings.Index(unescaped, `"applicantResumes":`)
	if idx == -1 {
		return nil
	}
	start := idx + len(`"applicantResumes":`)
	for start < len(unescaped) && (unescaped[start] == ' ' || unescaped[start] == '\t' || unescaped[start] == '\n' || unescaped[start] == '\r') {
		start++
	}
	if start >= len(unescaped) || unescaped[start] != '[' {
		return nil
	}

	depth := 0
	inString := false
	escaped := false
	end := -1
	for i := start; i < len(unescaped); i++ {
		ch := unescaped[i]
		if inString {
			if escaped {
				escaped = false
			} else if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		if ch == '"' {
			inString = true
			continue
		}
		if ch == '[' {
			depth++
		} else if ch == ']' {
			depth--
			if depth == 0 {
				end = i + 1
				break
			}
		}
	}
	if end == -1 {
		return nil
	}

	var resumes []hhResumeState
	if err := json.Unmarshal([]byte(unescaped[start:end]), &resumes); err != nil {
		return nil
	}
	return resumes
}

func formatDuration(d time.Duration) string {
	if d < 0 {
		return "сейчас"
	}
	hours := int(d.Hours())
	mins := int(d.Minutes()) % 60
	if hours > 0 {
		return fmt.Sprintf("%d ч %d мин", hours, mins)
	}
	if mins <= 0 {
		return "1 мин"
	}
	return fmt.Sprintf("%d мин", mins)
}
