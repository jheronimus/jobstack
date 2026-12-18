package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// ErrEmptyCompletion is returned when the chat completion endpoint returns blank content.
var ErrEmptyCompletion = errors.New("system 2 returned empty completion")

var (
	defaultHTTPClient  = &http.Client{Timeout: 600 * time.Second}
	decisionHTTPClient = &http.Client{Timeout: 30 * time.Second}
	healthHTTPClient   = &http.Client{Timeout: 5 * time.Second}
)

// RequestType denotes the inference execution mode.
type RequestType string

const (
	TypeDecision RequestType = "decision"
	TypeJSON     RequestType = "json"
	TypeText     RequestType = "text"
)

// Request contains prompt payloads and schema constraints for LLM inference.
type Request struct {
	Type             RequestType
	Prompt           string
	System           string
	JSONSchema       string
	Temperature      float64
	FrequencyPenalty *float64
	PresencePenalty  *float64
	RepeatPenalty    *float64
}

// Response contains structured or text output from the LLM.
type Response struct {
	Text        string
	Probability float64
	Raw         any
}

// LLMConfig holds connection parameters for the local LLM server.
type LLMConfig struct {
	Endpoint     string
	System1Model string
	System2Model string
}

// HealthStatus reports the reachability and readiness of the LLM server.
type HealthStatus struct {
	IsConfigured bool
	IsHealthy    bool
	Message      string
	Endpoint     string
}

// GetLLMConfig retrieves endpoint and model settings from the database store.
func GetLLMConfig(ctx context.Context, st *Store) LLMConfig {
	ep, _ := st.GetSetting(ctx, "endpoint")
	s1, _ := st.GetSetting(ctx, "system1_model")
	s2, _ := st.GetSetting(ctx, "system2_model")

	return LLMConfig{
		Endpoint:     strings.TrimSpace(ep),
		System1Model: strings.TrimSpace(s1),
		System2Model: strings.TrimSpace(s2),
	}
}

// CheckLLMHealth queries the llama.cpp server health.
func CheckLLMHealth(ctx context.Context, endpoint string, models ...string) HealthStatus {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return HealthStatus{
			IsConfigured: false,
			IsHealthy:    false,
			Message:      "LLM endpoint is not configured",
		}
	}

	url := strings.TrimRight(endpoint, "/") + "/health"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("Failed to construct health check request: %v", err),
			Endpoint:     endpoint,
		}
	}

	resp, err := healthHTTPClient.Do(req)
	if err != nil {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("Connection refused or timed out: %v", err),
			Endpoint:     endpoint,
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("Health check returned status %d", resp.StatusCode),
			Endpoint:     endpoint,
		}
	}

	return HealthStatus{
		IsConfigured: true,
		IsHealthy:    true,
		Message:      "LLM server is running and ready",
		Endpoint:     endpoint,
	}
}

// UnloadModels sends model unload requests to the llama.cpp server endpoint for configured models.
// Best-effort: failures (such as unsupported router or network errors) are safely ignored.
func UnloadModels(ctx context.Context, st *Store) {
	if st == nil {
		return
	}
	cfg := GetLLMConfig(ctx, st)
	UnloadModelsWithConfig(ctx, cfg)
}

