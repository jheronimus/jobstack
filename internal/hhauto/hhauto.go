package hhauto

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"jobstack/internal/browse"
	"jobstack/internal/db"
)

// Automator coordinates HeadHunter resume raising and activity refresh,
// resolving the operator's cookies and automation preferences from settings.
// It is the single module behind both the scheduler and the WebUI on-demand
// triggers, so automation behavior cannot diverge.
type Automator struct {
	st *db.Store
}

// New creates an Automator.
func New(st *db.Store) *Automator {
	return &Automator{st: st}
}

// SessionStatus reports the state of HeadHunter authorization and cookies.
type SessionStatus struct {
	HasCookies   bool
	IsAuthorized bool
	Message      string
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
		Cookies:   cookies,
		FastSleep: true,
	})

	authorized, msg, err := session.CheckAuth(ctx)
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

// Raise performs the HeadHunter resume auto-raise action.
func (a *Automator) Raise(ctx context.Context) (*browse.RaiseResult, error) {
	cookies, _ := a.st.GetSetting(ctx, "hh_cookies")
	if cookies == "" {
		return nil, nil
	}

	session := browse.NewHumanSession(browse.SessionConfig{Cookies: cookies})
	res, err := session.RaiseResumes(ctx)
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

// Refresh performs the HeadHunter candidate activity refresh simulation.
func (a *Automator) Refresh(ctx context.Context, spreadMinutes int) (*browse.RefreshResult, error) {
	cookies, _ := a.st.GetSetting(ctx, "hh_cookies")
	if cookies == "" {
		return nil, nil
	}

	targetPercentStr, _ := a.st.GetSetting(ctx, "hh_refresh_target_percent")
	targetPercent, _ := strconv.Atoi(targetPercentStr)
	if targetPercent <= 0 {
		targetPercent = 90
	}

	if spreadMinutes <= 0 {
		spreadMinutes = 15
	}

	queries, _ := a.st.GetSetting(ctx, "hh_queries")
	var queryList []string
	if queries != "" {
		_ = json.Unmarshal([]byte(queries), &queryList)
	}
	if len(queryList) == 0 {
		queryList = []string{"product manager", "маркетинг", "директор"}
	}

	session := browse.NewHumanSession(browse.SessionConfig{Cookies: cookies})
	res, err := session.RefreshActivity(ctx, a.st, targetPercent, spreadMinutes, queryList)
	now := time.Now().UTC()
	if err != nil {
		_ = a.st.RecordTaskRun(ctx, "hh_refresh", now, "error", err.Error(), 0)
		return nil, err
	}
	if res != nil {
		_ = a.st.SetSetting(ctx, "hh_last_activity_percent", strconv.Itoa(res.FinalPercent))
		status := "success"
		if res.FinalPercent == 0 {
			status = "warning"
		}
		msg := fmt.Sprintf("активность %d%% (было %d%%)", res.FinalPercent, res.InitialPercent)
		_ = a.st.RecordTaskRun(ctx, "hh_refresh", now, status, msg, res.FinalPercent)
	}
	return res, nil
}

// GetActivity returns the current applicant activity score from HeadHunter.
func (a *Automator) GetActivity(ctx context.Context) (int, error) {
	cookies, _ := a.st.GetSetting(ctx, "hh_cookies")
	if cookies == "" {
		return 0, nil
	}

	session := browse.NewHumanSession(browse.SessionConfig{Cookies: cookies})
	pct, err := session.GetActivity(ctx)
	if err != nil {
		return 0, err
	}
	if pct > 0 {
		_ = a.st.SetSetting(ctx, "hh_last_activity_percent", strconv.Itoa(pct))
	}
	return pct, nil
}
