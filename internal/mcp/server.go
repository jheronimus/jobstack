package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"jobstack/internal/db"
	"jobstack/internal/hh"
)

const (
	protocolVersion = "2024-11-05"
	serverName      = "jobstack"
	serverVersion   = "1.0.0"
)

// Server implements a Model Context Protocol (MCP) server over JSON-RPC 2.0 stdio.
type Server struct {
	st       *db.Store
	hhClient *hh.Client
}

// NewServer creates a new MCP Server instance.
func NewServer(st *db.Store) *Server {
	var cookies string
	if st != nil {
		cookies, _ = st.GetSetting(context.Background(), "hh_cookies")
	}
	return NewServerWithClient(st, hh.New(cookies))
}

// NewServerWithClient creates a new MCP Server instance with a custom HeadHunter client.
func NewServerWithClient(st *db.Store, hhClient *hh.Client) *Server {
	return &Server{
		st:       st,
		hhClient: hhClient,
	}
}

// JSON-RPC 2.0 message schemas

type jsonrpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonrpcResponse struct {
	JSONRPC string        `json:"jsonrpc"`
	ID      any           `json:"id"`
	Result  any           `json:"result,omitempty"`
	Error   *jsonrpcError `json:"error,omitempty"`
}

type jsonrpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// MCP schemas

type initializeResult struct {
	ProtocolVersion string       `json:"protocolVersion"`
	Capabilities    capabilities `json:"capabilities"`
	ServerInfo      serverInfo   `json:"serverInfo"`
}

type capabilities struct {
	Tools toolsCapability `json:"tools"`
}

type toolsCapability struct {
	ListChanged bool `json:"listChanged,omitempty"`
}

type serverInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type toolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema toolJSONSchema `json:"inputSchema"`
}

type toolJSONSchema struct {
	Type       string                    `json:"type"`
	Properties map[string]toolPropSchema `json:"properties,omitempty"`
	Required   []string                  `json:"required,omitempty"`
}

type toolPropSchema struct {
	Type        string `json:"type"`
	Description string `json:"description"`
	Default     any    `json:"default,omitempty"`
}

