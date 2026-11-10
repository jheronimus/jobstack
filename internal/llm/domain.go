package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/model"
)

// DefaultAISystemPrompt is the baseline System 2 prompt for candidate evaluation in Russian.
const DefaultAISystemPrompt = `Ты строгий оценщик вакансий для кандидата.
Оценивай каждую вакансию от 0 до 100 по соответствию целевым критериям.
Ставь высокий балл (>=75) ТОЛЬКО если роль точно соответствует целевым критериям.
Ставь низкий балл (<40), если роль подпадает под критерии исключения или является нерелевантной разработкой.
Поле fit_reason пиши строго на русском языке кратко (1-2 предложения, без повторов и круговых рассуждений), объясняя почему вакансия подходит или отклонена.`

// ExtractedJob holds normalized fields parsed by LLM from raw ad text.
type ExtractedJob struct {
	IsJob    bool   `json:"is_job"`
	Title    string `json:"title"`
	Company  string `json:"company"`
	WorkMode string `json:"work_mode"`
	Summary  string `json:"summary"`
}

// DigestVacancy represents an individual vacancy split from a multi-vacancy digest.
type DigestVacancy struct {
	Title string `json:"title"`
	Text  string `json:"text"`
	URL   string `json:"url"`
}

// IsJobAd evaluates whether raw text is a legitimate hiring vacancy.
// Uses fast System 1 triage with System 2 escalation for ambiguous probabilities.
func IsJobAd(ctx context.Context, st *db.Store, rawText string) (bool, error) {
	decideCtx, cancelDecide := context.WithTimeout(ctx, 35*time.Second)
	defer cancelDecide()

	prompt := rawText
	if runes := []rune(prompt); len(runes) > 800 {
		prompt = string(runes[:800])
	}

	resp, err := Prompt(decideCtx, st, Request{
		Type:   TypeDecision,
		Prompt: prompt,
		System: "Является ли этот текст вакансией о найме или работе?",
	})
	if err != nil {
		return false, fmt.Errorf("system 1 triage: %w", err)
	}

	if resp.Probability < 0.30 {
		return false, nil
	}
	if resp.Probability >= 0.70 {
		return true, nil
	}

	// Escalate ambiguous ad to System 2
	escCtx, cancelEsc := context.WithTimeout(ctx, 30*time.Second)
	defer cancelEsc()

	escResp, err := Prompt(escCtx, st, Request{
		Type:        TypeJSON,
		System:      "Определи, содержит ли этот текст вакансию или предложение о работе. Ответ строго в формате JSON: {\"is_job\": boolean}",
		Prompt:      fmt.Sprintf("Содержит ли этот текст описание вакансии или предложение о работе?\n\n%s", rawText),
		JSONSchema:  `{"type":"object","properties":{"is_job":{"type":"boolean"}},"required":["is_job"]}`,
		Temperature: 0.1,
	})
	if err != nil {
		return false, fmt.Errorf("system 2 escalation: %w", err)
	}

	var check struct {
		IsJob bool `json:"is_job"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(escResp.Text)), &check); err != nil {
		return false, fmt.Errorf("parse escalation response: %w", err)
	}
	return check.IsJob, nil
}

// ExtractJob extracts normalized title, company, work mode, and summary from raw text.
// When titleHint and companyHint are provided (e.g. from structured platforms like HeadHunter),
// the model is instructed to focus on work_mode and summary without re-inferring title/company,
// and the canonical hints are preserved in the returned result.
func ExtractJob(ctx context.Context, st *db.Store, text string, titleHint, companyHint string) (*ExtractedJob, error) {
	genCtx, cancelGen := context.WithTimeout(ctx, 150*time.Second)
	defer cancelGen()

	var prompt string
	var systemPrompt string

	if titleHint != "" || companyHint != "" {
		prompt = fmt.Sprintf("Вакансия: %s\nКомпания: %s\n\nТекст описания:\n%s", titleHint, companyHint, text)
		systemPrompt = "Для указанной вакансии определи формат работы work_mode (remote/hybrid/office) и составь краткий маркированный список обязанностей и требований (summary, до 5 содержательных пунктов, каждый с новой строки и начинается с '• '). Установи is_job в true.\n" +
			"Все текстовые поля пиши на русском языке.\n" +
			"Ответ строго в формате JSON: {\"is_job\": boolean, \"title\": string, \"company\": string, \"work_mode\": string, \"summary\": string}"
	} else {
		prompt = fmt.Sprintf("Извлеки данные о вакансии из этого текста:\n\n%s", text)
		systemPrompt = "Извлеки название роли (title), компанию (company), формат работы work_mode (remote/hybrid/office) и составь краткий маркированный список обязанностей и требований (summary, до 5 содержательных пунктов, каждый с новой строки и начинается с '• ').\n" +
			"Если текст не содержит предложения о работе от нанимателя с описанием обязанностей или условий, обязательно установи is_job в false.\n" +
			"Все текстовые поля пиши на русском языке.\n" +
			"Ответ строго в формате JSON: {\"is_job\": boolean, \"title\": string, \"company\": string, \"work_mode\": string, \"summary\": string}"
	}

	jsonSchema := `{"type":"object","properties":{"is_job":{"type":"boolean"},"title":{"type":"string"},"company":{"type":"string"},"work_mode":{"type":"string"},"summary":{"type":"string"}},"required":["is_job","title","company","work_mode","summary"]}`

	resp, err := Prompt(genCtx, st, Request{
		Type:        TypeJSON,
		System:      systemPrompt,
		Prompt:      prompt,
		JSONSchema:  jsonSchema,
		Temperature: 0.1,
	})
	if err != nil {
		return nil, fmt.Errorf("extract job prompt: %w", err)
	}

	cleanText := strings.TrimSpace(resp.Text)
	if strings.HasPrefix(cleanText, "```") {
		cleanText = strings.TrimPrefix(cleanText, "```json")
		cleanText = strings.TrimPrefix(cleanText, "```")
		cleanText = strings.TrimSuffix(cleanText, "```")
		cleanText = strings.TrimSpace(cleanText)
	}

	var res ExtractedJob
	if err := json.Unmarshal([]byte(cleanText), &res); err != nil {
		return nil, fmt.Errorf("unmarshal extracted job json: %w (raw: %s)", err, cleanText)
	}

	if titleHint != "" {
		res.Title = titleHint
		res.IsJob = true
	}
	if companyHint != "" {
		res.Company = companyHint
		res.IsJob = true
	}

	return &res, nil
}

