package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/digest"
	tgfetch "jobstack/internal/fetch/telegram"
	"jobstack/internal/filter"
	"jobstack/internal/hh"
	"jobstack/internal/llm"
	"jobstack/internal/rank"
)

// TaskStatusItem represents execution state for a scheduled task row.
type TaskStatusItem struct {
	NeverRan        bool
	IsOverdueOrZero bool
	LastRunAgo      string
	LastResult      string
}

// ReportViewData holds view models for the tabbed WebUI and settings forms.
type ReportViewData struct {
	ActiveTab   string
	CurrentDate string

	// Dashboard Component Status
	AIActive               bool
	AIHealthy              bool
	AIStatusBadgeClass     string
	AIStatusBadgeText      string
	AIStatusMessage        string
	AIModel                string
	AIProviderID           int64
	AIProvider             string
	AIEndpoint             string
	AIAPIKey               string
	TelegramSessionActive  bool
	TelegramSessionPath    string
	TelegramChannelsCount  int
	TelegramFoldersCount   int
	HHCookiesSet           bool
	HHSessionActive        bool
	HHStatusBadgeClass     string
	HHStatusBadgeText      string
	HHStatusMessage        string
	HHRaiseEnabled         bool
	HHRefreshEnabled       bool
	HHRefreshTargetPercent int
	HHCurrentActivity      int
	PendingAdsCount        int
	TotalJobsCount         int
	UnrankedJobsCount      int
	ScheduleTime           string
	NextDigestInHours      int

	// Task Statuses for Расписание
	TaskTelegram   TaskStatusItem
	TaskHeadhunter TaskStatusItem
	TaskWeb        TaskStatusItem
	TaskFilter     TaskStatusItem
	TaskRank       TaskStatusItem
	TaskDigest     TaskStatusItem
	TaskHHRaise    TaskStatusItem
	TaskHHRefresh  TaskStatusItem

	// Company Sites Tab
	CompanySites            []db.CompanySite
	ActiveCompanySitesCount int
	TotalCompanySitesCount  int

	// Digest Tab
	HasDigest        bool
	LastDigestTime   string
	LastDigestAgo    string
	LastDigestStatus string
	TotalDigestJobs  int
	DigestJobs       []digest.DigestItem
	RawDigestText    string

	// Telegram Tab
	TgChannelsRaw string
	TgBotToken    string
	TgChatID      string
	TgAppID       string
	TgAppHash     string

	// HeadHunter Tab
	HHCookies string
	HHQueries string

	// AI Settings Tab
	TargetRoles   string
	TargetDomains string
	MinSalary     string
	WorkMode      string
	ScoringRubric string
	FilterPrompt  string
	RankPrompt    string

	// Legacy fields for backward compatibility
	LastDigestReviewed   int
	LastDigestSelected   int
	TelegramLastFetchAgo string
	TelegramPostsCount   int
	HHQueriesCount       int
	HHLastFetchAgo       string
	HHPostsCount         int
	NormalizedJobsCount  int
	LastSortTime         string
	NextSortTime         string
}

