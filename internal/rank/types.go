package rank

import (
	"jobstack/internal/db"
)

// ScoredJob represents a job vacancy evaluated and scored by the LLM ranking prompt.
type ScoredJob struct {
	Job         db.Job `json:"job"`
	Score       int    `json:"score"`
	FitReason   string `json:"fit_reason"`
	Concerns    string `json:"concerns,omitempty"`
	OriginURL   string `json:"origin_url"`
	SourceTGURL string `json:"source_tg_url,omitempty"`
}

// EvaluationItem represents a single vacancy evaluation output from the LLM.
type EvaluationItem struct {
	AdsID     string `json:"ads_id"`
	Score     int    `json:"score"`
	FitReason string `json:"fit_reason"`
	Concerns  string `json:"concerns,omitempty"`
}

// EvaluationResponse is the envelope returned by the ranking prompt.
type EvaluationResponse struct {
	Evaluations []EvaluationItem `json:"evaluations"`
}

