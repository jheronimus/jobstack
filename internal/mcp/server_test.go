package mcp_test

import (
	"jobstack/internal/model"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/hh"
	"jobstack/internal/mcp"
)

func setupTestStore(t *testing.T) *db.Store {
	t.Helper()
	ctx := context.Background()
	st, err := db.Open(ctx, ":memory:")
	if err != nil {
		t.Fatalf("failed to open in-memory db: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func runRPC(t *testing.T, s *mcp.Server, requestJSON string) map[string]any {
	t.Helper()
	in := strings.NewReader(requestJSON + "\n")
	var out bytes.Buffer

	err := s.ServeStdio(context.Background(), in, &out)
	if err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}

	var resp map[string]any
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("failed to unmarshal JSON-RPC response (%s): %v", out.String(), err)
	}
	return resp
}

func TestInitialize(t *testing.T) {
	st := setupTestStore(t)
	srv := mcp.NewServer(st)

	req := `{"jsonrpc":"2.0","id":1,"method":"initialize"}`
	resp := runRPC(t, srv, req)

	if resp["jsonrpc"] != "2.0" {
		t.Errorf("expected jsonrpc 2.0, got %v", resp["jsonrpc"])
	}
	if resp["id"] != float64(1) {
		t.Errorf("expected id 1, got %v", resp["id"])
	}

	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("expected result object, got %v", resp["result"])
	}
	if res["protocolVersion"] != "2024-11-05" {
		t.Errorf("expected protocolVersion 2024-11-05, got %v", res["protocolVersion"])
	}
	serverInfo, _ := res["serverInfo"].(map[string]any)
	if serverInfo["name"] != "jobstack" {
		t.Errorf("expected server name jobstack, got %v", serverInfo["name"])
	}
}

func TestToolsList(t *testing.T) {
	st := setupTestStore(t)
	srv := mcp.NewServer(st)

	req := `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`
	resp := runRPC(t, srv, req)

	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("expected result object, got %v", resp["result"])
	}

	tools, ok := res["tools"].([]any)
	if !ok || len(tools) != 4 {
		t.Fatalf("expected 4 tools, got %d", len(tools))
	}

	toolNames := make(map[string]bool)
	for _, tool := range tools {
		tMap := tool.(map[string]any)
		toolNames[tMap["name"].(string)] = true
	}

	if !toolNames["get_jobs"] || (!toolNames["job_info"] && !toolNames["get_job"]) || !toolNames["get_last_digest"] || !toolNames["search_hh"] {
		t.Errorf("missing expected tools in list: %v", toolNames)
	}
}