func (s *Server) buildReportData(ctx context.Context, activeTab string) ReportViewData {
	now := time.Now().In(AppLocation)
	russianDate := formatRussianDate(now)

	// Ingestion counts
	pendingAds, _ := s.st.GetPendingRawAds(ctx, 10000)
	pendingCount := len(pendingAds)
	totalJobs, _ := s.st.CountJobs(ctx)
	unrankedJobs, _ := s.st.CountUnrankedJobs(ctx)

	// Last digest
	var (
		lastDigestCreated *time.Time
		lastDigestTime    = "еще не отправлялся"
		lastDigestAgo     = "еще не отправлялся"
		lastDigestStatus  = "delivered"
		hasDigest         = false
		rawDigestText     = ""
	)

	if lastDigest, err := s.st.GetLastDigest(ctx); err == nil && lastDigest != nil {
		hasDigest = true
		lastDigestCreated = &lastDigest.CreatedAt
		lastDigestTime = formatRussianDate(lastDigest.CreatedAt)
		diff := now.Sub(lastDigest.CreatedAt.In(AppLocation))
		if hours := int(diff.Hours()); hours > 0 {
			lastDigestAgo = fmt.Sprintf("%d ч. назад", hours)
		} else if mins := int(diff.Minutes()); mins > 0 {
			lastDigestAgo = fmt.Sprintf("%d мин. назад", mins)
		} else {
			lastDigestAgo = "только что"
		}
		if lastDigest.Status == "delivered" {
			lastDigestStatus = "Доставлен"
		} else if lastDigest.Status == "failed" {
			lastDigestStatus = "Ошибка отправки"
		} else {
			lastDigestStatus = lastDigest.Status
		}
		rawDigestText = lastDigest.DigestText
	}

	// Fetch all schedule task records
	tasksMap, _ := s.st.GetAllScheduleTasks(ctx)
	schedDigest := tasksMap["digest"]

	// Ranked jobs for Digest view
	var (
		totalDigestJobs int
		digestItems     []digest.DigestItem
	)
	if hasDigest {
		if strings.Contains(rawDigestText, "Нет подходящих вакансий") {
			totalDigestJobs = 0
		} else {
			count := digest.CountJobsInDigest(rawDigestText)
			if count > 0 {
				totalDigestJobs = count
			} else if schedDigest.LastCount > 0 {
				totalDigestJobs = schedDigest.LastCount
			} else {
				// Fallback if digest text doesn't use standard template markup
				rankedJobs, _ := s.st.GetRankedJobs(ctx, 100)
				totalDigestJobs = len(rankedJobs)
			}
			if totalDigestJobs > 0 {
				rankedJobs, _ := s.st.GetRankedJobs(ctx, totalDigestJobs)
				scored := digest.JobsToScoredJobs(rankedJobs)
				digestVM := digest.BuildViewModel(scored)
				digestItems = digestVM.Items
			}
		}
	} else {
		// Fallback if no digest was ever generated yet: preview top ranked vacancies
		rankedJobs, _ := s.st.GetRankedJobs(ctx, 100)
		scored := digest.JobsToScoredJobs(rankedJobs)
		digestVM := digest.BuildViewModel(scored)
		digestItems = digestVM.Items
		totalDigestJobs = len(digestVM.Items)
	}

	// Telegram status
	dbTGChannels, _ := s.st.CountDistinctTelegramChannels(ctx)
	dbTGFolders, _ := s.st.CountDistinctTelegramFolders(ctx)
	tgChannelsCount := dbTGChannels
	tgFoldersCount := dbTGFolders
	tgChannelsRaw, _ := s.st.GetSetting(ctx, "telegram_channels")
	if tgChannelsCount == 0 && tgChannelsRaw != "" {
		var chList []any
		if err := json.Unmarshal([]byte(tgChannelsRaw), &chList); err == nil && len(chList) > 0 {
			tgChannelsCount = len(chList)
		}
	}
	if tgChannelsCount == 0 {
		tgChannelsCount = 14
	}

	tgStatus := tgfetch.CheckSessionStatus(s.cfg.ConfigDir)

	// HeadHunter status
	hhCookies, _ := s.st.GetSetting(ctx, "hh_cookies")
	hhQueries, _ := s.st.GetSetting(ctx, "hh_queries")
	hhRaiseEnabled, _ := s.st.GetSetting(ctx, "hh_raise_enabled")
	hhRefreshEnabled, _ := s.st.GetSetting(ctx, "hh_refresh_enabled")
	hhRefreshTargetPercentStr, _ := s.st.GetSetting(ctx, "hh_refresh_target_percent")
	hhRefreshTargetPercent, _ := strconv.Atoi(hhRefreshTargetPercentStr)
	if hhRefreshTargetPercent <= 0 {
		hhRefreshTargetPercent = 90
	}

	automator := hh.New(s.st)
	hhCheckCtx, cancelHHCheck := context.WithTimeout(ctx, 3*time.Second)
	hhStatus := automator.CheckSessionStatus(hhCheckCtx)
	cancelHHCheck()

	hhBadgeClass := "warn"
	hhBadgeText := "Без куки"
	if hhStatus.HasCookies {
		if hhStatus.IsAuthorized {
			hhBadgeClass = "ok"
			hhBadgeText = "ОК"
		} else {
			hhBadgeClass = "error"
			hhBadgeText = "Требует вход"
		}
	}

	// AI Provider
	providers, _ := s.st.GetActiveProviders(ctx)
	var providerID int64
	providerName := "OpenCode Go"
	modelName := "hy3"
	endpoint := "https://opencode.ai/zen/go/v1"
	apiKey := ""
	aiActive := false
	var aiHealth llm.HealthStatus

	if len(providers) > 0 {
		providerID = providers[0].ID
		providerName = providers[0].Name
		modelName = providers[0].Model
		endpoint = providers[0].Endpoint
		apiKey = providers[0].APIKey
		aiActive = providers[0].IsActive

		aiCtx, cancelAI := context.WithTimeout(ctx, 3*time.Second)
		aiHealth = llm.CheckHealth(aiCtx, providers[0])
		cancelAI()
	} else {
		aiHealth = llm.HealthStatus{
			IsConfigured: false,
			IsHealthy:    false,
			Message:      "AI провайдер не настроен",
		}
	}

	aiBadgeClass := "warn"
	aiBadgeText := "Не настроен"
	if aiHealth.IsConfigured {
		if aiHealth.IsHealthy {
			aiBadgeClass = "ok"
			aiBadgeText = "ОК"
		} else {
			aiBadgeClass = "error"
			aiBadgeText = "Недоступна"
		}
	}

	// Settings
	tgAppID, _ := s.st.GetSetting(ctx, "tg_api_id")
	tgAppHash, _ := s.st.GetSetting(ctx, "tg_api_hash")
	tgBotToken, _ := s.st.GetSetting(ctx, "telegram_token")
	tgChatID, _ := s.st.GetSetting(ctx, "telegram_chat_id")
	schedule, _ := s.st.GetSetting(ctx, "schedule")
	if schedule == "" {
		schedule = "11:00"
	}
	targetRoles, _ := s.st.GetSetting(ctx, "target_roles")
	targetDomains, _ := s.st.GetSetting(ctx, "target_domains")
	minSalary, _ := s.st.GetSetting(ctx, "min_salary")
	workMode, _ := s.st.GetSetting(ctx, "work_mode")
	scoringRubric, _ := s.st.GetSetting(ctx, "scoring_rubric")
	filterPrompt, _ := s.st.GetSetting(ctx, "filter_prompt")
	if filterPrompt == "" {
		filterPrompt = filter.DefaultFilterPrompt
	}
	rankPrompt, _ := s.st.GetSetting(ctx, "rank_prompt")
	if rankPrompt == "" {
		rankPrompt = rank.DefaultRankPrompt
	}

	nextHours := calculateHoursUntil(now, schedule)

	tgCount, _ := s.st.CountAdsBySourceSince(ctx, "telegram", lastDigestCreated)
	hhCount, _ := s.st.CountAdsBySourceSince(ctx, "headhunter", lastDigestCreated)
	webCount, _ := s.st.CountAdsBySourceSince(ctx, "web", lastDigestCreated)
	jobsCount, _ := s.st.CountJobsSince(ctx, lastDigestCreated)

	// Company career sites
	companySites, _ := s.st.ListCompanySites(ctx)
	activeSitesCount := 0
	for _, cs := range companySites {
		if cs.IsEnabled {
			activeSitesCount++
		}
	}

	schedTG := tasksMap["fetch_telegram"]
	schedHH := tasksMap["fetch_headhunter"]
	schedWeb := tasksMap["fetch_web"]
	schedFilter := tasksMap["filter"]
	schedRank := tasksMap["rank"]
	schedHHRaise := tasksMap["hh_raise"]
	schedHHRefresh := tasksMap["hh_refresh"]

	// HH Current Activity
	hhLastActivityStr, _ := s.st.GetSetting(ctx, "hh_last_activity_percent")
	hhCurrentActivity, _ := strconv.Atoi(hhLastActivityStr)
	if hhCurrentActivity == 0 && schedHHRefresh.LastCount > 0 {
		hhCurrentActivity = schedHHRefresh.LastCount
	}

	lastRankedAt, rankedCount, _ := s.st.GetLastRankedInfo(ctx)

	taskTG := buildTaskStatus(schedTG, nil, fmt.Sprintf("+%d постов", tgCount), 75*time.Minute, now)
	taskHH := buildTaskStatus(schedHH, nil, fmt.Sprintf("+%d вакансий", hhCount), 75*time.Minute, now)
	taskWeb := buildTaskStatus(schedWeb, nil, fmt.Sprintf("+%d вакансий", webCount), 75*time.Minute, now)
	taskFilter := buildTaskStatus(schedFilter, nil, fmt.Sprintf("сохранено %d вакансий", jobsCount), 10*time.Minute, now)
	taskRank := buildTaskStatus(schedRank, lastRankedAt, fmt.Sprintf("оценено %d вакансий", rankedCount), 26*time.Hour, now)
	var lastDigestCreatedPtr *time.Time
	if lastDigestCreated != nil {
		lastDigestCreatedPtr = lastDigestCreated
	}
	taskDigest := buildTaskStatus(schedDigest, lastDigestCreatedPtr, fmt.Sprintf("отправлено %d вакансий", totalDigestJobs), 26*time.Hour, now)
	taskHHRaise := buildTaskStatus(schedHHRaise, nil, "поднято резюме", 5*time.Hour, now)
	taskHHRefresh := buildTaskStatus(schedHHRefresh, nil, fmt.Sprintf("активность %d%%", hhCurrentActivity), 7*time.Hour, now)

	return ReportViewData{
		ActiveTab:              activeTab,
		CurrentDate:            russianDate,
		AIActive:               aiActive,
		AIHealthy:              aiHealth.IsHealthy,
		AIStatusBadgeClass:     aiBadgeClass,
		AIStatusBadgeText:      aiBadgeText,
		AIStatusMessage:        aiHealth.Message,
		AIModel:                modelName,
		AIProviderID:           providerID,
		AIProvider:             providerName,
		AIEndpoint:             endpoint,
		AIAPIKey:               apiKey,
		TelegramSessionActive:  tgStatus.IsAuthorized,
		TelegramSessionPath:    tgStatus.SessionPath,
		TelegramChannelsCount:  tgChannelsCount,
		TelegramFoldersCount:   tgFoldersCount,
		HHCookiesSet:           hhStatus.HasCookies,
		HHSessionActive:        hhStatus.IsAuthorized,
		HHStatusBadgeClass:     hhBadgeClass,
		HHStatusBadgeText:      hhBadgeText,
		HHStatusMessage:        hhStatus.Message,
		HHRaiseEnabled:         hhRaiseEnabled == "true" || hhRaiseEnabled == "1" || hhRaiseEnabled == "",
		HHRefreshEnabled:       hhRefreshEnabled == "true" || hhRefreshEnabled == "1",
		HHRefreshTargetPercent: hhRefreshTargetPercent,
		HHCurrentActivity:      hhCurrentActivity,
		PendingAdsCount:        pendingCount,
		TotalJobsCount:         totalJobs,
		UnrankedJobsCount:      unrankedJobs,
		ScheduleTime:           schedule,
		NextDigestInHours:      nextHours,

		TaskTelegram:   taskTG,
		TaskHeadhunter: taskHH,
		TaskWeb:        taskWeb,
		TaskFilter:     taskFilter,
		TaskRank:       taskRank,
		TaskDigest:     taskDigest,
		TaskHHRaise:    taskHHRaise,
		TaskHHRefresh:  taskHHRefresh,

		CompanySites:            companySites,
		ActiveCompanySitesCount: activeSitesCount,
		TotalCompanySitesCount:  len(companySites),

		HasDigest:        hasDigest || totalDigestJobs > 0,
		LastDigestTime:   lastDigestTime,
		LastDigestAgo:    lastDigestAgo,
		LastDigestStatus: lastDigestStatus,
		TotalDigestJobs:  totalDigestJobs,
		DigestJobs:       digestItems,
		RawDigestText:    rawDigestText,

		TgChannelsRaw: tgChannelsRaw,
		TgBotToken:    tgBotToken,
		TgChatID:      tgChatID,
		TgAppID:       tgAppID,
		TgAppHash:     tgAppHash,

		HHCookies: hhCookies,
		HHQueries: hhQueries,

		TargetRoles:   targetRoles,
		TargetDomains: targetDomains,
		MinSalary:     minSalary,
		WorkMode:      workMode,
		ScoringRubric: scoringRubric,
		FilterPrompt:  filterPrompt,
		RankPrompt:    rankPrompt,

		// Legacy compat
		LastDigestReviewed:   totalJobs,
		LastDigestSelected:   totalDigestJobs,
		TelegramLastFetchAgo: "недавно",
		TelegramPostsCount:   tgCount,
		HHQueriesCount:       5,
		HHLastFetchAgo:       "недавно",
		HHPostsCount:         hhCount,
		NormalizedJobsCount:  jobsCount,
		LastSortTime:         "недавно",
		NextSortTime:         "30 минут",
	}
}