type toolsListResult struct {
	Tools []toolDefinition `json:"tools"`
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

type toolCallResult struct {
	Content []contentItem `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

type contentItem struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// JobItem is the structured vacancy representation returned to AI agents.
type JobItem struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Company     string `json:"company"`
	Location    string `json:"location,omitempty"`
	WorkMode    string `json:"work_mode,omitempty"`
	Salary      string `json:"salary,omitempty"`
	URL         string `json:"url,omitempty"`
	SourceTGURL string `json:"tg_url,omitempty"`
	Description string `json:"description"`
}

// ServeStdio reads newline-delimited JSON-RPC messages from in and writes responses to out.
func (s *Server) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	buf := make([]byte, 64*1024)
	scanner.Buffer(buf, 10*1024*1024)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}

		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		var req jsonrpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			slog.Error("failed to parse json-rpc request", "error", err)
			resp := jsonrpcResponse{
				JSONRPC: "2.0",
				ID:      nil,
				Error: &jsonrpcError{
					Code:    -32700,
					Message: "Parse error",
				},
			}
			_ = s.writeResponse(out, resp)
			continue
		}

		resp := s.handleRequest(ctx, req)
		if resp != nil {
			if err := s.writeResponse(out, *resp); err != nil {
				slog.Error("failed to write json-rpc response", "error", err)
				return err
			}
		}
	}

	return scanner.Err()
}

func (s *Server) writeResponse(out io.Writer, resp jsonrpcResponse) error {
	bytes, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	bytes = append(bytes, '\n')
	_, err = out.Write(bytes)
	return err
}

func (s *Server) handleRequest(ctx context.Context, req jsonrpcRequest) *jsonrpcResponse {
	// Notifications (no ID) do not require a response
	if req.ID == nil && strings.HasPrefix(req.Method, "notifications/") {
		return nil
	}

	switch req.Method {
	case "initialize":
		return &jsonrpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: initializeResult{
				ProtocolVersion: protocolVersion,
				Capabilities: capabilities{
					Tools: toolsCapability{},
				},
				ServerInfo: serverInfo{
					Name:    serverName,
					Version: serverVersion,
				},
			},
		}

	case "ping":
		return &jsonrpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}

	case "tools/list":
		return &jsonrpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  s.listTools(),
		}

	case "tools/call":
		var params toolCallParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return &jsonrpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error: &jsonrpcError{
					Code:    -32602,
					Message: "Invalid params: " + err.Error(),
				},
			}
		}
		result, err := s.callTool(ctx, params.Name, params.Arguments)
		if err != nil {
			return &jsonrpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: toolCallResult{
					Content: []contentItem{
						{Type: "text", Text: "Error: " + err.Error()},
					},
					IsError: true,
				},
			}
		}
		return &jsonrpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  result,
		}

	default:
		return &jsonrpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error: &jsonrpcError{
				Code:    -32601,
				Message: fmt.Sprintf("Method not found: %s", req.Method),
			},
		}
	}
}

func (s *Server) listTools() toolsListResult {
	return toolsListResult{
		Tools: []toolDefinition{
			{
				Name:        "get_jobs",
				Description: "Retrieve candidate vacancies from Jobstack within a specific lookback window for evaluation and CV tailoring.",
				InputSchema: toolJSONSchema{
					Type: "object",
					Properties: map[string]toolPropSchema{
						"hours": {
							Type:        "integer",
							Description: "Number of hours to look back (e.g. 12, 24, 48, 168). Default is 24.",
							Default:     24,
						},
						"limit": {
							Type:        "integer",
							Description: "Maximum number of vacancies to return (default 300, max 2000).",
							Default:     300,
						},
						"include_full_text": {
							Type:        "boolean",
							Description: "If true, includes full job description. If false, includes compact snippet (~250 chars). Default is true.",
							Default:     true,
						},
					},
				},
			},
			{
				Name:        "get_job",
				Description: "Retrieve complete vacancy details and raw payload for a specific job by its ID.",
				InputSchema: toolJSONSchema{
					Type: "object",
					Properties: map[string]toolPropSchema{
						"id": {
							Type:        "string",
							Description: "Vacancy ID (e.g. 'hh:12345678' or 'tg:-100123456:789').",
						},
					},
					Required: []string{"id"},
				},
			},
			{
				Name:        "get_last_digest",
				Description: "Retrieve the latest generated daily digest HTML/text and delivery metadata.",
				InputSchema: toolJSONSchema{
					Type: "object",
				},
			},
			{
				Name:        "search_hh",
				Description: "Search HeadHunter directly for live vacancies using the configured applicant session and human emulation, without writing results to the database.",
				InputSchema: toolJSONSchema{
					Type: "object",
					Properties: map[string]toolPropSchema{
						"query": {
							Type:        "string",
							Description: "Search query text (e.g. 'Руководитель проекта', 'Project Director', 'Product Manager').",
						},
						"limit": {
							Type:        "integer",
							Description: "Maximum number of vacancies to return (default 20, max 100).",
							Default:     20,
						},
					},
					Required: []string{"query"},
				},
			},
		},
	}
}

func (s *Server) callTool(ctx context.Context, name string, rawArgs json.RawMessage) (*toolCallResult, error) {
	switch name {
	case "get_jobs":
		return s.handleGetJobs(ctx, rawArgs)
	case "get_job", "job_info":
		return s.handleGetJob(ctx, rawArgs)
	case "get_last_digest":
		return s.handleGetLastDigest(ctx)
	case "search_hh":
		return s.handleSearchHH(ctx, rawArgs)
	default:
		return nil, fmt.Errorf("unknown tool: %s", name)
	}
}

type getJobsArgs struct {
	Hours           int   `json:"hours"`
	Limit           int   `json:"limit"`
	IncludeFullText *bool `json:"include_full_text"`
}

func (s *Server) handleGetJobs(ctx context.Context, rawArgs json.RawMessage) (*toolCallResult, error) {
	args := getJobsArgs{
		Hours: 24,
		Limit: 300,
	}
	if len(rawArgs) > 0 && string(rawArgs) != "{}" && string(rawArgs) != "null" {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, fmt.Errorf("invalid arguments for get_jobs: %w", err)
		}
	}

	if args.Hours <= 0 {
		args.Hours = 24
	}
	if args.Limit <= 0 {
		args.Limit = 300
	}
	if args.Limit > 2000 {
		args.Limit = 2000
	}

	includeFullText := true
	if args.IncludeFullText != nil {
		includeFullText = *args.IncludeFullText
	}

	since := time.Now().Add(-time.Duration(args.Hours) * time.Hour)
	jobs, err := s.st.GetJobsSince(ctx, &since, args.Limit)
	if err != nil {
		return nil, fmt.Errorf("fetch jobs: %w", err)
	}

	items := make([]JobItem, 0, len(jobs))
	for _, j := range jobs {
		desc := j.Body
		if !includeFullText && len(desc) > 300 {
			desc = strings.TrimSpace(desc[:300]) + "..."
		}

		items = append(items, JobItem{
			ID:          j.AdsID,
			Title:       j.Title,
			Company:     j.Employer,
			Location:    j.Location,
			WorkMode:    j.WorkMode,
			Salary:      j.Salary,
			URL:         j.PrimaryURL(),
			SourceTGURL: j.SecondaryTGURL(),
			Description: desc,
		})
	}

	resBytes, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal jobs: %w", err)
	}

	return &toolCallResult{
		Content: []contentItem{
			{
				Type: "text",
				Text: string(resBytes),
			},
		},
	}, nil
}

type getJobArgs struct {
	ID string `json:"id"`
}

func (s *Server) handleGetJob(ctx context.Context, rawArgs json.RawMessage) (*toolCallResult, error) {
	var args getJobArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil || strings.TrimSpace(args.ID) == "" {
		return nil, fmt.Errorf("id parameter is required")
	}

	job, err := s.st.GetJobByAdsID(ctx, strings.TrimSpace(args.ID))
	if err != nil {
		return nil, fmt.Errorf("get job %q: %w", args.ID, err)
	}
	if job == nil {
		return &toolCallResult{
			Content: []contentItem{
				{
					Type: "text",
					Text: fmt.Sprintf("Job with id %q not found", args.ID),
				},
			},
			IsError: true,
		}, nil
	}

	item := JobItem{
		ID:          job.AdsID,
		Title:       job.Title,
		Company:     job.Employer,
		Location:    job.Location,
		WorkMode:    job.WorkMode,
		Salary:      job.Salary,
		URL:         job.PrimaryURL(),
		SourceTGURL: job.SecondaryTGURL(),
		Description: job.Body,
	}

	resBytes, err := json.MarshalIndent(item, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal job: %w", err)
	}

	return &toolCallResult{
		Content: []contentItem{
			{
				Type: "text",
				Text: string(resBytes),
			},
		},
	}, nil
}

func (s *Server) handleGetLastDigest(ctx context.Context) (*toolCallResult, error) {
	d, err := s.st.GetLastDigest(ctx)
	if err != nil {
		return nil, fmt.Errorf("get last digest: %w", err)
	}
	if d == nil {
		return &toolCallResult{
			Content: []contentItem{
				{
					Type: "text",
					Text: "No digests found in database.",
				},
			},
		}, nil
	}

	resMap := map[string]any{
		"id":         d.ID,
		"created_at": d.CreatedAt.Format(time.RFC3339),
		"status":     d.Status,
		"text":       d.DigestText,
	}

	resBytes, err := json.MarshalIndent(resMap, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal digest: %w", err)
	}

	return &toolCallResult{
		Content: []contentItem{
			{
				Type: "text",
				Text: string(resBytes),
			},
		},
	}, nil
}

type searchHHArgs struct {
	Query string `json:"query"`
	Limit int    `json:"limit"`
}

func (s *Server) handleSearchHH(ctx context.Context, rawArgs json.RawMessage) (*toolCallResult, error) {
	var args searchHHArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return nil, fmt.Errorf("invalid arguments for search_hh: %w", err)
	}

	if strings.TrimSpace(args.Query) == "" {
		return nil, fmt.Errorf("query cannot be empty")
	}

	if args.Limit <= 0 {
		args.Limit = 20
	}
	if args.Limit > 100 {
		args.Limit = 100
	}

	if s.hhClient == nil {
		return nil, fmt.Errorf("headhunter client not configured")
	}

	jobs, err := s.hhClient.Search(ctx, args.Query, args.Limit)
	if err != nil {
		return nil, fmt.Errorf("search headhunter: %w", err)
	}

	items := make([]JobItem, 0, len(jobs))
	for _, j := range jobs {
		salStr := ""
		if j.SalaryMin > 0 && j.SalaryMax > 0 {
			salStr = fmt.Sprintf("%d – %d %s", j.SalaryMin, j.SalaryMax, j.SalaryCurrency)
		} else if j.SalaryMin > 0 {
			salStr = fmt.Sprintf("от %d %s", j.SalaryMin, j.SalaryCurrency)
		} else if j.SalaryMax > 0 {
			salStr = fmt.Sprintf("до %d %s", j.SalaryMax, j.SalaryCurrency)
		}
		items = append(items, JobItem{
			ID:          "hh:" + j.ID,
			Title:       j.Title,
			Company:     j.Employer,
			Location:    j.Location,
			Salary:      salStr,
			URL:         j.URL,
			Description: j.Description,
		})
	}

	resBytes, err := json.MarshalIndent(items, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal search results: %w", err)
	}

	return &toolCallResult{
		Content: []contentItem{
			{
				Type: "text",
				Text: string(resBytes),
			},
		},
	}, nil
}
