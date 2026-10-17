package rank

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"jobstack/internal/db"
	"jobstack/internal/llm"
)

// DefaultAISystemPrompt is the baseline System 2 prompt for candidate evaluation in Russian.
const DefaultAISystemPrompt = `Ты строгий оценщик вакансий для кандидата.
Оценивай каждую вакансию от 0 до 100 по соответствию целевым критериям.
Ставь высокий балл (>=75) ТОЛЬКО если роль точно соответствует целевым критериям.
Ставь низкий балл (<40), если роль подпадает под критерии исключения или является нерелевантной разработкой.
Поле fit_reason пиши строго на русском языке кратко (1-2 предложения, без повторов и круговых рассуждений), объясняя почему вакансия подходит или отклонена.`

// CallRankLLM evaluates a batch of jobs against user criteria using llm.Prompt System 2.
func CallRankLLM(ctx context.Context, st *db.Store, jobs []db.Job) (*EvaluationResponse, error) {

	systemPrompt, _ := st.GetSetting(ctx, "ai_system_prompt")
	if strings.TrimSpace(systemPrompt) == "" {
		systemPrompt = DefaultAISystemPrompt
	}

	lookFor, _ := st.GetSetting(ctx, "ai_look_for")
	if strings.TrimSpace(lookFor) == "" {
		lookFor = "Product Management, Marketing, Content, Growth, Tech/Digital roles"
	}

	avoid, _ := st.GetSetting(ctx, "ai_avoid")
	if strings.TrimSpace(avoid) == "" {
		avoid = "Software Engineering, DevOps, MLM, crypto scams, cold outreach sales"
	}

	fullSystemPrompt := fmt.Sprintf(
		"%s\n\n"+
			"ЦЕЛЕВЫЕ КРИТЕРИИ (ИСКАТЬ):\n%s\n\n"+
			"ИСКЛЮЧЕНИЯ (ИЗБЕГАТЬ):\n%s\n\n"+
			"Ответ строго в формате JSON по заданной схеме. Обязательно заполни поля id, score, fit_reason.",
		strings.TrimSpace(systemPrompt), lookFor, avoid,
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
		"Оцени эти вакансии и верни JSON-объект с ключом 'evaluations':\n%s",
		string(promptBytes),
	)

	jsonSchema := `{"type":"object","properties":{"evaluations":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"score":{"type":"number"},"fit_reason":{"type":"string"},"concerns":{"type":"string"}},"required":["id","score","fit_reason"]}}},"required":["evaluations"]}`

	resp, err := llm.Prompt(ctx, st, llm.Request{
		Type:        llm.TypeJSON,
		System:      fullSystemPrompt,
		Prompt:      prompt,
		JSONSchema:  jsonSchema,
		Temperature: 0.1,
	})
	if err != nil {
		return nil, fmt.Errorf("llm rank prompt: %w", err)
	}

	cleanText := strings.TrimSpace(resp.Text)
	var evalResp struct {
		Evaluations []struct {
			ID        string  `json:"id"`
			Score     float64 `json:"score"`
			FitReason string  `json:"fit_reason"`
			Rationale string  `json:"rationale"`
			Concerns  string  `json:"concerns"`
		} `json:"evaluations"`
	}

	if err := json.Unmarshal([]byte(cleanText), &evalResp); err != nil {
		return nil, fmt.Errorf("unmarshal rank evaluations: %w (raw: %s)", err, cleanText)
	}

	out := &EvaluationResponse{}
	for _, e := range evalResp.Evaluations {
		reason := e.FitReason
		if reason == "" {
			reason = e.Rationale
		}
		out.Evaluations = append(out.Evaluations, EvaluationItem{
			AdsID:     e.ID,
			Score:     int(e.Score),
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
