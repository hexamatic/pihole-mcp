package tools

import (
	"os"
	"strings"
	"testing"

	"github.com/hexamatic/pihole-mcp/internal/pihole"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// writeTestFile creates a file of exactly size bytes at path. It truncates
// rather than writing size zero bytes, which is instant even for the
// oversize-cap test's 512 MiB+1 fixture: the fake data never has to exist,
// only the file's reported length.
func writeTestFile(t *testing.T, path string, size int64) error {
	t.Helper()
	f, err := os.Create(path) //nolint:gosec // test fixture, path is under t.TempDir()
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return f.Truncate(size)
}

func TestValidateDomainName(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		wantErr bool
	}{
		{"simple", "example.com", false},
		{"subdomain", "ads.example.com", false},
		{"wildcard label", "*.example.com", false},
		{"single label", "localhost", false},
		{"trailing dot", "example.com.", true}, // empty trailing label
		{"empty", "", true},
		{"whitespace", "example .com", true},
		{"newline", "example\n.com", true},
		{"NUL byte", "exa\x00mple.com", true},
		{"single quote injection", "example'.com", true},
		{"double quote injection", "exa\"mple.com", true},
		{"semicolon", "example.com;", true},
		{"DROP TABLE attempt", "'; DROP TABLE--", true},
		{"pipe", "example|.com", true},
		{"backtick", "exa`mple.com", true},
		{"shell var", "$example.com", true},
		{"too long", strings.Repeat("a", 254), true},
		{"label too long", strings.Repeat("a", 64) + ".com", true},
		{"max length ok", strings.Repeat("a", 60) + "." + strings.Repeat("b", 60) + "." + strings.Repeat("c", 60) + ".com", false},
		{"unicode allowed", "münchen.example.de", false},
		{"invalid utf8", string([]byte{0xff, 0xfe, 0xfd}), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateDomainName(tt.in, "exact")
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateDomainName(%q, exact) err = %v, wantErr %v", tt.in, err, tt.wantErr)
			}
		})
	}
}

func TestValidateURL(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		wantErr bool
	}{
		{"https with host", "https://raw.githubusercontent.com/foo/bar.txt", false},
		{"http with host", "http://example.com/list.txt", false},
		{"file with path", "file:///etc/pihole/local.list", false},
		{"empty", "", true},
		{"scheme only", "http://", true},
		{"no scheme", "example.com/list.txt", true},
		{"unsupported scheme", "ftp://example.com/list.txt", true},
		{"file with no path", "file://", true},
		{"contains whitespace", "https://example.com /list.txt", true},
		{"newline", "https://example.com/list\n.txt", true},
		{"unicode allowed", "https://例え.example.com/list.txt", false},
		{"NUL byte", "https://example.com/\x00list.txt", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateURL(tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateURL(%q) err = %v, wantErr %v", tt.in, err, tt.wantErr)
			}
		})
	}
}

func TestValidateMaxLength(t *testing.T) {
	if err := validateMaxLength("comment", "short", 1024); err != nil {
		t.Errorf("short string should pass: %v", err)
	}
	if err := validateMaxLength("comment", strings.Repeat("a", 1024), 1024); err != nil {
		t.Errorf("exactly max length should pass: %v", err)
	}
	if err := validateMaxLength("comment", strings.Repeat("a", 1025), 1024); err == nil {
		t.Error("over-limit string should fail")
	}
	// Multi-byte runes count as one rune each.
	if err := validateMaxLength("name", strings.Repeat("μ", 255), 255); err != nil {
		t.Errorf("255 multi-byte runes within limit should pass: %v", err)
	}
	if err := validateMaxLength("name", string([]byte{0xff}), 1024); err == nil {
		t.Error("invalid UTF-8 should fail")
	}
}

func TestValidateIntRange(t *testing.T) {
	if err := validateIntRange("count", 5, 1, 100); err != nil {
		t.Errorf("in-range should pass: %v", err)
	}
	if err := validateIntRange("count", 0, 1, 100); err == nil {
		t.Error("below range should fail")
	}
	if err := validateIntRange("count", 101, 1, 100); err == nil {
		t.Error("above range should fail")
	}
	if err := validateIntRange("count", 1, 1, 100); err != nil {
		t.Errorf("min boundary should pass: %v", err)
	}
	if err := validateIntRange("count", 100, 1, 100); err != nil {
		t.Errorf("max boundary should pass: %v", err)
	}
}

