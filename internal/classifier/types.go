package classifier

import (
	"jobstack/internal/store"
)

const (
	TierRecommended = "recommended" // "Рекомендую"
	TierConsider    = "consider"    // "Можно рассмотреть"
	TierFallback    = "fallback"    // "На всякий случай"
	TierReject      = "reject"
)

// ScoredJob represents a job vacancy evaluated and scored by the LLM classification prompt.
type ScoredJob struct {
	Job       store.Job `json:"job"`
	Score     int       `json:"score"`
	Tier      string    `json:"tier"`
	FitReason string    `json:"fit_reason"`
	Concerns  string    `json:"concerns,omitempty"`
	OriginURL string    `json:"origin_url"`
}

// EvaluationItem represents a single vacancy evaluation output from the LLM.
type EvaluationItem struct {
	AdsID     string `json:"ads_id"`
	Score     int    `json:"score"`
	Tier      string `json:"tier"`
	FitReason string `json:"fit_reason"`
	Concerns  string `json:"concerns,omitempty"`
}

// EvaluationResponse is the envelope returned by the classification prompt.
type EvaluationResponse struct {
	Evaluations []EvaluationItem `json:"evaluations"`
}

// UserCriteria holds the operator target preferences for classification scoring.
type UserCriteria struct {
	TargetRoles   string `json:"target_roles"`
	TargetDomains string `json:"target_domains"`
	MinSalary     string `json:"min_salary"`
	WorkMode      string `json:"work_mode"`
	ScoringRubric string `json:"scoring_rubric"`
	SystemPrompt  string `json:"system_prompt"`
}
