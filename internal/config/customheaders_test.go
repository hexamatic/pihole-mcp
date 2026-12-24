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
	t.Setenv("PIHOLE_CUSTOM_HEADERS", "CF-Access-Client-Id: client-id\nCF-Access-Client-Secret: secret-value")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	h := cfg.Instances[0].CustomHeaders
	if got := h.Get("CF-Access-Client-Id"); got != "client-id" {
		t.Errorf("CF-Access-Client-Id = %q, want client-id", got)
	}
	if got := h.Get("CF-Access-Client-Secret"); got != "secret-value" {
		t.Errorf("CF-Access-Client-Secret = %q, want the service token", got)
	}
}

func TestLoad_CustomHeadersValueMayContainSemicolonsAndColons(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	t.Setenv("PIHOLE_CUSTOM_HEADERS", "Authorization: Basic dXNlcjpwYXNz\nCookie: a=1; b=2\nX-Other: a:b:c")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	h := cfg.Instances[0].CustomHeaders
	if got := h.Get("Authorization"); got != "Basic dXNlcjpwYXNz" {
		t.Errorf("Authorization = %q, want the Basic credential", got)
	}
	if got := h.Get("Cookie"); got != "a=1; b=2" {
		t.Errorf("Cookie = %q, want the semicolon-separated value", got)
	}
	if got := h.Get("X-Other"); got != "a:b:c" {
		t.Errorf("X-Other = %q, want a:b:c", got)
	}
}

func TestLoad_CustomHeadersFile(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	path := filepath.Join(t.TempDir(), "headers.txt")
	if err := os.WriteFile(path, []byte("CF-Access-Client-Id: client-id\nCF-Access-Client-Secret: secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PIHOLE_CUSTOM_HEADERS_FILE", path)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := cfg.Instances[0].CustomHeaders.Get("CF-Access-Client-Id"); got != "client-id" {
		t.Errorf("CF-Access-Client-Id = %q, want the file's value", got)
	}
	if got := cfg.Instances[0].CustomHeaders.Get("CF-Access-Client-Secret"); got != "secret" {
		t.Errorf("CF-Access-Client-Secret = %q, want the file's value", got)
	}
}

func TestLoad_CustomHeadersFileEmptyIsError(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	path := filepath.Join(t.TempDir(), "headers.txt")
	if err := os.WriteFile(path, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PIHOLE_CUSTOM_HEADERS_FILE", path)

	_, err := Load()
	if err == nil || !contains(err.Error(), "is empty") {
		t.Errorf("err = %v, want the empty-file error", err)
	}
	if err != nil && strings.Contains(err.Error(), "client-id") {
		t.Errorf("err = %v, want no header contents in the error", err)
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
	t.Setenv("PIHOLE_CUSTOM_HEADERS", "X-A: value\nAuthorization=Basic dXNlcjpwYXNz")

	_, err := Load()
	if err == nil || !contains(err.Error(), `entry 2 is not a "Name: value" pair`) {
		t.Errorf("err = %v, want the malformed-entry error naming entry 2", err)
	}
	if err != nil && strings.Contains(err.Error(), "dXNlcjpwYXNz") {
		t.Errorf("err = %v, want no entry contents in the error", err)
	}
}

func TestLoad_CustomHeadersErrorsNameTheFileVariable(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	path := filepath.Join(t.TempDir(), "headers.txt")
	if err := os.WriteFile(path, []byte("Authorization=Basic dXNlcjpwYXNz\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PIHOLE_CUSTOM_HEADERS_FILE", path)

	_, err := Load()
	if err == nil || !contains(err.Error(), "PIHOLE_CUSTOM_HEADERS_FILE") {
		t.Errorf("err = %v, want the error to name PIHOLE_CUSTOM_HEADERS_FILE", err)
	}
}

func TestLoad_CustomHeadersRejectsManagedHeader(t *testing.T) {
	for _, name := range []string{
		"Host", "Content-Length", "Connection", "Content-Type",
		"Accept-Encoding", "Transfer-Encoding", "Idempotency-Key",
		"X-Idempotency-Key", "X-FTL-SID",
	} {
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

func TestLoad_CustomHeadersRejectsNonASCIIName(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	t.Setenv("PIHOLE_CUSTOM_HEADERS", "\u00c4uth: value")

	_, err := Load()
	if err == nil || !contains(err.Error(), "invalid header name") {
		t.Errorf("err = %v, want the invalid-header-name error", err)
	}
}

func TestLoad_CustomHeadersRejectsControlCharInValue(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	t.Setenv("PIHOLE_CUSTOM_HEADERS", "X-A: a\x01b")

	if _, err := Load(); err == nil || !contains(err.Error(), "control character") {
		t.Errorf("err = %v, want the control-character error", err)
	}
}

func TestLoad_MultiInstanceCustomHeadersPerInstance(t *testing.T) {
	clearSingleInstanceEnv(t)
	t.Setenv("PIHOLE_1_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_1_PASSWORD", "one")
	t.Setenv("PIHOLE_1_CUSTOM_HEADERS", "CF-Access-Client-Id: client-one")
	t.Setenv("PIHOLE_2_URL", "http://localhost:8082")
	t.Setenv("PIHOLE_2_PASSWORD", "two")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := cfg.Instances[0].CustomHeaders.Get("CF-Access-Client-Id"); got != "client-one" {
		t.Errorf("instance 1 header = %q, want client-one", got)
	}
	if cfg.Instances[1].CustomHeaders != nil {
		t.Errorf("instance 2 headers = %v, want nil", cfg.Instances[1].CustomHeaders)
	}
}

func contains(s, substr string) bool { return strings.Contains(s, substr) }
