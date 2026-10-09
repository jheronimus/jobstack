package rank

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