func TestGetJobsAndGetJob(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)
	srv := mcp.NewServer(st)

	// Seed dummy ad and job
	now := time.Now().UTC()
	rawAd := model.RawAd{
		ID:          "hh:99999",
		Fingerprint: "fp99999",
		Source:      "headhunter",
		HHID:        "99999",
		Category:    "test",
		Payload:     `{"title":"Head of Content"}`,
		PublishedAt: now,
		ProcessedAt: &now,
	}
	if _, err := st.SaveRawAds(ctx, []model.RawAd{rawAd}); err != nil {
		t.Fatalf("seed raw ad: %v", err)
	}

	job := model.Job{
		AdsID:    "hh:99999",
		Title:    "Head of Content",
		Employer: "Media Corp",
		Location: "Moscow",
		WorkMode: "remote",
		Salary:   "300,000 RUB",
		Body:     strings.Repeat("Detailed responsibilities for content leadership. ", 15),
		HHID:     "99999",
	}
	if err := st.SaveJob(ctx, job); err != nil {
		t.Fatalf("seed job: %v", err)
	}

	// 1. Test get_jobs with full text
	reqGetJobs := `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"get_jobs","arguments":{"hours":24,"limit":10,"include_full_text":true}}}`
	resp := runRPC(t, srv, reqGetJobs)

	res := resp["result"].(map[string]any)
	content := res["content"].([]any)
	if len(content) == 0 {
		t.Fatalf("expected non-empty content in tool result")
	}

	itemText := content[0].(map[string]any)["text"].(string)
	var returnedJobs []mcp.JobItem
	if err := json.Unmarshal([]byte(itemText), &returnedJobs); err != nil {
		t.Fatalf("failed to decode returned jobs: %v", err)
	}

	if len(returnedJobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(returnedJobs))
	}
	if returnedJobs[0].Title != "Head of Content" {
		t.Errorf("expected title Head of Content, got %s", returnedJobs[0].Title)
	}
	if returnedJobs[0].Company != "Media Corp" {
		t.Errorf("expected company Media Corp, got %s", returnedJobs[0].Company)
	}
	if returnedJobs[0].URL != "https://hh.ru/vacancy/99999" {
		t.Errorf("expected URL https://hh.ru/vacancy/99999, got %s", returnedJobs[0].URL)
	}
	if returnedJobs[0].Description != job.Body {
		t.Errorf("expected full description, got %s", returnedJobs[0].Description)
	}

	// 2. Test get_jobs with compact snippet
	reqGetJobsCompact := `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"get_jobs","arguments":{"hours":24,"limit":10,"include_full_text":false}}}`
	respCompact := runRPC(t, srv, reqGetJobsCompact)
	resCompact := respCompact["result"].(map[string]any)
	contentCompact := resCompact["content"].([]any)
	itemTextCompact := contentCompact[0].(map[string]any)["text"].(string)

	var compactJobs []mcp.JobItem
	if err := json.Unmarshal([]byte(itemTextCompact), &compactJobs); err != nil {
		t.Fatalf("failed to decode compact jobs: %v", err)
	}
	if len(compactJobs[0].Description) >= len(job.Body) {
		t.Errorf("expected truncated description, got full length %d", len(compactJobs[0].Description))
	}
	if !strings.HasSuffix(compactJobs[0].Description, "...") {
		t.Errorf("expected description to end with ..., got %s", compactJobs[0].Description)
	}

	// 3. Test job_info / get_job by ID
	reqGetJob := `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"get_job","arguments":{"id":"hh:99999"}}}`
	respJob := runRPC(t, srv, reqGetJob)
	resJob := respJob["result"].(map[string]any)
	contentJob := resJob["content"].([]any)
	itemTextJob := contentJob[0].(map[string]any)["text"].(string)

	var singleJob mcp.JobItem
	if err := json.Unmarshal([]byte(itemTextJob), &singleJob); err != nil {
		t.Fatalf("failed to decode single job: %v", err)
	}
	if singleJob.ID != "hh:99999" {
		t.Errorf("expected ID hh:99999, got %s", singleJob.ID)
	}

	// Also verify alias job_info
	reqJobInfo := `{"jsonrpc":"2.0","id":51,"method":"tools/call","params":{"name":"job_info","arguments":{"id":"hh:99999"}}}`
	respJobInfo := runRPC(t, srv, reqJobInfo)
	if respJobInfo["result"] == nil {
		t.Errorf("expected job_info alias to succeed, got %v", respJobInfo)
	}

	// 4. Test get_job not found
	reqGetJobMissing := `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"get_job","arguments":{"id":"hh:00000"}}}`
	respMissing := runRPC(t, srv, reqGetJobMissing)
	resMissing := respMissing["result"].(map[string]any)
	if resMissing["isError"] != true {
		t.Errorf("expected isError true for missing job, got %v", resMissing["isError"])
	}
}

