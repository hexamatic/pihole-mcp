package tools

import (
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/mark3labs/mcp-go/mcp"
)

// Length caps for user-supplied free-form strings. Sized to match upstream
// Pi-hole/DNS expectations rather than guesses — keep them in sync with the
// API server's own limits if those change.
const (
	maxDomainLength  = 253  // RFC 1035: total length of a domain name in dotted form
	maxLabelLength   = 63   // RFC 1035: per-label length
	maxCommentLength = 1024 // Pi-hole-side comment field is "TEXT" but kept sane
	maxNameLength    = 255  // generic free-form name (groups, etc.)
	maxConfigPathLen = 256  // dotted config paths like dns.upstreams
	maxRegexLength   = 1024 // regex denylist rules: an alternation is easily longer than a name

	// maxTeleporterFileSize caps a teleporter import upload at FTL's own
	// limit (MAXFILESIZE in src/api/teleporter.c, 50 MiB in v6.7 and v6.8).
	// It used to be 512 MiB, which let a file FTL was always going to refuse
	// be read into memory and uploaded first. A real export is a few MB.
	maxTeleporterFileSize = 50 * 1024 * 1024 // 50 MiB
)

// validateDomainName returns nil if s is acceptable as a Pi-hole denylist or
// allowlist rule of the given kind ("exact" or "regex"). The two kinds have
// almost nothing in common, and validating a regex as a DNS name rejected the
// most ordinary blocklist rules there are: an anchored suffix match needs '$'
// and an alternation needs '|', both of which the exact rules treat as shell
// metacharacters. Pi-hole accepts them.
//
// Anything that is not "regex" is validated as an exact name, so a missing or
// unexpected kind gets the stricter of the two checks.
func validateDomainName(s, kind string) error {
	if kind == "regex" {
		return validateDomainRegex(s)
	}
	return validateExactDomain(s)
}

// validateDomainRegex returns nil if s is a usable regular expression for a
// Pi-hole regex rule. Pi-hole compiles it server-side and rejects what it
// cannot parse, so this only catches the same class earlier and keeps out the
// characters that cannot travel in a URL path at all.
func validateDomainRegex(s string) error {
	if s == "" {
		return fmt.Errorf("must not be empty")
	}
	if len(s) > maxRegexLength {
		return fmt.Errorf("must be at most %d characters (got %d)", maxRegexLength, len(s))
	}
	if !utf8.ValidString(s) {
		return fmt.Errorf("must be valid UTF-8")
	}
	if strings.ContainsAny(s, "\t\r\n\x00") {
		return fmt.Errorf("must not contain control characters or NUL bytes")
	}
	// Go's regexp is RE2, which has no backreferences, and Pi-hole's engine
	// does: FTL v6.7 accepted ^(zzz)\1\.example\.com$ and rejected a
	// reference to a group that does not exist. Compiling here would refuse a
	// rule Pi-hole would have taken, with no way round it, so a pattern
	// carrying one is left for Pi-hole to judge. Pi-hole also rejects a few
	// things RE2 accepts, such as \p{L}, a named group, and a repeat count
	// over 255; all of those fail loudly at the API, which is the tolerable
	// direction for the two engines to disagree in.
	if hasBackreference(s) {
		return nil
	}
	if _, err := regexp.Compile(s); err != nil {
		return fmt.Errorf("is not a valid regular expression: %w", err)
	}
	return nil
}

// hasBackreference reports whether s contains a \1 to \9 escape. An escaped
// backslash consumes the character after it, so \\1 is a literal backslash
// followed by a digit rather than a reference.
func hasBackreference(s string) bool {
	for i := 0; i < len(s)-1; i++ {
		if s[i] != '\\' {
			continue
		}
		if s[i+1] >= '1' && s[i+1] <= '9' {
			return true
		}
		i++ // skip the escaped character
	}
	return false
}