func calculateHoursUntil(now time.Time, scheduleHHMM string) int {
	parts := strings.Split(scheduleHHMM, ":")
	if len(parts) != 2 {
		return 4
	}
	targetHour, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
	targetMin, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err1 != nil || err2 != nil {
		return 4
	}

	nowLocal := now.In(AppLocation)
	target := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), targetHour, targetMin, 0, 0, AppLocation)
	if !target.After(nowLocal) {
		target = target.Add(24 * time.Hour)
	}

	diff := target.Sub(nowLocal)
	hours := int(diff.Hours())
	if hours <= 0 {
		hours = 1
	}
	return hours
}

func formatRussianDate(t time.Time) string {
	tLocal := t.In(AppLocation)
	weekdays := map[time.Weekday]string{
		time.Sunday:    "воскресенье",
		time.Monday:    "понедельник",
		time.Tuesday:   "вторник",
		time.Wednesday: "среда",
		time.Thursday:  "четверг",
		time.Friday:    "пятница",
		time.Saturday:  "суббота",
	}
	months := map[time.Month]string{
		time.January:   "января",
		time.February:  "февраля",
		time.March:     "марта",
		time.April:     "апреля",
		time.May:       "мая",
		time.June:      "июня",
		time.July:      "июля",
		time.August:    "августа",
		time.September: "сентября",
		time.October:   "октября",
		time.November:  "ноября",
		time.December:  "декабря",
	}
	return fmt.Sprintf("%s, %d %s", weekdays[tLocal.Weekday()], tLocal.Day(), months[tLocal.Month()])
}

