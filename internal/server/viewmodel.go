package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"jobstack/internal/cron"
	"jobstack/internal/db"
	"jobstack/internal/digest"
	"jobstack/internal/hh"
	"jobstack/internal/llm"
	"jobstack/internal/rank"
	"jobstack/internal/tg"
)

// TaskStatusItem represents execution state for a scheduled task row.
type TaskStatusItem struct {
	NeverRan        bool
	IsOverdueOrZero bool
	BadgeClass      string
	LastRunAgo      string
	LastResult      string
	IsRunning       bool
}

// ReportViewData holds view models for the tabbed WebUI and settings forms.
type ReportViewData struct {
	ActiveTab   string
	CurrentDate string

	// Dashboard Component Status
	AIActive                bool
	AIHealthy               bool
	AIStatusBadgeClass      string
	AIStatusBadgeText       string
	AIStatusMessage         string
	AIModel                 string
	TelegramProxyActive     bool
	TelegramProxyBadgeClass string
	TelegramProxyBadgeText  string
	TelegramProxyMessage    string
	TelegramSessionActive   bool
	TelegramSessionPath     string
	TelegramChannelsCount   int
	TelegramFoldersCount    int
	HHCookiesSet            bool
	HHSessionActive         bool
	HHStatusBadgeClass      string
	HHStatusBadgeText       string
	HHStatusMessage         string
	HHRaiseEnabled          bool
	PendingAdsCount         int
	TotalJobsCount          int
	UnrankedJobsCount       int
	ScheduleTime            string
	NextDigestInHours       int

	// Task Statuses for Расписание
	TaskTelegram   TaskStatusItem
	TaskHeadhunter TaskStatusItem
	TaskFilter     TaskStatusItem
	TaskRank       TaskStatusItem
	TaskDigest     TaskStatusItem
	TaskHHRaise    TaskStatusItem

	// Digest Tab
	HasDigest                  bool
	LastDigestTime             string
	LastDigestAgo              string
	LastDigestStatus           string
	LastDigestStatusBadgeClass string
	TotalDigestJobs            int
	DigestJobs                 []digest.DigestItem
	RawDigestText              string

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
	AILookFor      string
	AIAvoid        string
	AIMinScore     string
	AISystemPrompt string
	Endpoint       string
	System1Model   string
	System2Model   string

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
		lastDigestCreated          *time.Time
		lastDigestTime             = "еще не отправлялся"
		lastDigestAgo              = "еще не отправлялся"
		lastDigestStatus           = "delivered"
		lastDigestStatusBadgeClass = "ok"
		hasDigest                  = false
		rawDigestText              = ""
		lastDigestJobsCount        = 0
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
		rawDigestText = lastDigest.DigestText
		lastDigestJobsCount = strings.Count(rawDigestText, "<b><a href=\"")

		switch lastDigest.Status {
		case "delivered":
			lastDigestStatus = "Доставлен"
			lastDigestStatusBadgeClass = "ok"
		case "failed":
			lastDigestStatus = "Ошибка отправки"
			lastDigestStatusBadgeClass = "error"
		case "pending_delivery":
			lastDigestStatus = "Ожидает отправки"
			lastDigestStatusBadgeClass = "warn"
		default:
			lastDigestStatus = lastDigest.Status
			lastDigestStatusBadgeClass = "warn"
		}
	}

	// Ranked jobs for Digest view
	rankedJobs, _ := s.st.GetRankedJobs(ctx, 100)
	digestVM := digest.BuildViewModel(rankedJobs)

	totalDigestJobs := lastDigestJobsCount
	if !hasDigest || totalDigestJobs == 0 {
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

	sessionPath := tg.FindSession(s.cfg.ConfigDir)
	tgSessionActive := false
	if sessionPath != "" {
		client := &tg.Client{SessionPath: sessionPath}
		tgSessionActive = client.Auth(ctx) == nil
	}

	// HeadHunter status
	hhCookies, _ := s.st.GetSetting(ctx, "hh_cookies")
	hhQueries, _ := s.st.GetSetting(ctx, "hh_queries")
	hhRaiseEnabled, _ := s.st.GetSetting(ctx, "hh_raise_enabled")

	hhCookiesSet := strings.TrimSpace(hhCookies) != ""
	hhSessionActive := false
	hhBadgeClass := "warn"
	hhBadgeText := "Без куки"
	hhStatusMessage := "Куки HeadHunter не настроены"

	if hhCookiesSet {
		hhCheckCtx, cancelHHCheck := context.WithTimeout(ctx, 3*time.Second)
		if err := hh.New(hhCookies).Auth(hhCheckCtx); err == nil {
			hhSessionActive = true
			hhBadgeClass = "ok"
			hhBadgeText = "ОК"
			hhStatusMessage = "Сессия активна"
		} else {
			hhBadgeClass = "error"
			hhBadgeText = "Требует вход"
			hhStatusMessage = err.Error()
		}
		cancelHHCheck()
	}

	// AI LLM Router / Server & Provider info
	llmCfg := llm.GetConfig(ctx, s.st)
	aiCtx, cancelAI := context.WithTimeout(ctx, 10*time.Second)
	aiHealth := llm.CheckHealth(aiCtx, llmCfg.Endpoint, llmCfg.System1Model, llmCfg.System2Model)
	cancelAI()

	aiBadgeClass := "error"
	aiBadgeText := "Недоступен"
	if aiHealth.IsHealthy {
		aiBadgeClass = "ok"
		aiBadgeText = "ОК"
	}

	modelName := fmt.Sprintf("%s + %s", llmCfg.System1Model, llmCfg.System2Model)

	// Telegram Proxy / Bot API health
	tgProxyClient := tg.New("", 0)
	tgProxyHealth, _ := tgProxyClient.CheckHealth(ctx)
	tgProxyBadgeClass := "error"
	tgProxyBadgeText := "Недоступен"
	if tgProxyHealth.IsHealthy {
		tgProxyBadgeClass = "ok"
		tgProxyBadgeText = "ОК"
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
	aiLookFor, _ := s.st.GetSetting(ctx, "ai_look_for")
	if aiLookFor == "" {
		aiLookFor = "Product Management, Marketing, Content, Growth, Tech/Digital roles"
	}
	aiAvoid, _ := s.st.GetSetting(ctx, "ai_avoid")
	if aiAvoid == "" {
		aiAvoid = "Software Engineering, DevOps, MLM, crypto scams, cold outreach sales"
	}
	aiMinScore, _ := s.st.GetSetting(ctx, "ai_min_score")
	if aiMinScore == "" {
		aiMinScore = "70"
	}
	aiSystemPrompt, _ := s.st.GetSetting(ctx, "ai_system_prompt")
	if strings.TrimSpace(aiSystemPrompt) == "" {
		aiSystemPrompt = rank.DefaultAISystemPrompt
	}

	nextHours := calculateHoursUntil(now, schedule)

	tgCount, _ := s.st.CountAdsBySourceSince(ctx, "telegram", lastDigestCreated)
	hhCount, _ := s.st.CountAdsBySourceSince(ctx, "headhunter", lastDigestCreated)
	jobsCount, _ := s.st.CountJobsSince(ctx, lastDigestCreated)

	taskTG := s.getTaskStatus(ctx, cron.TaskFetchTelegram, now)
	taskHH := s.getTaskStatus(ctx, cron.TaskFetchHeadHunter, now)
	taskFilter := s.getTaskStatus(ctx, cron.TaskFilter, now)
	taskRank := s.getTaskStatus(ctx, cron.TaskRank, now)
	taskDigest := s.getTaskStatus(ctx, cron.TaskDigest, now)
	taskHHRaise := s.getTaskStatus(ctx, cron.TaskHHRaise, now)

	return ReportViewData{
		ActiveTab:               activeTab,
		CurrentDate:             russianDate,
		AIActive:                aiHealth.IsHealthy,
		AIHealthy:               aiHealth.IsHealthy,
		AIStatusBadgeClass:      aiBadgeClass,
		AIStatusBadgeText:       aiBadgeText,
		AIStatusMessage:         aiHealth.Message,
		AIModel:                 modelName,
		TelegramProxyActive:     tgProxyHealth.IsHealthy,
		TelegramProxyBadgeClass: tgProxyBadgeClass,
		TelegramProxyBadgeText:  tgProxyBadgeText,
		TelegramProxyMessage:    tgProxyHealth.Message,
		TelegramSessionActive:   tgSessionActive,
		TelegramSessionPath:     sessionPath,
		TelegramChannelsCount:   tgChannelsCount,
		TelegramFoldersCount:    tgFoldersCount,
		HHCookiesSet:            hhCookiesSet,
		HHSessionActive:         hhSessionActive,
		HHStatusBadgeClass:      hhBadgeClass,
		HHStatusBadgeText:       hhBadgeText,
		HHStatusMessage:         hhStatusMessage,
		HHRaiseEnabled:          hhRaiseEnabled == "true" || hhRaiseEnabled == "1" || hhRaiseEnabled == "",
		PendingAdsCount:         pendingCount,
		TotalJobsCount:          totalJobs,
		UnrankedJobsCount:       unrankedJobs,
		ScheduleTime:            schedule,
		NextDigestInHours:       nextHours,

		TaskTelegram:   taskTG,
		TaskHeadhunter: taskHH,
		TaskFilter:     taskFilter,
		TaskRank:       taskRank,
		TaskDigest:     taskDigest,
		TaskHHRaise:    taskHHRaise,

		HasDigest:                  hasDigest || totalDigestJobs > 0,
		LastDigestTime:             lastDigestTime,
		LastDigestAgo:              lastDigestAgo,
		LastDigestStatus:           lastDigestStatus,
		LastDigestStatusBadgeClass: lastDigestStatusBadgeClass,
		TotalDigestJobs:            totalDigestJobs,
		DigestJobs:                 digestVM.Items,
		RawDigestText:              rawDigestText,

		TgChannelsRaw: tgChannelsRaw,
		TgBotToken:    tgBotToken,
		TgChatID:      tgChatID,
		TgAppID:       tgAppID,
		TgAppHash:     tgAppHash,

		HHCookies: hhCookies,
		HHQueries: hhQueries,

		AILookFor:      aiLookFor,
		AIAvoid:        aiAvoid,
		AIMinScore:     aiMinScore,
		AISystemPrompt: aiSystemPrompt,
		Endpoint:       llmCfg.Endpoint,
		System1Model:   llmCfg.System1Model,
		System2Model:   llmCfg.System2Model,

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

func (s *Server) getTaskStatus(ctx context.Context, taskName string, now time.Time) TaskStatusItem {
	if s.disp != nil && s.disp.IsRunning(taskName) {
		return TaskStatusItem{
			IsRunning:  true,
			BadgeClass: "checking",
		}
	}

	var sched db.ScheduleItem
	if sItem, err := s.st.GetScheduleTask(ctx, taskName); err == nil && sItem != nil {
		sched = *sItem
	}

	var lastDigestCreated *time.Time
	var totalDigestJobs int
	var lastDigestStatus string
	if lastDigest, err := s.st.GetLastDigest(ctx); err == nil && lastDigest != nil {
		lastDigestCreated = &lastDigest.CreatedAt
		totalDigestJobs = strings.Count(lastDigest.DigestText, "<b><a href=\"")
		lastDigestStatus = lastDigest.Status
	}

	switch taskName {
	case cron.TaskFetchTelegram:
		tgCount, _ := s.st.CountAdsBySourceSince(ctx, "telegram", lastDigestCreated)
		return buildTaskStatus(sched, nil, fmt.Sprintf("+%d постов", tgCount), "", 75*time.Minute, now)

	case cron.TaskFetchHeadHunter:
		hhCount, _ := s.st.CountAdsBySourceSince(ctx, "headhunter", lastDigestCreated)
		return buildTaskStatus(sched, nil, fmt.Sprintf("+%d вакансий", hhCount), "", 75*time.Minute, now)

	case cron.TaskFilter:
		jobsCount, _ := s.st.CountJobsSince(ctx, lastDigestCreated)
		return buildTaskStatus(sched, nil, fmt.Sprintf("сохранено %d вакансий", jobsCount), "", 10*time.Minute, now)

	case cron.TaskRank:
		lastRankedAt, rankedCount, _ := s.st.GetLastRankedInfo(ctx)
		return buildTaskStatus(sched, lastRankedAt, fmt.Sprintf("оценено %d вакансий", rankedCount), "success", 26*time.Hour, now)

	case cron.TaskDigest:
		var lastDigestCreatedPtr *time.Time
		var digestFallbackResult string
		var digestFallbackStatus string
		if lastDigestCreated != nil {
			lastDigestCreatedPtr = lastDigestCreated
			switch lastDigestStatus {
			case "delivered":
				digestFallbackStatus = "success"
				digestFallbackResult = fmt.Sprintf("отправлено %d вакансий", totalDigestJobs)
			case "pending_delivery":
				digestFallbackStatus = "warning"
				digestFallbackResult = fmt.Sprintf("ожидает отправки (%d вакансий)", totalDigestJobs)
			case "failed":
				digestFallbackStatus = "error"
				digestFallbackResult = fmt.Sprintf("ошибка отправки (%d вакансий)", totalDigestJobs)
			default:
				digestFallbackStatus = "warning"
				digestFallbackResult = fmt.Sprintf("статус: %s (%d вакансий)", lastDigestStatus, totalDigestJobs)
			}
		}
		return buildTaskStatus(sched, lastDigestCreatedPtr, digestFallbackResult, digestFallbackStatus, 26*time.Hour, now)

	case cron.TaskHHRaise:
		return buildTaskStatus(sched, nil, "поднято резюме", "", 5*time.Hour, now)

	default:
		return buildTaskStatus(sched, nil, "", "", 0, now)
	}
}

func buildTaskStatus(
	sched db.ScheduleItem,
	fallbackTime *time.Time,
	fallbackResult string,
	fallbackStatus string,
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
		if fallbackStatus != "" {
			status = fallbackStatus
		} else {
			status = "success"
		}
	}

	if lastRun == nil {
		return TaskStatusItem{
			NeverRan:        true,
			IsOverdueOrZero: true,
			BadgeClass:      "error",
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
	isWarning := status == "warning" || status == "warn"

	badgeClass := "ok"
	if isFailed || isOverdue {
		badgeClass = "error"
	} else if isWarning {
		badgeClass = "warn"
	}

	return TaskStatusItem{
		NeverRan:        false,
		IsOverdueOrZero: isOverdue || isFailed || isWarning,
		BadgeClass:      badgeClass,
		LastRunAgo:      ago,
		LastResult:      result,
	}
}
