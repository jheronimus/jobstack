package llm

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jheronimus/llmd"

	"jobstack/internal/db"
)

// HealthStatus reports the reachability and readiness of the llmd daemon.
type HealthStatus struct {
	IsConfigured bool
	IsHealthy    bool
	Message      string
	Endpoint     string
}

// GetEndpoint retrieves the configured llmd daemon endpoint or returns the default.
func GetEndpoint(ctx context.Context, st *db.Store) string {
	if ep, err := st.GetSetting(ctx, "llmd_endpoint"); err == nil && strings.TrimSpace(ep) != "" {
		return strings.TrimSpace(ep)
	}
	return "http://127.0.0.1:8080"
}

// CheckHealth verifies daemon reachability via GET /health.
func CheckHealth(ctx context.Context, endpoint string) HealthStatus {
	if endpoint == "" {
		endpoint = "http://127.0.0.1:8080"
	}
	endpoint = strings.TrimRight(endpoint, "/")

	client := &http.Client{Timeout: 10 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"/health", nil)
	if err != nil {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("Ошибка создания запроса: %v", err),
			Endpoint:     endpoint,
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("Демон llmd недоступен (%s)", endpoint),
			Endpoint:     endpoint,
		}
	}
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return HealthStatus{
			IsConfigured: true,
			IsHealthy:    false,
			Message:      fmt.Sprintf("Демон вернул HTTP %d", resp.StatusCode),
			Endpoint:     endpoint,
		}
	}

	return HealthStatus{
		IsConfigured: true,
		IsHealthy:    true,
		Message:      "Демон llmd активен (System 1 + System 2)",
		Endpoint:     endpoint,
	}
}

// NewClient returns a configured llmd client instance.
func NewClient(ctx context.Context, st *db.Store) *llmd.Client {
	endpoint := GetEndpoint(ctx, st)
	return llmd.NewClient(llmd.WithBaseURL(endpoint), llmd.WithTimeout(120*time.Second))
}