func buildTaskStatus(
	sched db.ScheduleItem,
	fallbackTime *time.Time,
	fallbackResult string,
	maxInterval time.Duration,
	now time.Time,
) TaskStatusItem {
	var (
		lastRun *time.Time
		result  string
		status  string
	)

	if sched.LastRunAt != nil {
		lastRun = sched.LastRunAt
		result = sched.LastResult
		status = sched.LastStatus
	}

	// If fallbackTime is provided and more recent than sched.LastRunAt, prefer fallbackTime
	if fallbackTime != nil && (lastRun == nil || fallbackTime.After(*lastRun)) {
		lastRun = fallbackTime
		result = fallbackResult
		status = "success"
	}

	if lastRun == nil {
		return TaskStatusItem{
			NeverRan:        true,
			IsOverdueOrZero: true,
			LastRunAgo:      "еще не запускался",
			LastResult:      "",
		}
	}

	diff := now.Sub(lastRun.In(AppLocation))
	var ago string
	if hours := int(diff.Hours()); hours > 0 {
		if days := hours / 24; days > 0 {
			ago = fmt.Sprintf("%d дн. назад", days)
		} else {
			ago = fmt.Sprintf("%d ч. назад", hours)
		}
	} else if mins := int(diff.Minutes()); mins > 0 {
		ago = fmt.Sprintf("%d мин. назад", mins)
	} else {
		ago = "только что"
	}

	if result == "" {
		result = fallbackResult
	}

	isOverdue := maxInterval > 0 && diff > maxInterval
	isFailed := status == "error" || status == "failed"

	return TaskStatusItem{
		NeverRan:        false,
		IsOverdueOrZero: isOverdue || isFailed,
		LastRunAgo:      ago,
		LastResult:      result,
	}
}
