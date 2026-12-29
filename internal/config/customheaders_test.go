package config

import (
	"os"
	"path/filepath"
	"slices"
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
	if err == nil || !contains(err.Error(), `line 2 is not a "Name: value" pair`) {
		t.Errorf("err = %v, want the malformed-entry error naming line 2", err)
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
		"Accept-Encoding", "Transfer-Encoding", "Upgrade", "Trailer", "Keep-Alive", "Proxy-Connection", "Idempotency-Key",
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

// TestLoad_CustomHeadersRejectsRepeatedName: http.Header.Set keeps only the
// last value, so a header given twice used to drop the first one silently,
// credential and all. Names compare case-insensitively, as HTTP does.
func TestLoad_CustomHeadersRejectsRepeatedName(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	t.Setenv("PIHOLE_CUSTOM_HEADERS", "Cookie: gateway_session=SECRET-ONE\n\ncookie: device=SECRET-TWO")

	_, err := Load()
	if err == nil || !contains(err.Error(), "line 3 sets Cookie again (it is already set on line 1)") {
		t.Fatalf("err = %v, want the repeated-header error naming both lines", err)
	}
	if strings.Contains(err.Error(), "SECRET") {
		t.Errorf("err = %v, want no header value in the error", err)
	}
}

// TestLoad_CustomHeadersRejectsEmptyValue: an unset shell variable in
// "CF-Access-Client-Secret: $SECRET" leaves the value empty, which used to load
// and be sent, so the proxy refused every request with nothing at startup to
// say why.
func TestLoad_CustomHeadersRejectsEmptyValue(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	t.Setenv("PIHOLE_CUSTOM_HEADERS", "CF-Access-Client-Id: client-id\nCF-Access-Client-Secret: ")

	if _, err := Load(); err == nil || !contains(err.Error(), "PIHOLE_CUSTOM_HEADERS line 2 has nothing after the colon") {
		t.Errorf("err = %v, want the empty-value error naming line 2", err)
	}
}

// TestLoad_CustomAuthorizationConflictsWithURLCredentials: net/http builds
// Authorization from the URL's credentials only when the request has none, so
// a custom Authorization header used to replace them without a word.
func TestLoad_CustomAuthorizationConflictsWithURLCredentials(t *testing.T) {
	for _, tc := range []struct{ name, url, headers string }{
		{"user and password", "https://svc:URL-SECRET@pihole.example.com", "Authorization: Bearer HEADER-SECRET"},
		{"user only", "https://svc@pihole.example.com", "authorization: Bearer HEADER-SECRET"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PIHOLE_URL", tc.url)
			t.Setenv("PIHOLE_PASSWORD", "test")
			t.Setenv("PIHOLE_CUSTOM_HEADERS", tc.headers)

			_, err := Load()
			if err == nil || !contains(err.Error(), "PIHOLE_URL carries credentials and PIHOLE_CUSTOM_HEADERS sets Authorization") {
				t.Fatalf("err = %v, want the URL-credentials conflict error", err)
			}
			if strings.Contains(err.Error(), "SECRET") {
				t.Errorf("err = %v, want no credential in the error", err)
			}
		})
	}
}

// TestLoad_URLCredentialsWithOtherCustomHeaders: only Authorization clashes
// with credentials in the URL; any other header may sit beside them.
func TestLoad_URLCredentialsWithOtherCustomHeaders(t *testing.T) {
	t.Setenv("PIHOLE_URL", "https://svc:app-password@pihole.example.com")
	t.Setenv("PIHOLE_PASSWORD", "test")
	t.Setenv("PIHOLE_CUSTOM_HEADERS", "X-Tenant: homelab")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := cfg.Instances[0].CustomHeaders.Get("X-Tenant"); got != "homelab" {
		t.Errorf("X-Tenant = %q, want homelab", got)
	}
}

// TestLoad_CustomHeadersFileConflictNamesTheFile: the conflict with URL
// credentials names the variable the Authorization header came from.
func TestLoad_CustomHeadersFileConflictNamesTheFile(t *testing.T) {
	clearSingleInstanceEnv(t)
	t.Setenv("PIHOLE_1_URL", "https://svc:pw@pihole.example.com")
	t.Setenv("PIHOLE_1_PASSWORD", "test")
	path := filepath.Join(t.TempDir(), "headers.txt")
	if err := os.WriteFile(path, []byte("Authorization: Bearer x\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PIHOLE_1_CUSTOM_HEADERS_FILE", path)

	if _, err := Load(); err == nil || !contains(err.Error(), "PIHOLE_1_URL carries credentials and PIHOLE_1_CUSTOM_HEADERS_FILE sets Authorization") {
		t.Errorf("err = %v, want the conflict error naming PIHOLE_1_CUSTOM_HEADERS_FILE", err)
	}
}

// TestLoad_CustomHeadersFileWithCRLF: a header file saved on Windows ends its
// lines with CRLF; the CR must not reach the value or trip the control
// character check.
func TestLoad_CustomHeadersFileWithCRLF(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	path := filepath.Join(t.TempDir(), "headers.txt")
	if err := os.WriteFile(path, []byte("CF-Access-Client-Id: id\r\nCF-Access-Client-Secret: secret\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PIHOLE_CUSTOM_HEADERS_FILE", path)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := cfg.Instances[0].CustomHeaders.Get("CF-Access-Client-Secret"); got != "secret" {
		t.Errorf("CF-Access-Client-Secret = %q, want secret with no trailing CR", got)
	}
}

// TestLoad_CustomHeadersLiteralBackslashN: where a setting takes one line (an
// MCP Registry install form, docker --env-file), the two characters \n end a
// line, so the two Cloudflare Access headers fit in a single value. A real
// line break works beside it.
func TestLoad_CustomHeadersLiteralBackslashN(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	t.Setenv("PIHOLE_CUSTOM_HEADERS", `CF-Access-Client-Id: client-id\nCF-Access-Client-Secret: secret-value`+"\nX-Tenant: homelab")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	h := cfg.Instances[0].CustomHeaders
	for name, want := range map[string]string{
		"CF-Access-Client-Id":     "client-id",
		"CF-Access-Client-Secret": "secret-value",
		"X-Tenant":                "homelab",
	} {
		if got := h.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	if len(h) != 3 {
		t.Errorf("headers = %v, want exactly three", h)
	}
}

func contains(s, substr string) bool { return strings.Contains(s, substr) }

// TestLoad_CustomHeadersFileKeepsBackslashN: a file takes real line breaks, so
// it is read as written, and a value with a backslash followed by n, such as a
// DOMAIN\name account, reaches the proxy whole.
func TestLoad_CustomHeadersFileKeepsBackslashN(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	path := filepath.Join(t.TempDir(), "headers.txt")
	if err := os.WriteFile(path, []byte(`X-Proxy-User: CORP\naomi`+"\nX-Tenant: homelab\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PIHOLE_CUSTOM_HEADERS_FILE", path)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	h := cfg.Instances[0].CustomHeaders
	if got := h.Get("X-Proxy-User"); got != `CORP\naomi` {
		t.Errorf("X-Proxy-User = %q, want CORP\\naomi as written", got)
	}
	if len(h) != 2 {
		t.Errorf("headers = %v, want exactly two", h)
	}
}

// TestLoad_CustomHeadersFileWithBOM: Windows Notepad starts a UTF-8 file with
// a byte-order mark, which is not part of the first header's name.
func TestLoad_CustomHeadersFileWithBOM(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://localhost:8081")
	t.Setenv("PIHOLE_PASSWORD", "test")
	path := filepath.Join(t.TempDir(), "headers.txt")
	if err := os.WriteFile(path, []byte("\ufeffCF-Access-Client-Id: id\r\nCF-Access-Client-Secret: secret\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PIHOLE_CUSTOM_HEADERS_FILE", path)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got := cfg.Instances[0].CustomHeaders.Get("CF-Access-Client-Id"); got != "id" {
		t.Errorf("CF-Access-Client-Id = %q, want id", got)
	}
}

// TestLoad_CustomHeadersRejectsControlCharAtEdge: only spaces, tabs and a
// CRLF's CR are trimmed, so a control character at either end of a value is
// refused like one in the middle, not dropped from the value unseen.
func TestLoad_CustomHeadersRejectsControlCharAtEdge(t *testing.T) {
	for name, raw := range map[string]string{
		"trailing vertical tab":           "X-A: abc\v",
		"vertical tab before a separator": `X-A: abc` + "\v" + `\nX-B: def`,
		"leading form feed":               "X-A: \fabc",
		"second CR before a line end":     "X-A: abc\r\r\nX-B: def",
		"bare CR at the end":              "X-A: abc\r",
		"CR before an escaped separator":  "X-A: abc\r" + `\nX-B: def`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("PIHOLE_URL", "http://localhost:8081")
			t.Setenv("PIHOLE_PASSWORD", "test")
			t.Setenv("PIHOLE_CUSTOM_HEADERS", raw)
			if _, err := Load(); err == nil || !contains(err.Error(), "control character") {
				t.Errorf("err = %v, want the control-character error", err)
			}
		})
	}
}

// TestHeaderLines: the splitter reads the text once and rewrites nothing, so
// no separator is built out of what another left behind.
func TestHeaderLines(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		escaped bool
		want    []string
	}{
		{"A: 1\nB: 2", false, []string{"A: 1", "B: 2"}},
		{"A: 1\r\nB: 2\r\n", false, []string{"A: 1", "B: 2", ""}},
		{`A: 1\nB: 2`, true, []string{"A: 1", "B: 2"}},
		{`A: 1\nB: 2`, false, []string{`A: 1\nB: 2`}},
		{`A: 1\nB: 2` + "\nC: 3", true, []string{"A: 1", "B: 2", "C: 3"}},
		// A CR is a separator only with the line feed right after it.
		{"A: 1\r\r\nB: 2", false, []string{"A: 1\r", "B: 2"}},
		{"A: 1\rB: 2", false, []string{"A: 1\rB: 2"}},
		{"A: 1\r" + `\nB: 2`, true, []string{"A: 1\r", "B: 2"}},
		// A backslash before anything but n is part of the value.
		{`A: C:\temp\nB: 2`, true, []string{`A: C:\temp`, "B: 2"}},
		{`A: 1\`, true, []string{`A: 1\`}},
		{"", false, []string{""}},
	} {
		if got := headerLines(tc.raw, tc.escaped); !slices.Equal(got, tc.want) {
			t.Errorf("headerLines(%q, %v) = %q, want %q", tc.raw, tc.escaped, got, tc.want)
		}
	}
}
