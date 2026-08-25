package rank

import (
	"encoding/json"
	"strings"

	"jobstack/internal/db"
)

const (
	TierRecommended = "recommended" // "Рекомендую"
	TierConsider    = "consider"    // "Можно рассмотреть"
	TierFallback    = "fallback"    // "На всякий случай"
	TierReject      = "reject"
)

// ScoredJob represents a job vacancy evaluated and scored by the LLM ranking prompt.
type ScoredJob struct {
	Job         db.Job `json:"job"`
	Score       int    `json:"score"`
	Tier        string `json:"tier"`
	FitReason   string `json:"fit_reason"`
	Concerns    string `json:"concerns,omitempty"`
	OriginURL   string `json:"origin_url"`
	SourceTGURL string `json:"source_tg_url,omitempty"`
}

// EvaluationItem represents a single vacancy evaluation output from the LLM.
type EvaluationItem struct {
	AdsID       string   `json:"ads_id"`
	Fingerprint string   `json:"fingerprint"`
	Score       int      `json:"score"`
	Tier        string   `json:"tier"`
	Fit         string   `json:"fit"`
	Track       string   `json:"track,omitempty"`
	FitReason   string   `json:"fit_reason"`
	Reasons     []string `json:"reasons,omitempty"`
	Concerns    string   `json:"concerns,omitempty"`
	Risks       []string `json:"risks,omitempty"`
}

// ID returns the normalized identifier (AdsID or Fingerprint).
func (item *EvaluationItem) ID() string {
	if item.AdsID != "" {
		return item.AdsID
	}
	return item.Fingerprint
}

// NormalizedTier resolves "strong"/"moderate"/"weak" or "recommended"/"consider"/"fallback".
func (item *EvaluationItem) NormalizedTier() string {
	fit := strings.ToLower(strings.TrimSpace(item.Fit))
	tier := strings.ToLower(strings.TrimSpace(item.Tier))

	switch {
	case fit == "strong" || tier == "recommended":
		return TierRecommended
	case fit == "moderate" || tier == "consider":
		return TierConsider
	case fit == "weak" || tier == "fallback":
		return TierFallback
	case fit == "reject" || tier == "reject":
		return TierReject
	default:
		if item.Score >= 85 {
			return TierRecommended
		} else if item.Score >= 65 {
			return TierConsider
		} else if item.Score >= 40 {
			return TierFallback
		}
		return TierReject
	}
}

// Rationale returns formatted reason strings.
func (item *EvaluationItem) Rationale() string {
	if len(item.Reasons) > 0 {
		return strings.Join(item.Reasons, ". ")
	}
	return item.FitReason
}

// RiskSummary returns formatted risks or concerns.
func (item *EvaluationItem) RiskSummary() string {
	if len(item.Risks) > 0 {
		return strings.Join(item.Risks, ". ")
	}
	return item.Concerns
}

// EvaluationResponse is the envelope returned by the classification prompt.
type EvaluationResponse struct {
	Evaluations []EvaluationItem `json:"evaluations"`
	Items       []EvaluationItem `json:"items"`
}

// AllItems returns all evaluation items from either evaluations or items field.
func (r *EvaluationResponse) AllItems() []EvaluationItem {
	if len(r.Items) > 0 {
		return r.Items
	}
	return r.Evaluations
}

// UnmarshalJSON implements custom JSON unmarshaling supporting flexible envelope shapes.
func (r *EvaluationResponse) UnmarshalJSON(data []byte) error {
	type rawEnvelope struct {
		Evaluations []EvaluationItem `json:"evaluations"`
		Items       []EvaluationItem `json:"items"`
	}

	var env rawEnvelope
	if err := json.Unmarshal(data, &env); err == nil {
		r.Evaluations = env.Evaluations
		r.Items = env.Items
		return nil
	}

	// Direct array format
	var arr []EvaluationItem
	if err := json.Unmarshal(data, &arr); err == nil {
		r.Items = arr
		return nil
	}

	return nil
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