func TestGetLastDigest(t *testing.T) {
	ctx := context.Background()
	st := setupTestStore(t)
	srv := mcp.NewServer(st)

	// 1. When no digests exist
	reqEmpty := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"get_last_digest","arguments":{}}}`
	respEmpty := runRPC(t, srv, reqEmpty)
	resEmpty := respEmpty["result"].(map[string]any)
	contentEmpty := resEmpty["content"].([]any)
	if !strings.Contains(contentEmpty[0].(map[string]any)["text"].(string), "No digests found") {
		t.Errorf("expected 'No digests found', got %v", contentEmpty[0])
	}

	// 2. When digest exists
	_, err := st.SaveDigest(ctx, "<b>Daily Digest Content</b>", "delivered")
	if err != nil {
		t.Fatalf("save digest: %v", err)
	}

	respDigest := runRPC(t, srv, reqEmpty)
	resDigest := respDigest["result"].(map[string]any)
	contentDigest := resDigest["content"].([]any)
	textDigest := contentDigest[0].(map[string]any)["text"].(string)

	var digestObj map[string]any
	if err := json.Unmarshal([]byte(textDigest), &digestObj); err != nil {
		t.Fatalf("failed to decode digest JSON: %v", err)
	}
	if digestObj["text"] != "<b>Daily Digest Content</b>" {
		t.Errorf("expected digest text '<b>Daily Digest Content</b>', got %v", digestObj["text"])
	}
}

func TestUnknownMethod(t *testing.T) {
	st := setupTestStore(t)
	srv := mcp.NewServer(st)

	req := `{"jsonrpc":"2.0","id":8,"method":"unknown_method"}`
	resp := runRPC(t, srv, req)

	errObj, ok := resp["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected error object, got %v", resp)
	}
	if errObj["code"] != float64(-32601) {
		t.Errorf("expected error code -32601, got %v", errObj["code"])
	}
}

func TestSearchHH(t *testing.T) {
	sampleSearchHTML := `
	<!DOCTYPE html><html><body>
	<div class="vacancy-card"><a href="/vacancy/998877">Staff PM</a></div>
	</body></html>`

	sampleVacancyHTML := `
	<!DOCTYPE html><html><head>
	<script type="application/ld+json">
	{
		"@context": "https://schema.org",
		"@type": "JobPosting",
		"title": "Staff PM",
		"description": "Awesome role",
		"hiringOrganization": {"@type": "Organization", "name": "BigCorp"},
		"baseSalary": {"@type": "MonetaryAmount", "currency": "RUR", "value": {"@type": "QuantitativeValue", "minValue": 400000}}
	}
	</script></head><body></body></html>`

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/search/vacancy") {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(sampleSearchHTML))
			return
		}
		if r.URL.Path == "/vacancy/998877" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(sampleVacancyHTML))
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()

	st := setupTestStore(t)
	hhClient := hh.NewWithBaseURL(ts.URL, "")
	hhClient.FastSleep = true
	srv := mcp.NewServerWithClient(st, hhClient)

	req := `{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"search_hh","arguments":{"query":"Staff PM","limit":5}}}`
	resp := runRPC(t, srv, req)

	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("expected result object, got %v", resp["result"])
	}
	if isErr, _ := res["isError"].(bool); isErr {
		t.Fatalf("unexpected isError=true in result: %v", res)
	}

	content, ok := res["content"].([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("expected content array, got %v", res["content"])
	}

	first := content[0].(map[string]any)
	text := first["text"].(string)

	var items []mcp.JobItem
	if err := json.Unmarshal([]byte(text), &items); err != nil {
		t.Fatalf("failed to unmarshal JobItems from response: %v", err)
	}

	if len(items) != 1 {
		t.Fatalf("expected 1 JobItem, got %d", len(items))
	}
	if items[0].Title != "Staff PM" {
		t.Errorf("expected Title 'Staff PM', got %q", items[0].Title)
	}
	if items[0].Company != "BigCorp" {
		t.Errorf("expected Company 'BigCorp', got %q", items[0].Company)
	}

	// Verify database was NOT touched
	count, _ := st.CountJobs(context.Background())
	if count != 0 {
		t.Errorf("expected 0 jobs in DB, got %d", count)
	}
}

