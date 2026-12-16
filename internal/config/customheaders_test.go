package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad_CustomHeaders(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	t.Setenv("PIHOLE_CUSTOM_HEADERS", "X-Proxy-Authorization: Basic dXNlcjpwYXNz\nX-Custom: value")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	h := cfg.Instances[0].CustomHeaders
	if got := h.Get("X-Proxy-Authorization"); got != "Basic dXNlcjpwYXNz" {
		t.Errorf("X-Proxy-Authorization = %q, want the Basic credential", got)
	}
	if got := h.Get("X-Custom"); got != "value" {
		t.Errorf("X-Custom = %q, want value", got)
	}
}

func TestLoad_CustomHeadersValueMayContainColons(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	t.Setenv("PIHOLE_CUSTOM_HEADERS", "Authorization: Basic dXNlcjpwYXNz; X-Other: a:b:c")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	h := cfg.Instances[0].CustomHeaders
	if got := h.Get("Authorization"); got != "Basic dXNlcjpwYXNz" {
		t.Errorf("Authorization = %q, want the Basic credential", got)
	}
	if got := h.Get("X-Other"); got != "a:b:c" {
		t.Errorf("X-Other = %q, want a:b:c", got)
	}
}

func TestLoad_CustomHeadersFile(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	path := filepath.Join(t.TempDir(), "headers.txt")
	if err := os.WriteFile(path, []byte("X-Proxy-Authorization: Basic secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PIHOLE_CUSTOM_HEADERS_FILE", path)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := cfg.Instances[0].CustomHeaders.Get("X-Proxy-Authorization"); got != "Basic secret" {
		t.Errorf("X-Proxy-Authorization = %q, want the file's value", got)
	}
}

func TestLoad_CustomHeadersInlineAndFileConflict(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	t.Setenv("PIHOLE_CUSTOM_HEADERS", "X-A: 1")
	t.Setenv("PIHOLE_CUSTOM_HEADERS_FILE", "unused")

	if _, err := Load(); err == nil || !contains(err.Error(), "not both") {
		t.Errorf("err = %v, want the inline/file conflict error", err)
	}
}

func TestLoad_CustomHeadersMalformedEntry(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	t.Setenv("PIHOLE_CUSTOM_HEADERS", "no-colon-here")

	if _, err := Load(); err == nil || !contains(err.Error(), `"Name: value"`) {
		t.Errorf("err = %v, want the malformed-entry error", err)
	}
}

func TestLoad_CustomHeadersRejectsManagedHeader(t *testing.T) {
	for _, name := range []string{"Host", "Content-Length", "Connection", "X-FTL-SID"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("PIHOLE_URL", "http://localhost:8081")
			t.Setenv("PIHOLE_PASSWORD", "test")
			t.Setenv("PIHOLE_CUSTOM_HEADERS", name+": value")

			if _, err := Load(); err == nil || !contains(err.Error(), "managed by the server") {
				t.Errorf("err = %v, want the managed-header error", err)
			}
		})
	}
}

func TestLoad_MultiInstanceCustomHeadersPerInstance(t *testing.T) {
	clearSingleInstanceEnv(t)
	t.Setenv("PIHOLE_1_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_1_PASSWORD", "one")
	t.Setenv("PIHOLE_1_CUSTOM_HEADERS", "X-Proxy-Authorization: Basic one")
	t.Setenv("PIHOLE_2_URL", "http://localhost:8082")
	t.Setenv("PIHOLE_2_PASSWORD", "two")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := cfg.Instances[0].CustomHeaders.Get("X-Proxy-Authorization"); got != "Basic one" {
		t.Errorf("instance 1 header = %q, want Basic one", got)
	}
	if cfg.Instances[1].CustomHeaders != nil {
		t.Errorf("instance 2 headers = %v, want nil", cfg.Instances[1].CustomHeaders)
	}
}

func contains(s, substr string) bool { return strings.Contains(s, substr) }