// validateExactDomain returns nil if s looks like a syntactically valid DNS
// name as Pi-hole's exact denylists would accept it. We accept a leading "*."
// wildcard label as a single label for convenience because gravity-style
// entries often use it.
//
// The check is intentionally permissive: Pi-hole performs its own validation
// server-side, and rejecting too aggressively would surface false negatives
// for legitimate hostnames. We only reject inputs that cannot possibly
// represent a DNS name.
func validateExactDomain(s string) error {
	if s == "" {
		return fmt.Errorf("must not be empty")
	}
	if len(s) > maxDomainLength {
		return fmt.Errorf("must be at most %d characters (got %d)", maxDomainLength, len(s))
	}
	if !utf8.ValidString(s) {
		return fmt.Errorf("must be valid UTF-8")
	}
	if strings.ContainsAny(s, " \t\r\n\x00") {
		return fmt.Errorf("must not contain whitespace or NUL bytes")
	}
	// Reject quote and shell metacharacters that have no business being in a
	// DNS name — defends against accidental command-injection-shaped payloads
	// being forwarded to the Pi-hole API.
	if strings.ContainsAny(s, "'\";`$<>|&") {
		return fmt.Errorf("must not contain shell metacharacters")
	}

	labels := strings.Split(s, ".")
	for i, label := range labels {
		// Allow a leading "*" wildcard label as a single character.
		if i == 0 && label == "*" {
			continue
		}
		if label == "" {
			return fmt.Errorf("must not contain empty labels (consecutive dots)")
		}
		if len(label) > maxLabelLength {
			return fmt.Errorf("label %q exceeds %d characters", label, maxLabelLength)
		}
	}
	return nil
}

// validateURL returns nil if s parses as an HTTP/HTTPS or file URL with a
// non-empty host or path. Pi-hole list URLs accept http, https, and file
// schemes; anything else is almost always a typo.
func validateURL(s string) error {
	if s == "" {
		return fmt.Errorf("must not be empty")
	}
	if !utf8.ValidString(s) {
		return fmt.Errorf("must be valid UTF-8")
	}
	if strings.ContainsAny(s, " \t\r\n\x00") {
		return fmt.Errorf("must not contain whitespace or NUL bytes")
	}
	u, err := url.Parse(s)
	if err != nil {
		return fmt.Errorf("not a valid URL: %w", err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Host == "" {
			return fmt.Errorf("http(s) URLs must include a host")
		}
	case "file":
		if u.Path == "" {
			return fmt.Errorf("file URLs must include a path")
		}
	case "":
		return fmt.Errorf("must include a scheme (http, https, or file)")
	default:
		return fmt.Errorf("unsupported scheme %q (expected http, https, or file)", u.Scheme)
	}
	return nil
}

// validateMaxLength returns nil if len(s) <= maxRunes (counted in UTF-8
// runes, not bytes). name is the human-readable field name surfaced in the
// error message.
func validateMaxLength(name, s string, maxRunes int) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("%s must be valid UTF-8", name)
	}
	n := utf8.RuneCountInString(s)
	if n > maxRunes {
		return fmt.Errorf("%s must be at most %d characters (got %d)", name, maxRunes, n)
	}
	return nil
}

// validateIntRange returns nil if v is within [minVal, maxVal] inclusive.
func validateIntRange(name string, v, minVal, maxVal int) error {
	if v < minVal || v > maxVal {
		return fmt.Errorf("%s must be between %d and %d (got %d)", name, minVal, maxVal, v)
	}
	return nil
}

// The values the type and kind parameters may take. They go into the request
// path or query, so any other value addressed something else: a type of
// "deny/regex" stored an exact-match rule as a regex while the tool reported
// the exact one, and an approval prompt showed one entry while another changed.
var (
	domainTypes = []string{"allow", "deny"}
	domainKinds = []string{"exact", "regex"}
	listTypes   = []string{"allow", "block"}
)

// checkEnum returns an error naming the allowed values when v is not one of
// them.
func checkEnum(name, v string, allowed []string) error {
	for _, a := range allowed {
		if v == a {
			return nil
		}
	}
	return fmt.Errorf("%s must be one of %s (got %q)", name, strings.Join(allowed, ", "), v)
}

