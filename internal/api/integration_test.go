package api

import (
	"net/http"
	"os"
	"testing"
	"time"
)

// TestContainerIntegration talks to a live panel-test container when
// PANEL_TEST_BASE_URL is provided by deploy/test/compose.yaml.
func TestContainerIntegration(t *testing.T) {
	baseURL := os.Getenv("PANEL_TEST_BASE_URL")
	if baseURL == "" {
		t.Skip("PANEL_TEST_BASE_URL not set; skipping container integration test")
	}
	client := &http.Client{Timeout: 5 * time.Second}
	for _, path := range []string{"/healthz", "/readyz", "/api/v1/setup/status"} {
		resp, err := client.Get(baseURL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d", path, resp.StatusCode)
		}
	}
}
