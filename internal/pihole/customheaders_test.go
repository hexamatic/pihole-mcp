package pihole

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestCustomHeaders_SentOnEveryRequestKind checks that the custom headers a
// reverse proxy in front of Pi-hole needs arrive on every request the client
// builds itself: the login, a JSON request, a multipart upload, a streamed
// request and the logout, which builds its own DELETE /api/auth and used to
// leave them off, so every restart left a Pi-hole session open behind a
// proxy that refused it.
func TestCustomHeaders_SentOnEveryRequestKind(t *testing.T) {
	const headerName = "CF-Access-Client-Secret"
	const headerValue = "secret-value"

	var mu sync.Mutex
	seen := map[string]string{}

	record := func(r *http.Request) {
		mu.Lock()
		seen[r.Method+" "+r.URL.Path] = r.Header.Get(headerName)
		mu.Unlock()
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		record(r)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/auth" && r.Method == http.MethodPost:
			_, _ = w.Write([]byte(`{"session":{"valid":true,"sid":"sid-1"}}`))
		case r.URL.Path == "/api/auth" && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case strings.HasPrefix(r.URL.Path, "/api/data/import"):
			_, _ = w.Write([]byte(`{"took":0.1}`))
		default:
			_, _ = w.Write([]byte(`{"version":"v6","took":0.1}`))
		}
	}))
	defer srv.Close()

	headers := http.Header{}
	headers.Set(headerName, headerValue)
	c := New(srv.URL, "pw", WithCustomHeaders(headers), WithRetry(0, time.Second))

	var result struct {
		Version string `json:"version"`
	}
	if err := c.Get(context.Background(), "/info/version", &result); err != nil {
		t.Fatalf("JSON request: unexpected error: %v", err)
	}

	if err := c.PostMultipartReader(context.Background(), "/data/import", "backup.tar.gz", bytes.NewReader([]byte("archive")), nil, &struct{}{}); err != nil {
		t.Fatalf("multipart upload: unexpected error: %v", err)
	}

	resp, err := c.DoStream(context.Background(), http.MethodGet, "/data/export", nil)
	if err != nil {
		t.Fatalf("streamed request: unexpected error: %v", err)
	}
	_, _ = resp.Body.Read(make([]byte, 1))
	_ = resp.Body.Close()

	c.Close()

	mu.Lock()
	defer mu.Unlock()
	for _, request := range []string{
		"POST /api/auth",
		"GET /api/info/version",
		"POST /api/data/import",
		"GET /api/data/export",
		"DELETE /api/auth",
	} {
		if got := seen[request]; got != headerValue {
			t.Errorf("%s header = %q, want the custom credential", request, got)
		}
	}
}
