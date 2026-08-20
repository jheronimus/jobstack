package headhunter

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
)

// RaiseResult reports the outcome of a resume raise run.
type RaiseResult struct {
	Discovered int
	Actionable int
	Raised     int
	Message    string
}

var (
	resumeBlockRe   = regexp.MustCompile(`(?s)<div[^>]*data-qa="resume"[^>]*>.*?</div>`)
	resumeIDRe      = regexp.MustCompile(`data-qa-id="([^"]+)"`)
	actionableBtnRe = regexp.MustCompile(`data-qa="resume-update-button"|Поднять в поиске`)
)

// RaiseResumes visits /applicant/my_resumes and clicks all actionable raise buttons with human delays.
func (s *HumanSession) RaiseResumes(ctx context.Context) (*RaiseResult, error) {
	if HasBrowserBinary() && s.cfg.Cookies != "" && !s.cfg.FastSleep {
		slog.Info("Chromium binary detected, delegating to headless browser for captcha-safe execution")
		return RaiseResumesBrowser(ctx, s.cfg.Cookies)
	}

	slog.Info("starting HeadHunter resume raise automation via HTTP session")

	if err := s.Warmup(ctx); err != nil {
		slog.Warn("warmup notice", "error", err)
	}

	htmlContent, err := s.Get(ctx, "/applicant/my_resumes", s.baseURL+"/")
	if err != nil {
		return nil, fmt.Errorf("load my_resumes: %w", err)
	}

	if strings.Contains(htmlContent, "data-qa=\"account-login-form\"") || strings.Contains(htmlContent, "action=\"/account/login\"") {
		return nil, fmt.Errorf("headhunter session expired or unauthenticated, please update cookies in settings")
	}

	blocks := resumeBlockRe.FindAllString(htmlContent, -1)
	discovered := len(blocks)
	if discovered == 0 {
		// Fallback: search for any resume IDs
		ids := resumeIDRe.FindAllStringSubmatch(htmlContent, -1)
		discovered = len(ids)
	}

	var actionableIDs []string
	for _, block := range blocks {
		if actionableBtnRe.MatchString(block) {
			if idMatch := resumeIDRe.FindStringSubmatch(block); len(idMatch) > 1 {
				actionableIDs = append(actionableIDs, idMatch[1])
			}
		}
	}

	if len(actionableIDs) == 0 && actionableBtnRe.MatchString(htmlContent) {
		// Fallback to general IDs found on page
		for _, idMatch := range resumeIDRe.FindAllStringSubmatch(htmlContent, -1) {
			if len(idMatch) > 1 {
				actionableIDs = append(actionableIDs, idMatch[1])
			}
		}
	}

	actionable := len(actionableIDs)
	raised := 0

	for _, resumeID := range actionableIDs {
		s.Dwell(1.5, 3.5)
		slog.Info("attempting to raise resume on HeadHunter", "resume_id", resumeID)

		form := url.Values{
			"resume": {resumeID},
		}
		_, err := s.Post(ctx, fmt.Sprintf("/applicant/resumes/touch?resume=%s", resumeID), s.baseURL+"/applicant/my_resumes", form)
		if err != nil {
			slog.Warn("raise request notice", "resume_id", resumeID, "error", err)
			continue
		}
		raised++
		s.Dwell(2.0, 4.5)
	}

	res := &RaiseResult{
		Discovered: discovered,
		Actionable: actionable,
		Raised:     raised,
		Message:    fmt.Sprintf("Обнаружено %d резюме, доступно для поднятия %d, успешно поднято %d.", discovered, actionable, raised),
	}
	slog.Info("HeadHunter resume raise completed", "discovered", discovered, "actionable", actionable, "raised", raised)
	return res, nil
}