// UnloadModelsWithConfig sends model unload requests to the llama.cpp server endpoint.
func UnloadModelsWithConfig(ctx context.Context, cfg LLMConfig) {
	endpoint := strings.TrimSpace(cfg.Endpoint)
	if endpoint == "" {
		return
	}

	seen := make(map[string]bool)
	var models []string
	for _, m := range []string{cfg.System1Model, cfg.System2Model} {
		m = strings.TrimSpace(m)
		if m != "" && !seen[m] {
			seen[m] = true
			models = append(models, m)
		}
	}
	if len(models) == 0 {
		models = []string{"laya", "qwen"}
	}

	unloadURL := strings.TrimRight(endpoint, "/") + "/models/unload"
	for _, model := range models {
		body, err := json.Marshal(map[string]string{"model": model})
		if err != nil {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, unloadURL, bytes.NewReader(body))
		if err != nil {
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := healthHTTPClient.Do(req)
		if err != nil {
			continue
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		slog.Debug("unloaded llm model", "model", model, "status", resp.StatusCode)
	}
}

// Prompt executes an inference request using settings from the store.
func Prompt(ctx context.Context, st *Store, req Request) (*Response, error) {
	cfg := GetLLMConfig(ctx, st)
	return PromptWithConfig(ctx, cfg, req)
}

// PromptWithConfig executes an inference request against llama.cpp.
func PromptWithConfig(ctx context.Context, cfg LLMConfig, req Request) (*Response, error) {
	if cfg.Endpoint == "" {
		return nil, errors.New("LLM endpoint is not configured")
	}

	switch req.Type {
	case TypeDecision:
		return dispatchDecision(ctx, cfg, req)
	case TypeJSON, TypeText:
		return dispatchChatCompletion(ctx, cfg, req)
	default:
		return nil, fmt.Errorf("unsupported LLM request type: %s", req.Type)
	}
}

// dispatchDecision routes System 1 requests to the llama.cpp SystemOne
// decision-model API, which classifies via embeddings instead of logits.
func dispatchDecision(ctx context.Context, cfg LLMConfig, req Request) (*Response, error) {
	instructions := req.System
	if strings.TrimSpace(instructions) == "" {
		instructions = "Содержит ли этот текст вакансию или предложение о работе от работодателя?"
	}

	prompt := req.Prompt
	if runes := []rune(prompt); len(runes) > 650 {
		prompt = string(runes[:650])
	}

	bodyBytes, err := json.Marshal(map[string]any{
		"model": cfg.System1Model,
		"state": prompt,
		"questions": map[string]any{
			"is_job": map[string]any{
				"type":         "noul",
				"instructions": instructions,
			},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("marshal systemone payload: %w", err)
	}

	for _, path := range []string{"/v1/systemone", "/decide"} {
		url := strings.TrimRight(cfg.Endpoint, "/") + path
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
		if err != nil {
			continue
		}
		httpReq.Header.Set("Content-Type", "application/json")
		resp, err := decisionHTTPClient.Do(httpReq)
		if err != nil {
			continue
		}
		if resp.StatusCode == http.StatusOK {
			var result struct {
				Answers map[string]struct {
					Type        string   `json:"type"`
					Probability float64  `json:"probability"`
					Confidence  float64  `json:"confidence"`
					Noul        *float64 `json:"noul"`
					Score       *float64 `json:"score"`
					Choice      any      `json:"choice"`
					Answer      any      `json:"answer"`
				} `json:"answers"`
			}
			decodeErr := json.NewDecoder(resp.Body).Decode(&result)
			_ = resp.Body.Close()
			if decodeErr == nil {
				if ans, ok := result.Answers["is_job"]; ok {
					prob := ans.Probability
					switch {
					case ans.Noul != nil:
						prob = *ans.Noul
					case ans.Score != nil:
						prob = *ans.Score
					case prob == 0 && ans.Confidence > 0:
						if b, ok := ans.Answer.(bool); ok && !b {
							prob = 1.0 - ans.Confidence
						} else {
							prob = ans.Confidence
						}
					}
					return &Response{
						Probability: prob,
						Raw:         result,
					}, nil
				}
			}
		} else {
			_ = resp.Body.Close()
		}
	}

	// Fallback to OpenAI chat completions if decision endpoints are not supported by server
	return fallbackDecisionChat(ctx, cfg, req, instructions)
}

func fallbackDecisionChat(ctx context.Context, cfg LLMConfig, req Request, instructions string) (*Response, error) {
	chatReq := Request{
		Type:        TypeJSON,
		System:      instructions + " Answer strictly with JSON: {\"is_match\": boolean}",
		Prompt:      req.Prompt,
		JSONSchema:  `{"type":"object","properties":{"is_match":{"type":"boolean"}},"required":["is_match"]}`,
		Temperature: 0.1,
	}

	resp, err := dispatchChatCompletion(ctx, cfg, chatReq)
	if err != nil {
		return nil, fmt.Errorf("fallback chat decision: %w", err)
	}

	var res struct {
		IsMatch bool `json:"is_match"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(resp.Text)), &res); err != nil {
		return nil, fmt.Errorf("parse fallback decision JSON: %w (raw: %s)", err, resp.Text)
	}

	prob := 0.05
	if res.IsMatch {
		prob = 0.95
	}
	return &Response{
		Text:        resp.Text,
		Probability: prob,
		Raw:         resp.Raw,
	}, nil
}

func dispatchChatCompletion(ctx context.Context, cfg LLMConfig, req Request) (*Response, error) {
	messages := make([]map[string]string, 0, 2)
	if req.System != "" {
		messages = append(messages, map[string]string{
			"role":    "system",
			"content": req.System,
		})
	}
	messages = append(messages, map[string]string{
		"role":    "user",
		"content": req.Prompt,
	})

	payload := map[string]any{
		"messages":    messages,
		"temperature": req.Temperature,
	}
	if cfg.System2Model != "" {
		payload["model"] = cfg.System2Model
	}
	if req.FrequencyPenalty != nil {
		payload["frequency_penalty"] = *req.FrequencyPenalty
	}
	if req.PresencePenalty != nil {
		payload["presence_penalty"] = *req.PresencePenalty
	}
	if req.RepeatPenalty != nil {
		payload["repeat_penalty"] = *req.RepeatPenalty
	}

	if req.Type == TypeJSON && req.JSONSchema != "" {
		var schemaMap map[string]any
		if err := json.Unmarshal([]byte(req.JSONSchema), &schemaMap); err == nil {
			payload["response_format"] = map[string]any{
				"type":   "json_object",
				"schema": schemaMap,
			}
		}
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal chat request: %w", err)
	}

	url := strings.TrimRight(cfg.Endpoint, "/") + "/v1/chat/completions"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, fmt.Errorf("create chat request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := defaultHTTPClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("chat completion failed: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read chat response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("LLM API returned %d: %s", resp.StatusCode, string(body))
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("unmarshal chat response: %w", err)
	}

	if len(parsed.Choices) == 0 {
		return nil, errors.New("system 2 returned no choices in completion response")
	}

	content := strings.TrimSpace(parsed.Choices[0].Message.Content)
	if content == "" {
		return nil, fmt.Errorf("%w (choices[0].message.content is empty)", ErrEmptyCompletion)
	}

	return &Response{
		Text: content,
		Raw:  parsed,
	}, nil
}

// --- Domain Inference Operations ---

func cleanJSONResponse(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "```json")
	s = strings.TrimPrefix(s, "```")
	s = strings.TrimSuffix(s, "```")
	return strings.TrimSpace(s)
}

// ExtractedJob holds normalized fields parsed by LLM from raw ad text.
type ExtractedJob struct {
	IsJob    bool   `json:"is_job"`
	Title    string `json:"title"`
	Company  string `json:"company"`
	WorkMode string `json:"work_mode"`
	Country  string `json:"country"`
	Town     string `json:"town"`
	Summary  string `json:"summary"`
}

// DigestVacancy represents an individual vacancy split from a multi-vacancy digest.
type DigestVacancy struct {
	Title string `json:"title"`
	Text  string `json:"text"`
	URL   string `json:"url"`
}

// IsJobAd evaluates whether raw text is a legitimate hiring vacancy.
func IsJobAd(ctx context.Context, st *Store, rawText string) (bool, error) {
	decideCtx, cancelDecide := context.WithTimeout(ctx, 35*time.Second)
	defer cancelDecide()

	prompt := rawText
	if runes := []rune(prompt); len(runes) > 650 {
		prompt = string(runes[:650])
	}

	resp, err := Prompt(decideCtx, st, Request{
		Type:   TypeDecision,
		Prompt: prompt,
		System: "Содержит ли этот текст вакансию или предложение о работе от работодателя?",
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
	escCtx, cancelEsc := context.WithTimeout(ctx, 120*time.Second)
	defer cancelEsc()

	escResp, err := Prompt(escCtx, st, Request{
		Type:        TypeJSON,
		System:      "Определи, содержит ли этот текст вакансию или предложение о найме от компании-работодателя. Резюме соискателей, ищущих работу («Резюме:», «Ищу работу», «Обо мне»), и реклама услуг — НЕ являются вакансией. Ответ строго в формате JSON: {\"is_job\": boolean}",
		Prompt:      "Содержит ли этот текст описание вакансии или предложение о найме от работодателя?\n\n" + rawText,
		JSONSchema:  `{"type":"object","properties":{"is_job":{"type":"boolean"}},"required":["is_job"]}`,
		Temperature: 0.1,
	})
	if err != nil {
		return false, fmt.Errorf("system 2 escalation: %w", err)
	}

	var check struct {
		IsJob bool `json:"is_job"`
	}
	clean := cleanJSONResponse(escResp.Text)
	if err := json.Unmarshal([]byte(clean), &check); err != nil {
		return false, fmt.Errorf("parse escalation response: %w", err)
	}
	return check.IsJob, nil
}

// ExtractJob extracts normalized title, company, work mode, location, and summary from raw text.
func ExtractJob(ctx context.Context, st *Store, text string, titleHint, companyHint string) (*ExtractedJob, error) {
	genCtx, cancelGen := context.WithTimeout(ctx, 240*time.Second)
	defer cancelGen()

	var prompt string
	var systemPrompt string

	if titleHint != "" || companyHint != "" {
		prompt = fmt.Sprintf("Вакансия: %s\nКомпания: %s\n\nТекст описания:\n%s", titleHint, companyHint, text)
		systemPrompt = "Для указанной вакансии определи формат работы work_mode (remote/hybrid/office), страну country, город town и составь краткий маркированный список обязанностей и требований (summary, маркированный список из 3-5 пунктов, начинающихся с '• '). Установи is_job в true.\n" +
			"Правила для полей:\n" +
			"- town: только краткое название города (например 'Москва', 'Казань') либо пустая строка \"\", если город не указан. Запрещено писать пояснения, график работы или рассуждения.\n" +
			"- summary: обычный текст без Markdown-разметки (без звездочек '*' и курсива).\n" +
			"Все текстовые поля пиши на русском языке.\n" +
			"Ответ строго в формате JSON."
	} else {
		prompt = "Извлеки информацию о вакансии из текста:\n\n" + text
		systemPrompt = "Ты помощник по структурированию вакансий компаний-работодателей. Извлеки название роли (title), компанию (company), формат работы work_mode (remote/hybrid/office), страну country, город town и краткое резюме требований (summary, маркированный список из 3-5 пунктов, начинающихся с '• ').\n" +
			"Если текст является резюме соискателя, ищущего работу («Резюме:», «Ищу работу», «Обо мне»), рекламой услуг или не содержит вакансии работодателя — ОБЯЗАТЕЛЬНО установи is_job в false.\n" +
			"Правила для полей:\n" +
			"- town: только краткое название города (например 'Москва', 'Казань') либо пустая строка \"\", если город не указан. Запрещено писать пояснения, график работы или рассуждения.\n" +
			"- summary: обычный текст без Markdown-разметки (без звездочек '*' и курсива).\n" +
			"Все текстовые поля пиши на русском языке.\n" +
			"Ответ строго в формате JSON."
	}

	jsonSchema := `{"type":"object","properties":{"is_job":{"type":"boolean"},"title":{"type":"string"},"company":{"type":"string"},"work_mode":{"type":"string"},"country":{"type":"string"},"town":{"type":"string"},"summary":{"type":"string","minLength":20}},"required":["is_job","title","company","work_mode","summary"]}`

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

	clean := cleanJSONResponse(resp.Text)
	var extracted ExtractedJob
	if err := json.Unmarshal([]byte(clean), &extracted); err != nil {
		return nil, fmt.Errorf("unmarshal extracted job: %w (raw: %s)", err, clean)
	}

	if titleHint != "" {
		extracted.Title = titleHint
	}
	if companyHint != "" {
		extracted.Company = companyHint
	}
	extracted.Town = SanitizeTown(extracted.Town)
	extracted.Summary = SanitizeSummary(extracted.Summary)

	return &extracted, nil
}

// SplitDigest splits multi-vacancy text into individual vacancies.
func SplitDigest(ctx context.Context, st *Store, rawText string) ([]DigestVacancy, error) {
	splitCtx, cancelSplit := context.WithTimeout(ctx, 600*time.Second)
	defer cancelSplit()

	const systemPrompt = "Раздели текст дайджеста на отдельные вакансии. Для каждой вакансии верни title, текст вакансии text (без шапки дайджеста и без ссылок) и ссылку url если есть. Ответ строго в формате JSON: {\"vacancies\": [...]}."
	const jsonSchema = `{"type":"object","properties":{"vacancies":{"type":"array","items":{"type":"object","properties":{"title":{"type":"string"},"text":{"type":"string"},"url":{"type":"string"}},"required":["title","text"]}}},"required":["vacancies"]}`

	resp, err := Prompt(splitCtx, st, Request{
		Type:        TypeJSON,
		System:      systemPrompt,
		Prompt:      "Раздели этот дайджест на отдельные вакансии:\n\n" + rawText,
		JSONSchema:  jsonSchema,
		Temperature: 0.1,
	})
	if err != nil {
		return nil, fmt.Errorf("split digest prompt: %w", err)
	}

	cleanResp := cleanJSONResponse(resp.Text)
	var parsed struct {
		Vacancies []DigestVacancy `json:"vacancies"`
	}
	if err := json.Unmarshal([]byte(cleanResp), &parsed); err != nil {
		return nil, fmt.Errorf("unmarshal split digest json: %w (raw: %s)", err, cleanResp)
	}

	return parsed.Vacancies, nil
}

// EvaluateJob performs System 2 evaluation of relevance, engineering role, entry level, location, and accessibility,
// enriching the given Job in-place.
func EvaluateJob(ctx context.Context, st *Store, job *Job) error {
	lookFor, _ := st.GetSetting(ctx, "ai_look_for")
	if strings.TrimSpace(lookFor) == "" {
		lookFor = "Product Management, Marketing, Content, Growth, Tech/Digital roles"
	}

	fullSystemPrompt := fmt.Sprintf(
		"Оцени вакансию для кандидата.\n"+
			"Целевой профиль (is_target_role = true):\n%s\n\n"+
			"Правила заполнения:\n"+
			"1. fit_reason: одно краткое предложение на русском языке с объяснением, почему вакансия подходит или почему она не подходит.\n"+
			"2. is_target_role: логический вывод из fit_reason. Если в fit_reason указано, что вакансия НЕ подходит или не соответствует профилю — ОБЯЗАТЕЛЬНО ставь false. Ставь true ТОЛЬКО если в fit_reason подтверждено соответствие целевому профилю.\n"+
			"3. is_engineering: true, если позиция является инженерной разработкой ПО, тестированием (QA), DevOps или системным администрированием. Внимание: продуктовая аналитика, Product Data, SQL и Python для анализа НЕ считаются разработкой ПО.\n"+
			"4. is_entry_level: true, если вакансия для стажеров, интернов или ассистентов без опыта.\n"+
			"5. country: страна вакансии или компании (например: Россия, США, Кипр). По умолчанию 'Россия', если не указано иное.\n"+
			"6. town: город вакансии (например: Москва, Санкт-Петербург, Казань). Только краткое название города или пустая строка \"\", если город не указан; без пояснений и рассуждений.\n"+
			"7. work_mode: remote (удаленка), hybrid (гибрид) или on-site (офис).\n"+
			"Ответ строго в формате JSON по заданной схеме.",
		lookFor,
	)

	summary := strings.TrimSpace(job.Body)
	if runes := []rune(summary); len(runes) > 700 {
		summary = string(runes[:700]) + "..."
	}

	inputPayload, err := json.Marshal(map[string]string{
		"title":     job.Title,
		"employer":  job.Employer,
		"location":  job.Location,
		"work_mode": job.WorkMode,
		"summary":   summary,
	})
	if err != nil {
		return fmt.Errorf("marshal evaluate input: %w", err)
	}

	prompt := "Оцени эту вакансию:\n" + string(inputPayload)
	jsonSchema := `{"type":"object","properties":{"fit_reason":{"type":"string"},"is_target_role":{"type":"boolean"},"is_engineering":{"type":"boolean"},"is_entry_level":{"type":"boolean"},"country":{"type":"string"},"town":{"type":"string"},"work_mode":{"type":"string"}},"required":["fit_reason","is_target_role","is_engineering","is_entry_level","country","town","work_mode"]}`

	resp, err := Prompt(ctx, st, Request{
		Type:        TypeJSON,
		System:      fullSystemPrompt,
		Prompt:      prompt,
		JSONSchema:  jsonSchema,
		Temperature: 0.1,
	})
	if err != nil {
		return fmt.Errorf("evaluate job prompt: %w", err)
	}

	cleanText := cleanJSONResponse(resp.Text)

	var eval struct {
		IsTargetRole  bool   `json:"is_target_role"`
		IsEngineering bool   `json:"is_engineering"`
		IsEntryLevel  bool   `json:"is_entry_level"`
		Country       string `json:"country"`
		Town          string `json:"town"`
		WorkMode      string `json:"work_mode"`
		FitReason     string `json:"fit_reason"`
	}
	if err := json.Unmarshal([]byte(cleanText), &eval); err != nil {
		return fmt.Errorf("unmarshal evaluate json: %w (raw: %s)", err, cleanText)
	}

	// Consolidate location fields if provided in original Job
	country := strings.TrimSpace(eval.Country)
	if country == "" {
		country = strings.TrimSpace(job.Country)
	}
	town := SanitizeTown(eval.Town)
	if town == "" {
		town = SanitizeTown(job.Town)
	}
	workMode := strings.TrimSpace(eval.WorkMode)
	if workMode == "" {
		workMode = strings.TrimSpace(job.WorkMode)
	}

	locEligible := IsEligibleLocation(country, town, workMode)
	if town == "" && locEligible && (country == "" || IsRussia(country)) {
		town = "Москва"
	}
	isEligible := eval.IsTargetRole && !eval.IsEngineering && !eval.IsEntryLevel && locEligible

	fitReason := strings.TrimSpace(eval.FitReason)
	if eval.IsEngineering && fitReason == "" {
		fitReason = "Инженерная разработка / DevOps"
	} else if !locEligible && fitReason == "" {
		fitReason = fmt.Sprintf("Локация не подходит: %s, %s (%s)", country, town, workMode)
	}

	now := time.Now().UTC()
	job.Country = country
	job.Town = town
	job.WorkMode = workMode
	job.IsTargetRole = eval.IsTargetRole
	job.IsEngineering = eval.IsEngineering
	job.IsEntryLevel = eval.IsEntryLevel
	job.IsEligible = isEligible
	job.FitReason = fitReason
	job.EvaluatedAt = &now
	return nil
}

// evaluateAndSaveJob runs System 2 evaluation on the job, persists it, marks the
// source ad as processed, and reports whether the job is eligible for the digest.
func evaluateAndSaveJob(ctx context.Context, st *Store, adID string, job Job) (int, error) {
	if err := EvaluateJob(ctx, st, &job); err != nil {
		return 0, fmt.Errorf("evaluate job: %w", err)
	}

	if err := st.SaveJob(ctx, job); err != nil {
		return 0, fmt.Errorf("save job: %w", err)
	}

	_ = st.MarkAdProcessed(ctx, adID)
	if job.IsEligible {
		return 1, nil
	}
	return 0, nil
}