// A regex rule is not a DNS name, and validating it as one rejected the most
// ordinary blocklist entries there are: an anchored suffix match needs '$',
// an alternation needs '|', and both were on the shell-metacharacter list.
// Pi-hole accepts them; the tool would not let them through.
func TestValidateDomainName_Regex(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		wantErr bool
	}{
		{"anchored suffix", `.*\.doubleclick\.net$`, false},
		{"alternation", `^(ads|track)\.example\.com$`, false},
		{"quantifier with a comma", `^ads{1,3}\.example\.com$`, false},
		{"character class and plus", `^ads[0-9]+\.example\.com`, false},
		{"dollar and pipe together", `(^|\.)doubleclick\.net$`, false},
		// Go's regexp is RE2, which has no backreferences, but Pi-hole's engine
		// does: FTL v6.7 accepts ^(zzz)\1\.example\.com$ and rejects a
		// reference to a group that does not exist. Refusing these here would
		// block a rule Pi-hole would have taken, with no way round it, so a
		// pattern carrying one is left for Pi-hole to judge. The cost is that a
		// malformed pattern containing one fails at the API instead of here.
		{"backreference", `^(zzz)\1\.example\.com$`, false},
		{"malformed pattern carrying a backreference", `^(zzz\1`, false},
		{"empty", "", true},
		{"unclosed group", `^(ads`, true},
		{"unclosed class", `^ads[0-9`, true},
		{"NUL byte", "ads\x00", true},
		{"newline", "^ads\n.com", true},
		{"invalid utf8", string([]byte{0xff, 0xfe, 0xfd}), true},
		{"too long", strings.Repeat("a", maxRegexLength+1), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateDomainName(tt.in, "regex")
			if (err != nil) != tt.wantErr {
				t.Fatalf("validateDomainName(%q, regex) err = %v, wantErr %v", tt.in, err, tt.wantErr)
			}
		})
	}
}

// The exact rules still apply to an exact rule: a regex that would sail
// through the regex branch must not sail through this one.
func TestValidateDomainName_ExactStillRejectsRegexSyntax(t *testing.T) {
	for _, in := range []string{`.*\.doubleclick\.net$`, `^(ads|track)\.example\.com$`} {
		if err := validateDomainName(in, "exact"); err == nil {
			t.Errorf("validateDomainName(%q, exact) = nil, want an error", in)
		}
	}
}

func TestOpenBackupForImport(t *testing.T) {
	dir := t.TempDir()
	zipPath := dir + "/backup.zip"
	if err := writeTestFile(t, zipPath, 1024); err != nil {
		t.Fatalf("writing test fixture: %v", err)
	}
	dirPath := dir + "/folder.zip" // a directory, not a regular file
	if err := os.Mkdir(dirPath, 0o700); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name    string
		in      string
		wantErr bool
	}{
		{"valid absolute zip", zipPath, false},
		{"empty", "", true},
		{"relative path", "backup.zip", true},
		{"wrong extension", dir + "/backup.tar.gz", true},
		{"nonexistent", dir + "/missing.zip", true},
		{"a directory, not a file", dirPath, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, _, err := openBackupForImport(tt.in)
			if err == nil {
				_ = f.Close()
			}
			if (err != nil) != tt.wantErr {
				t.Errorf("openBackupForImport(%q) error = %v, wantErr %v", tt.in, err, tt.wantErr)
			}
		})
	}
}

func TestOpenBackupForImport_OverSizeCap(t *testing.T) {
	dir := t.TempDir()
	zipPath := dir + "/huge.zip"
	if err := writeTestFile(t, zipPath, maxTeleporterFileSize+1); err != nil {
		t.Fatalf("writing oversized fixture: %v", err)
	}

	f, _, err := openBackupForImport(zipPath)
	if err == nil {
		_ = f.Close()
		t.Fatal("expected an error for a file over the size cap")
	}
	if !strings.Contains(err.Error(), "at most") {
		t.Errorf("expected a size-cap message, got: %v", err)
	}
}