// SplitDigest decomposes a multi-vacancy roundup message into individual job items.
func SplitDigest(ctx context.Context, st *db.Store, rawText string) ([]DigestVacancy, error) {
	splitCtx, cancel := context.WithTimeout(ctx, 180*time.Second)
	defer cancel()

	systemPrompt := "Этот пост содержит подборку вакансий. Раздели его на отдельные вакансии.\n" +
		"Для каждой вакансии верни название (title), краткий текст описания (text, до 300 символов) и соответствующую ссылку на вакансию (url), если она указана.\n" +
		"Ответ строго в формате JSON: {\"vacancies\": [{\"title\": string, \"text\": string, \"url\": string}]}"
	jsonSchema := `{"type":"object","properties":{"vacancies":{"type":"array","items":{"type":"object","properties":{"title":{"type":"string"},"text":{"type":"string"},"url":{"type":"string"}},"required":["title","text"]}}},"required":["vacancies"]}`

	resp, err := Prompt(splitCtx, st, Request{
		Type:        TypeJSON,
		System:      systemPrompt,
		Prompt:      fmt.Sprintf("Раздели этот дайджест на отдельные вакансии:\n\n%s", rawText),
		JSONSchema:  jsonSchema,
		Temperature: 0.1,
	})
	if err != nil {
		return nil, fmt.Errorf("split digest prompt: %w", err)
	}

	cleanResp := strings.TrimSpace(resp.Text)
	if strings.HasPrefix(cleanResp, "```") {
		cleanResp = strings.TrimPrefix(cleanResp, "```json")
		cleanResp = strings.TrimPrefix(cleanResp, "```")
		cleanResp = strings.TrimSuffix(cleanResp, "```")
		cleanResp = strings.TrimSpace(cleanResp)
	}

	var parsed struct {
		Vacancies []DigestVacancy `json:"vacancies"`
	}
	if err := json.Unmarshal([]byte(cleanResp), &parsed); err != nil {
		return nil, fmt.Errorf("unmarshal split digest json: %w (raw: %s)", err, cleanResp)
	}

	return parsed.Vacancies, nil
}

