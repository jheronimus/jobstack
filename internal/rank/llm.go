package rank

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/jheronimus/llmd"

	"jobstack/internal/db"
	"jobstack/internal/llm"
)

// CallRankLLM evaluates a batch of jobs against user criteria using llmd System 2.
func CallRankLLM(ctx context.Context, st *db.Store, criteria UserCriteria, jobs []db.Job) (*EvaluationResponse, error) {
	client := llm.NewClient(ctx, st)
	defer func() { _ = client.Close() }()

	lookFor, _ := st.GetSetting(ctx, "ai_look_for")
	if lookFor == "" {
		lookFor = criteria.TargetRoles + ", " + criteria.TargetDomains
	}
	if strings.TrimSpace(lookFor) == "," || strings.TrimSpace(lookFor) == "" {
		lookFor = "Product Management, Marketing, Content, Growth, Tech/Digital roles"
	}

	avoid, _ := st.GetSetting(ctx, "ai_avoid")
	if avoid == "" {
		avoid = "Software Engineering, DevOps, MLM, crypto scams, cold outreach sales"
	}

	systemPrompt := fmt.Sprintf(
		"You are a strict job candidate evaluator.\n"+
			"TARGET CRITERIA (LOOK FOR): %s\n"+
			"EXCLUSIONS (AVOID): %s\n\n"+
			"Score each job from 0 to 100 based on fit with TARGET CRITERIA.\n"+
			"Give high scores (>=75) ONLY if the role matches the target.\n"+
			"Give low scores (<40) if the role matches avoid criteria or is irrelevant technical engineering.\n"+
			"Output strictly JSON.",
		lookFor, avoid,
	)

	type inputItem struct {
		ID       string `json:"id"`
		Title    string `json:"title"`
		Employer string `json:"employer"`
		WorkMode string `json:"work_mode"`
		Salary   string `json:"salary"`
		Summary  string `json:"summary"`
	}

	var inputs []inputItem
	for _, j := range jobs {
		summary := strings.TrimSpace(j.Body)
		if len([]rune(summary)) > 400 {
			summary = string([]rune(summary)[:400]) + "..."
		}
		inputs = append(inputs, inputItem{
			ID:       j.AdsID,
			Title:    j.Title,
			Employer: j.Employer,
			WorkMode: j.WorkMode,
			Salary:   j.Salary,
			Summary:  summary,
		})
	}

	promptBytes, err := json.Marshal(inputs)
	if err != nil {
		return nil, fmt.Errorf("marshal rank inputs: %w", err)
	}

	prompt := fmt.Sprintf(
		"Evaluate these jobs and return a JSON object with key 'evaluations':\n%s",
		string(promptBytes),
	)

	jsonSchema := `{"type":"object","properties":{"evaluations":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"score":{"type":"number"},"fit_reason":{"type":"string"},"concerns":{"type":"string"}},"required":["id","score","fit_reason"]}}},"required":["evaluations"]}`

	resp, err := client.Generate(ctx, llmd.Request{
		System:      systemPrompt,
		Prompt:      prompt,
		JSONSchema:  jsonSchema,
		Temperature: 0.1,
	})
	if err != nil {
		return nil, fmt.Errorf("llmd rank generate: %w", err)
	}

	cleanText := strings.TrimSpace(resp.Text)
	cleanText = strings.TrimPrefix(cleanText, "```json")
	cleanText = strings.TrimPrefix(cleanText, "```")
	cleanText = strings.TrimSuffix(cleanText, "```")
	cleanText = strings.TrimSpace(cleanText)
	start := strings.Index(cleanText, "{")
	if start != -1 {
		cleanText = cleanText[start:]
	}

	var evalResp struct {
		Evaluations []struct {
			ID        string  `json:"id"`
			Score     float64 `json:"score"`
			FitReason string  `json:"fit_reason"`
			Rationale string  `json:"rationale"`
			Concerns  string  `json:"concerns"`
		} `json:"evaluations"`
	}

	dec := json.NewDecoder(strings.NewReader(cleanText))
	if err := dec.Decode(&evalResp); err != nil {
		return nil, fmt.Errorf("unmarshal rank evaluations: %w (raw: %s)", err, cleanText)
	}

	out := &EvaluationResponse{}
	for _, e := range evalResp.Evaluations {
		score := int(e.Score)
		fit := "no"
		if score >= 70 {
			fit = "yes"
		}
		reason := e.FitReason
		if reason == "" {
			reason = e.Rationale
		}
		out.Evaluations = append(out.Evaluations, EvaluationItem{
			AdsID:     e.ID,
			Score:     score,
			Fit:       fit,
			FitReason: reason,
			Concerns:  e.Concerns,
		})
	}

	return out, nil
}

// GetMinScoreThreshold retrieves the configured minimum score threshold (default 70).
func GetMinScoreThreshold(ctx context.Context, st *db.Store) int {
	if val, err := st.GetSetting(ctx, "ai_min_score"); err == nil && val != "" {
		if s, err := strconv.Atoi(val); err == nil && s >= 0 && s <= 100 {
			return s
		}
	}
	return 70
}
