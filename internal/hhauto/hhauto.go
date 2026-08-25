package hhauto

import (
	"context"
	"encoding/json"
	"strconv"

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

// Raise performs the HeadHunter resume auto-raise action.
func (a *Automator) Raise(ctx context.Context) (*browse.RaiseResult, error) {
	cookies, _ := a.st.GetSetting(ctx, "hh_cookies")
	if cookies == "" {
		return nil, nil
	}

	session := browse.NewHumanSession(browse.SessionConfig{Cookies: cookies})
	return session.RaiseResumes(ctx)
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
		targetPercent = 97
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
	return session.RefreshActivity(ctx, a.st, targetPercent, spreadMinutes, queryList)
}
