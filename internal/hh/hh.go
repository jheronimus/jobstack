package hh

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"time"

	"jobstack/internal/browse"
	"jobstack/internal/db"
)

var (
	resumeBlockRe   = regexp.MustCompile(`(?s)<div[^>]*data-qa="resume"[^>]*>.*?</div>`)
	resumeIDRe      = regexp.MustCompile(`data-qa-id="([^"]+)"`)
	actionableBtnRe = regexp.MustCompile(`data-qa="resume-update-button"|Поднять в поиске`)
)

// SessionStatus reports the state of HeadHunter authorization and cookies.
type SessionStatus struct {
	HasCookies   bool
	IsAuthorized bool
	Message      string
}

// RaiseResult reports the outcome of a resume raise run.
type RaiseResult struct {
	Discovered int
	Actionable int
	Raised     int
	Message    string
}

// Automator coordinates HeadHunter resume raising,
// resolving the operator's cookies and automation preferences from settings.
type Automator struct {
	st      *db.Store
	baseURL string
}

// New creates an Automator.
func New(st *db.Store) *Automator {
	return &Automator{st: st}
}

// NewWithBaseURL creates an Automator with a custom base URL (useful for testing).
func NewWithBaseURL(st *db.Store, baseURL string) *Automator {
	return &Automator{st: st, baseURL: baseURL}
}

// CheckSessionStatus verifies whether the configured HeadHunter cookies are valid.
func (a *Automator) CheckSessionStatus(ctx context.Context) SessionStatus {
	cookies, _ := a.st.GetSetting(ctx, "hh_cookies")
	cookies = strings.TrimSpace(cookies)
	if cookies == "" {
		return SessionStatus{
			HasCookies:   false,
			IsAuthorized: false,
			Message:      "Куки HeadHunter не настроены. Укажите куки в настройках.",
		}
	}

	session := browse.NewHumanSession(browse.SessionConfig{
		BaseURL:   a.baseURL,
		Cookies:   cookies,
		FastSleep: true,
	})

	authorized, msg, err := a.checkAuth(ctx, session)
	if err != nil {
		return SessionStatus{
			HasCookies:   true,
			IsAuthorized: false,
			Message:      msg,
		}
	}

	return SessionStatus{
		HasCookies:   true,
		IsAuthorized: authorized,
		Message:      msg,
	}
}

func (a *Automator) checkAuth(ctx context.Context, session *browse.HumanSession) (bool, string, error) {
	htmlContent, err := session.Get(ctx, "/applicant/my_resumes", "")
	if err != nil {
		return false, fmt.Sprintf("Ошибка подключения к HeadHunter: %v", err), err
	}

	if strings.Contains(htmlContent, "data-qa=\"account-login-form\"") ||
		strings.Contains(htmlContent, "action=\"/account/login\"") ||
		strings.Contains(htmlContent, "data-qa=\"account-captcha-form\"") {
		return false, "Сессия истекла или не авторизована, обновите куки", nil
	}

	return true, "Сессия HeadHunter активна и авторизована", nil
}

// Raise performs the HeadHunter resume auto-raise action.
func (a *Automator) Raise(ctx context.Context) (*RaiseResult, error) {
	cookies, _ := a.st.GetSetting(ctx, "hh_cookies")
	if strings.TrimSpace(cookies) == "" {
		return nil, nil
	}

	session := browse.NewHumanSession(browse.SessionConfig{
		BaseURL: a.baseURL,
		Cookies: cookies,
	})

	res, err := a.raiseResumes(ctx, session)
	now := time.Now().UTC()
	if err != nil {
		_ = a.st.RecordTaskRun(ctx, "hh_raise", now, "error", err.Error(), 0)
		return nil, err
	}
	if res != nil {
		status := "success"
		if res.Raised == 0 {
			status = "warning"
		}
		msg := fmt.Sprintf("поднято %d резюме", res.Raised)
		if res.Raised == 0 && res.Actionable == 0 {
			msg = "все резюме подняты"
		}
		_ = a.st.RecordTaskRun(ctx, "hh_raise", now, status, msg, res.Raised)
	}
	return res, nil
}

func (a *Automator) raiseResumes(ctx context.Context, s *browse.HumanSession) (*RaiseResult, error) {
	slog.Info("starting HeadHunter resume raise automation via HTTP session")

	if err := s.Warmup(ctx); err != nil {
		slog.Warn("warmup notice", "error", err)
	}

	htmlContent, err := s.Get(ctx, "/applicant/my_resumes", "")
	if err != nil {
		return nil, fmt.Errorf("load my_resumes: %w", err)
	}

	if strings.Contains(htmlContent, "data-qa=\"account-login-form\"") || strings.Contains(htmlContent, "action=\"/account/login\"") {
		return nil, fmt.Errorf("headhunter session expired or unauthenticated, please update cookies in settings")
	}

	blocks := resumeBlockRe.FindAllString(htmlContent, -1)
	discovered := len(blocks)
	if discovered == 0 {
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
		_, err := s.Post(ctx, fmt.Sprintf("/applicant/resumes/touch?resume=%s", resumeID), "/applicant/my_resumes", form)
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