// RankJob evaluates a single vacancy against user rubric and criteria.
func RankJob(ctx context.Context, st *db.Store, job model.Job) (*model.JobRanking, error) {
	lookFor, _ := st.GetSetting(ctx, "ai_look_for")
	if strings.TrimSpace(lookFor) == "" {
		lookFor = "Product Management, Marketing, Content, Growth, Tech/Digital roles"
	}

	fullSystemPrompt := fmt.Sprintf(
		"Оцени вакансию для кандидата.\n"+
			"Целевой профиль (is_target_role = true):\n%s\n\n"+
			"Правила заполнения:\n"+
			"1. is_target_role: true, если роль и задачи соответствуют целевому профилю (Product, Marketing, Content, Growth, Digital/Tech).\n"+
			"2. is_engineering: true, если позиция является инженерной разработкой ПО, тестированием (QA), DevOps или системным администрированием. Внимание: продуктовая аналитика, Product Data, SQL и Python для анализа НЕ считаются разработкой ПО.\n"+
			"3. is_entry_level: true, если вакансия для стажеров, интернов или ассистентов без опыта.\n"+
			"4. fit_reason: одно краткое предложение на русском языке с объяснением, какая роль совпала с профилем или почему она не подходит.\n"+
			"Ответ строго в формате JSON по заданной схеме.",
		lookFor,
	)

	summary := strings.TrimSpace(job.Body)
	if runes := []rune(summary); len(runes) > 600 {
		summary = string(runes[:600]) + "..."
	}

	inputPayload, err := json.Marshal(map[string]string{
		"title":     job.Title,
		"employer":  job.Employer,
		"work_mode": job.WorkMode,
		"location":  job.Location,
		"summary":   summary,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal rank input: %w", err)
	}

	prompt := fmt.Sprintf("Оцени эту вакансию:\n%s", string(inputPayload))
	jsonSchema := `{"type":"object","properties":{"is_target_role":{"type":"boolean"},"is_engineering":{"type":"boolean"},"is_entry_level":{"type":"boolean"},"fit_reason":{"type":"string"}},"required":["is_target_role","is_engineering","is_entry_level","fit_reason"]}`

	resp, err := Prompt(ctx, st, Request{
		Type:        TypeJSON,
		System:      fullSystemPrompt,
		Prompt:      prompt,
		JSONSchema:  jsonSchema,
		Temperature: 0.1,
	})
	if err != nil {
		return nil, fmt.Errorf("rank job prompt: %w", err)
	}

	cleanText := strings.TrimSpace(resp.Text)
	if strings.HasPrefix(cleanText, "```") {
		cleanText = strings.TrimPrefix(cleanText, "```json")
		cleanText = strings.TrimPrefix(cleanText, "```")
		cleanText = strings.TrimSuffix(cleanText, "```")
		cleanText = strings.TrimSpace(cleanText)
	}

	var eval struct {
		IsTargetRole  bool   `json:"is_target_role"`
		IsEngineering bool   `json:"is_engineering"`
		IsEntryLevel  bool   `json:"is_entry_level"`
		FitReason     string `json:"fit_reason"`
	}
	if err := json.Unmarshal([]byte(cleanText), &eval); err != nil {
		return nil, fmt.Errorf("unmarshal rank evaluation json: %w (raw: %s)", err, cleanText)
	}

	score := 0
	if eval.IsEngineering {
		score = 0
		if strings.TrimSpace(eval.FitReason) == "" {
			eval.FitReason = "Инженерная разработка / DevOps"
		}
	} else if !eval.IsTargetRole {
		score = 20
	} else if eval.IsEntryLevel {
		score = 50
	} else {
		score = 90
	}

	return &model.JobRanking{
		AdsID:     job.AdsID,
		Score:     score,
		FitReason: strings.TrimSpace(eval.FitReason),
		Concerns:  "",
		RankedAt:  time.Now().UTC(),
	}, nil
}