// checkDomainTypeKind validates a domain rule's type and kind.
func checkDomainTypeKind(t, k string) error {
	if err := checkEnum("type", t, domainTypes); err != nil {
		return err
	}
	return checkEnum("kind", k, domainKinds)
}

// argText renders a tool argument for an error message: a string quoted, so
// an empty or blank one is visible, and anything else as JSON would print it.
func argText(v any) string {
	if s, ok := v.(string); ok {
		return strconv.Quote(s)
	}
	return fmt.Sprint(v)
}

// wholeNumberArg reads an optional whole-number argument. given is false when
// the argument is absent or JSON null, which some clients send for an
// optional argument they were not given.
//
// mcp-go's GetInt and RequireInt truncate a JSON number toward zero, so 12.9
// read as 12 and -0.5 as 0. Where the number names a record, that addressed
// one the caller never named, and input schema validation is off (see
// internal/server), so nothing upstream catches it. A number given as a
// string is accepted, as RequireInt accepted it, but held to the same rule.
func wholeNumberArg(req mcp.CallToolRequest, key string) (n int, given bool, err error) {
	raw, ok := req.GetArguments()[key]
	if !ok || raw == nil {
		return 0, false, nil
	}
	var f float64
	switch v := raw.(type) {
	case float64:
		f = v
	case int:
		f = float64(v)
	case string:
		// Parsed as an integer, as RequireInt did: through a float,
		// "12.9999999999999999" rounds to 13 and passes as whole.
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return 0, true, fmt.Errorf("%s must be a whole number (got %s)", key, argText(raw))
		}
		f = float64(n)
	default:
		return 0, true, fmt.Errorf("%s must be a number (got %s)", key, argText(raw))
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f != math.Trunc(f) {
		return 0, true, fmt.Errorf("%s must be a whole number (got %s)", key, argText(raw))
	}
	if math.Abs(f) > math.MaxInt32 {
		return 0, true, fmt.Errorf("%s is out of range (got %s)", key, argText(raw))
	}
	return int(f), true, nil
}

// boolArg reads an optional true-or-false argument, which is def when the
// argument is absent or JSON null.
//
// mcp-go's GetBool returns the default for any value it cannot read, and its
// RequireBool reads any number but 0 as true. Input schema validation is off
// (see internal/server), so a flag given as "no" did whatever its default
// said, and where the default is true that widened what a tool changed. A
// string strconv.ParseBool reads is accepted, as both accepted it. A number
// is not: JSON decoding has already rounded it, so 0.99999999999999999
// arrives as exactly 1.
func boolArg(req mcp.CallToolRequest, key string, def bool) (bool, error) {
	raw, ok := req.GetArguments()[key]
	if !ok || raw == nil {
		return def, nil
	}
	return parseBoolArg(key, raw)
}

// requireBoolArg reads a true-or-false argument the caller must give.
func requireBoolArg(req mcp.CallToolRequest, key string) (bool, error) {
	raw, ok := req.GetArguments()[key]
	if !ok || raw == nil {
		return false, fmt.Errorf("Parameter '%s' is required (true or false)", key) //nolint:staticcheck // user-facing tool error text, not a Go error convention
	}
	return parseBoolArg(key, raw)
}

func parseBoolArg(key string, raw any) (bool, error) {
	switch v := raw.(type) {
	case bool:
		return v, nil
	case string:
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			return b, nil
		}
	}
	return false, fmt.Errorf("%s must be true or false (got %s)", key, argText(raw))
}

// requireID reads the record ID a destructive tool acts on: a whole number,
// 0 or more. Use it in place of RequireInt for any ID that goes into a
// request, and surface its error, which says what was wrong with the value.
func requireID(req mcp.CallToolRequest, key string) (int, error) {
	id, given, err := wholeNumberArg(req, key)
	if err != nil {
		return 0, err
	}
	if !given {
		return 0, fmt.Errorf("Parameter '%s' is required", key) //nolint:staticcheck // user-facing tool error text, not a Go error convention
	}
	if id < 0 {
		return 0, fmt.Errorf("%s must not be negative (got %d)", key, id)
	}
	return id, nil
}
