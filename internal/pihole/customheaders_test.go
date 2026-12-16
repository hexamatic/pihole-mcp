package pihole

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestCustomHeaders_SentOnLoginAndRequests(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.Path] = r.Header.Get("X-Proxy-Authorization")
		mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/auth":
			_, _ = w.Write([]byte(`{"session":{"valid":true,"sid":"sid-1"}}`))
		default:
			_, _ = w.Write([]byte(`{"version":"v6","took":0.1}`))
		}
	}))
	defer srv.Close()

	headers := http.Header{}
	headers.Set("X-Proxy-Authorization", "Basic dXNlcjpwYXNz")
	c := New(srv.URL, "pw", WithCustomHeaders(headers), WithRetry(0, time.Second))

	var result struct {
		Version string `json:"version"`
	}
	if err := c.Get(context.Background(), "/info/version", &result); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if got := seen["/api/auth"]; got != "Basic dXNlcjpwYXNz" {
		t.Errorf("login header = %q, want the custom credential", got)
	}
	if got := seen["/api/info/version"]; got != "Basic dXNlcjpwYXNz" {
		t.Errorf("request header = %q, want the custom credential", got)
	}
}