func TestTypeAndKindAreChecked(t *testing.T) {
	// type and kind go into the request path or query, so a value such as
	// "deny/regex" addressed a different list from the one the tool named.
	rec := piholeHandler(nil)
	c := newTestClient(t, rec)
	for _, tc := range []struct {
		name    string
		handler func(*pihole.Registry) server.ToolHandlerFunc
		args    map[string]any
	}{
		{"domains_add type", domainsAddHandler, map[string]any{"type": "deny/regex", "kind": "exact", "domain": "a.example"}},
		{"domains_delete kind", domainsDeleteHandler, map[string]any{"type": "deny", "kind": "exact/../regex", "domain": "a.example"}},
		{"domains_list kind", domainsListHandler, map[string]any{"kind": "regex?x"}},
		{"lists_list type", listsListHandler, map[string]any{"type": "block&type=allow"}},
		{"lists_add type", listsAddHandler, map[string]any{"type": "gravity", "address": "https://example.com/a.txt"}},
		{"dhcp lease ip", dhcpDeleteLeaseHandler, map[string]any{"ip": "10.0.0.5/../../config"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			callToolExpectError(t, tc.handler, c, tc.args)
		})
	}
	rec.AssertNone(t, "", "")
}

func TestListsAdd_FileListsNeedAFixedRelease(t *testing.T) {
	// Before FTL v6.5 a file:// list could read any file Pi-hole could read.
	version := func(v string) map[string]any {
		return map[string]any{"version": map[string]any{"ftl": map[string]any{"local": map[string]any{"version": v}}}}
	}
	old := piholeHandler(map[string]any{"/info/version": version("v6.4.1")})
	callToolExpectError(t, listsAddHandler, newTestClient(t, old), map[string]any{"type": "block", "address": "file:///etc/pihole/pihole.toml"})
	old.AssertNone(t, "POST", "")

	fixed := piholeHandler(map[string]any{"/info/version": version("v6.8"), "POST /lists": map[string]any{"lists": []any{}}})
	callTool(t, listsAddHandler, newTestClient(t, fixed), map[string]any{"type": "block", "address": "file:///opt/lists/local.txt"})
	fixed.AssertCount(t, "POST", "/lists", 1)

	web := piholeHandler(map[string]any{"POST /lists": map[string]any{"lists": []any{}}})
	callTool(t, listsAddHandler, newTestClient(t, web), map[string]any{"type": "block", "address": "https://example.com/list.txt"})
	web.AssertNone(t, "GET", "/info/version")
}

// requireID stands between a tool argument and the record a destructive call
// addresses. mcp-go's RequireInt truncates a JSON number, so before it 12.9
// deleted record 12 and 0.5 revoked session 0.
func TestRequireID(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    map[string]any
		want    int
		wantErr string
	}{
		{"whole float", map[string]any{"id": 12.0}, 12, ""},
		{"zero", map[string]any{"id": 0.0}, 0, ""},
		{"go int", map[string]any{"id": 7}, 7, ""},
		{"numeric string", map[string]any{"id": "12"}, 12, ""},
		{"fraction", map[string]any{"id": 12.9}, 0, "whole number (got 12.9)"},
		{"fraction below one", map[string]any{"id": 0.5}, 0, "whole number"},
		{"fractional string", map[string]any{"id": "12.9"}, 0, "whole number"},
		{"negative", map[string]any{"id": -1.0}, 0, "must not be negative"},
		{"too large", map[string]any{"id": 1e20}, 0, "out of range"},
		{"string that rounds to whole", map[string]any{"id": "12.9999999999999999"}, 0, "whole number"},
		{"large numeric string", map[string]any{"id": "99999999999"}, 0, "out of range"},
		{"not a number", map[string]any{"id": "twelve"}, 0, "must be a whole number"},
		{"boolean", map[string]any{"id": true}, 0, "must be a number"},
		{"null", map[string]any{"id": nil}, 0, "Parameter 'id' is required"},
		{"missing", map[string]any{}, 0, "Parameter 'id' is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var req mcp.CallToolRequest
			req.Params.Arguments = tc.args
			got, err := requireID(req, "id")
			if tc.wantErr == "" {
				if err != nil || got != tc.want {
					t.Errorf("requireID = %d, %v; want %d, nil", got, err, tc.want)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("requireID = %d, %v; want an error containing %q", got, err, tc.wantErr)
			}
		})
	}
}
