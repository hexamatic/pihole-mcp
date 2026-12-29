// Package config loads Pi-hole MCP server configuration from environment variables.
package config

import (
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/hexamatic/pihole-mcp/internal/toolsets"
)

const (
	defaultRequestTimeout = 30 * time.Second
	defaultRateLimit      = 120
	defaultMaxRetries     = 3
	defaultRetryMaxDelay  = 8 * time.Second

	// minAuthTokenLength is the shortest PIHOLE_HTTP_AUTH_TOKEN accepted. A
	// bearer token short enough to guess is worse than no token, because it
	// reads as protection that isn't there. Rejected at startup, where the
	// message can name the variable, rather than silently accepted.
	minAuthTokenLength = 16
)

// defaultAllowedOrigins is the loopback-only allowlist. Matches the
// DNS-rebinding protection prescribed by the MCP 2025-11-25 spec.
var defaultAllowedOrigins = []string{"localhost", "127.0.0.1", "[::1]"}

// Identity advertised to MCP clients during the protocol handshake. These mirror
// the matching fields of server.json, the manifest the MCP Registry publishes,
// so a client that installed us from the registry and a client talking to the
// running process see the same name, blurb and icons.
// TestServerJSONIdentityMatchesConstants fails if the two ever disagree.
const (
	ServerTitle       = "Pi-hole MCP Server"
	ServerDescription = "Manage Pi-hole v6: DNS blocking, domains, clients, query analysis, DHCP, and multi-instance sync."
	ServerWebsiteURL  = "https://github.com/hexamatic/pihole-mcp"
)

// ServerIcon is one entry of the icon set advertised to clients, matching the
// shape of an entry in server.json's "icons" array.
type ServerIcon struct {
	Src      string
	MIMEType string
	Sizes    []string
}

// ServerIcons is the icon set advertised over the protocol and in server.json.
// Raster images come first deliberately: the MCP specification tells clients to
// prefer PNG or JPEG and warns that an SVG may carry executable content, so the
// SVG is offered last as a resolution-independent fallback for clients that
// render it safely.
var ServerIcons = []ServerIcon{
	{Src: assetBaseURL + "logo-256.png", MIMEType: "image/png", Sizes: []string{"256x256"}},
	{Src: assetBaseURL + "logo-120.png", MIMEType: "image/png", Sizes: []string{"120x120"}},
	{Src: assetBaseURL + "logo.svg", MIMEType: "image/svg+xml", Sizes: []string{"any"}},
}

// assetBaseURL is where the icons above are served from. Icons have to be
// fetchable by a client that only has the binary, so they cannot be relative
// paths into the repository.
const assetBaseURL = "https://raw.githubusercontent.com/hexamatic/pihole-mcp/main/assets/"

// InstanceConfig describes a single Pi-hole instance.
type InstanceConfig struct {
	// Name is the instance identifier used in the "instance" tool argument and
	// in aggregated output. "primary" for single-instance setups.
	Name string

	// URL is the base URL of the Pi-hole instance (e.g. "http://192.168.1.2").
	URL string

	// Password is the admin password or application password for the Pi-hole API.
	Password string

	// CustomHeaders are extra headers attached to every request to this
	// instance, including the login and the logout. Used for reverse proxies
	// in front of Pi-hole (Cloudflare Access, Authentik, Authelia, nginx
	// auth_request) that authenticate the server itself, e.g. an
	// Authorization header or a Cloudflare Access service token. Nil when
	// unset.
	CustomHeaders http.Header
}

// Config holds the Pi-hole MCP server configuration.
type Config struct {
	// Instances is the ordered list of configured Pi-hole instances. There is
	// always at least one; Instances[0] is the default.
	Instances []InstanceConfig

	// RequestTimeout is the HTTP request timeout for Pi-hole API calls.
	RequestTimeout time.Duration

	// RateLimit is the per-session request limit per minute for the HTTP/SSE
	// transports, under a per-address ceiling of four times it. Clients on MCP
	// revision 2026-07-28 send no session, so only the ceiling applies to them.
	// 0 disables rate limiting (not recommended on a LAN).
	RateLimit int

	// AllowedOrigins is the Origin/Host allowlist for the HTTP/SSE transports.
	// Defaults to loopback. The special value "*" disables enforcement.
	//
	// This is DNS-rebinding protection, not authentication: both headers are
	// supplied by the client, so any non-browser caller can set them freely.
	// HTTPAuthToken is the access control.
	AllowedOrigins []string

	// HTTPAuthToken is the shared bearer token the HTTP and SSE transports
	// require on every request. Empty (the default) leaves the transports
	// unauthenticated, which is only safe on a loopback bind.
	HTTPAuthToken string

	// TrustedProxies lists the networks whose X-Forwarded-For header the rate
	// limiter believes when working out which client a request came from.
	// Empty (the default) means the header is ignored entirely and the
	// immediate peer address is used.
	TrustedProxies []netip.Prefix

	// MaxRetries is how many times a failed Pi-hole API call is re-attempted
	// after the first try. 0 disables retrying.
	MaxRetries int

	// RetryMaxDelay caps how long a single backoff wait may last.
	RetryMaxDelay time.Duration

	// ReadOnly restricts the server to tools annotated read-only. Every tool
	// that can change Pi-hole is then absent from tools/list and rejected if
	// called anyway, so this is an access control boundary rather than a hint.
	ReadOnly bool

	// Toolsets is the selection of published toolset names to expose. Nil, the
	// default, places no restriction, and so does a selection containing
	// "all". Read-only and toolsets intersect: neither can restore a tool the
	// other removed.
	Toolsets []string

	// TLSSkipVerify disables TLS certificate verification for Pi-hole API
	// connections. Off by default; intended only for instances serving
	// self-signed certificates.
	TLSSkipVerify bool

	// BackupDir, from PIHOLE_BACKUP_DIR, is the only directory the teleporter
	// tools write backups to and import them from. Empty means backups go to
	// the system temp directory by default and may be read from or written to
	// any absolute path.
	BackupDir string
}

// Load reads configuration from environment variables and validates it.
//
// Two mutually-exclusive forms are accepted:
//   - Single instance: PIHOLE_URL + PIHOLE_PASSWORD (named "primary").
//   - Multi instance: PIHOLE_1_URL, PIHOLE_1_PASSWORD, optional PIHOLE_1_NAME,
//     then PIHOLE_2_* and so on. The scan stops at the first missing
//     PIHOLE_<n>_URL, so instance numbers must be contiguous from 1.
//
// Setting both forms, or neither, is an error.
func Load() (*Config, error) {
	cfg := &Config{
		RequestTimeout: defaultRequestTimeout,
		RateLimit:      defaultRateLimit,
		AllowedOrigins: append([]string(nil), defaultAllowedOrigins...),
		MaxRetries:     defaultMaxRetries,
		RetryMaxDelay:  defaultRetryMaxDelay,
	}

	instances, err := loadInstances()
	if err != nil {
		return nil, err
	}
	cfg.Instances = instances

	if v := os.Getenv("PIHOLE_REQUEST_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return nil, fmt.Errorf("PIHOLE_REQUEST_TIMEOUT is not a valid duration: %w", err)
		}
		cfg.RequestTimeout = d
	}

	if v := os.Getenv("PIHOLE_RATE_LIMIT"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return nil, fmt.Errorf("PIHOLE_RATE_LIMIT is not a valid integer: %w", err)
		}
		if n < 0 {
			return nil, fmt.Errorf("PIHOLE_RATE_LIMIT must be >= 0 (got %d)", n)
		}
		cfg.RateLimit = n
	}

	if v, ok := os.LookupEnv("PIHOLE_ALLOWED_ORIGINS"); ok {
		cfg.AllowedOrigins = parseList(v)
		if len(cfg.AllowedOrigins) == 0 {
			return nil, fmt.Errorf("PIHOLE_ALLOWED_ORIGINS must contain at least one entry (or '*' to disable enforcement)")
		}
	}

	token, err := loadAuthToken()
	if err != nil {
		return nil, err
	}
	cfg.HTTPAuthToken = token

	if v := os.Getenv("PIHOLE_TRUSTED_PROXIES"); v != "" {
		proxies, err := parseTrustedProxies(v)
		if err != nil {
			return nil, err
		}
		cfg.TrustedProxies = proxies
	}

	if v := os.Getenv("PIHOLE_MAX_RETRIES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return nil, fmt.Errorf("PIHOLE_MAX_RETRIES is not a valid integer: %w", err)
		}
		if n < 0 {
			return nil, fmt.Errorf("PIHOLE_MAX_RETRIES must be >= 0 (got %d)", n)
		}
		cfg.MaxRetries = n
	}

	if v := os.Getenv("PIHOLE_TLS_SKIP_VERIFY"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("PIHOLE_TLS_SKIP_VERIFY is not a valid boolean (use true or false): %w", err)
		}
		cfg.TLSSkipVerify = b
	}

	if v := os.Getenv("PIHOLE_BACKUP_DIR"); v != "" {
		if !filepath.IsAbs(v) {
			return nil, fmt.Errorf("PIHOLE_BACKUP_DIR must be an absolute path (got %q)", v)
		}
		info, err := os.Stat(v) //nolint:gosec // G703: the operator's own configuration, naming a directory to use
		if err != nil {
			return nil, fmt.Errorf("PIHOLE_BACKUP_DIR: %w", err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("PIHOLE_BACKUP_DIR must be a directory (%s is not)", v)
		}
		cfg.BackupDir = filepath.Clean(v)
	}

	if v := os.Getenv("PIHOLE_READ_ONLY"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return nil, fmt.Errorf("PIHOLE_READ_ONLY is not a valid boolean (use true or false): %w", err)
		}
		cfg.ReadOnly = b
	}

	// An empty value is treated as unset, deliberately, and not as "expose
	// nothing". This is the one place the PIHOLE_ALLOWED_ORIGINS precedent does
	// not transfer: there an empty list means "block everything" and failing
	// loud is the safe answer, whereas here an empty string is simply what a
	// client's first-run form, a compose file or a ConfigMap emits for an
	// optional field somebody left blank. Failing on it would break installs
	// that are asking for the default.
	if v := os.Getenv("PIHOLE_TOOLSETS"); v != "" {
		cfg.Toolsets = parseList(v)
		if err := toolsets.Validate(cfg.Toolsets); err != nil {
			return nil, fmt.Errorf("PIHOLE_TOOLSETS %w", err)
		}
	}

	if v := os.Getenv("PIHOLE_RETRY_MAX_DELAY"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return nil, fmt.Errorf("PIHOLE_RETRY_MAX_DELAY is not a valid duration: %w", err)
		}
		if d <= 0 {
			return nil, fmt.Errorf("PIHOLE_RETRY_MAX_DELAY must be positive (got %s)", d)
		}
		cfg.RetryMaxDelay = d
	}

	return cfg, nil
}

// TimeLocation resolves the display timezone from the TZ environment
// variable (IANA name, e.g. "Australia/Adelaide"). A leading ":" is
// trimmed per POSIX convention. Unset or empty TZ yields time.Local.
//
// Unlike other configuration errors, an unloadable TZ is returned as a
// warning alongside a usable fallback (time.Local) rather than failing
// startup: TZ is an ambient variable often inherited from the host rather
// than set for this server, and Go cannot parse POSIX rule strings (e.g.
// "AEST-10AEDT,M10.1.0,M4.1.0") that are legitimate for other software.
func TimeLocation() (*time.Location, error) {
	tz, ok := os.LookupEnv("TZ")
	if !ok || tz == "" {
		return time.Local, nil
	}
	loc, err := time.LoadLocation(strings.TrimPrefix(tz, ":"))
	if err != nil {
		return time.Local, fmt.Errorf("TZ %q is not a recognised IANA timezone (e.g. \"Australia/Adelaide\"): %w", tz, err)
	}
	return loc, nil
}

// loadInstances resolves the single- or multi-instance environment form.
func loadInstances() ([]InstanceConfig, error) {
	_, singleSet := os.LookupEnv("PIHOLE_URL")
	_, multiSet := os.LookupEnv("PIHOLE_1_URL")

	switch {
	case singleSet && multiSet:
		return nil, fmt.Errorf("set either PIHOLE_URL (single instance) or PIHOLE_1_URL... (multiple instances), not both")
	case singleSet:
		ic, err := loadInstance("PIHOLE", "primary")
		if err != nil {
			return nil, err
		}
		return []InstanceConfig{ic}, nil
	case multiSet:
		return loadNumberedInstances()
	default:
		return nil, fmt.Errorf("PIHOLE_URL (single instance) or PIHOLE_1_URL... (multiple instances) is required")
	}
}

// loadNumberedInstances scans PIHOLE_1_*, PIHOLE_2_*, ... until the first
// missing PIHOLE_<n>_URL.
func loadNumberedInstances() ([]InstanceConfig, error) {
	var instances []InstanceConfig
	seen := make(map[string]bool)
	for i := 1; ; i++ {
		prefix := fmt.Sprintf("PIHOLE_%d", i)
		if _, ok := os.LookupEnv(prefix + "_URL"); !ok {
			break
		}
		defaultName := fmt.Sprintf("instance-%d", i)
		if name := os.Getenv(prefix + "_NAME"); name != "" {
			defaultName = name
		}
		ic, err := loadInstance(prefix, defaultName)
		if err != nil {
			return nil, err
		}
		if err := validateInstanceName(ic.Name); err != nil {
			return nil, fmt.Errorf("%s_NAME %w", prefix, err)
		}
		if seen[ic.Name] {
			return nil, fmt.Errorf("duplicate instance name %q; set a unique %s_NAME", ic.Name, prefix)
		}
		seen[ic.Name] = true
		instances = append(instances, ic)
	}
	if len(instances) == 0 {
		return nil, fmt.Errorf("no Pi-hole instances configured")
	}
	return instances, nil
}

// loadInstance reads <prefix>_URL and <prefix>_PASSWORD into an InstanceConfig.
func loadInstance(prefix, name string) (InstanceConfig, error) {
	rawURL := os.Getenv(prefix + "_URL")
	if rawURL == "" {
		return InstanceConfig{}, fmt.Errorf("%s_URL is required and must not be empty", prefix)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		// url.Parse quotes the whole input in its error, credentials and all.
		return InstanceConfig{}, fmt.Errorf("%s_URL is not a valid URL (%q)", prefix, RedactURL(rawURL))
	}
	// url.Parse accepts almost anything, so a bare host or a typo in the scheme
	// used to be carried all the way to the first tool call and surface there as
	// an opaque transport error. Reject it at startup, where the message can name
	// the variable.
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Host == "" {
			return InstanceConfig{}, fmt.Errorf("%s_URL must include a host, for example http://192.168.1.2 (got %q)", prefix, RedactURL(rawURL))
		}
		// An @ after the host means a password with an unescaped / or ?
		// ended the authority early: "http://admin:123/ss@pi.hole" parses
		// as host admin:123, so the server would connect there, and the
		// transport error would print the whole URL, password included.
		if strings.Contains(rawURL, "@") && (u.User == nil || atAfterHost(u)) {
			return InstanceConfig{}, fmt.Errorf("%s_URL has an @ after the host, so part of it would be read as the host (got %q). "+
				"If a password in the URL contains / ? # or @, percent-encode them as %%2F %%3F %%23 %%40", prefix, RedactURL(rawURL))
		}
	case "":
		return InstanceConfig{}, fmt.Errorf("%s_URL must start with http:// or https://, for example http://192.168.1.2 (got %q)", prefix, RedactURL(rawURL))
	default:
		return InstanceConfig{}, fmt.Errorf("%s_URL has scheme %q, but only http and https are supported. If that is a host and port, add the scheme: http://%s", prefix, u.Scheme, RedactURL(rawURL))
	}
	pw, ok := os.LookupEnv(prefix + "_PASSWORD")
	if !ok {
		return InstanceConfig{}, fmt.Errorf("%s_PASSWORD is required (set to empty string for no-password Pi-hole instances)", prefix)
	}
	headers, source, err := loadCustomHeaders(prefix)
	if err != nil {
		return InstanceConfig{}, err
	}
	// net/http turns credentials in the URL into an Authorization header only
	// when the request has none, so a custom one would silently replace them on
	// every request, the login and the logout included.
	if u.User != nil && headers.Get("Authorization") != "" {
		return InstanceConfig{}, fmt.Errorf("%s_URL carries credentials and %s sets Authorization, which would replace them "+
			"on every request; keep the credentials in one place", prefix, source)
	}
	return InstanceConfig{Name: name, URL: rawURL, Password: pw, CustomHeaders: headers}, nil
}

// loadCustomHeaders reads <prefix>_CUSTOM_HEADERS, or <prefix>_CUSTOM_HEADERS_FILE
// when the inline variable is unset, into an http.Header: the single instance
// reads "PIHOLE_CUSTOM_HEADERS" and "PIHOLE_CUSTOM_HEADERS_FILE"; a numbered
// instance reads "PIHOLE_<n>_CUSTOM_HEADERS" and "PIHOLE_<n>_CUSTOM_HEADERS_FILE".
// Entries are "Name: value" pairs, one per line (a line break, or the two
// characters \n), because a value may itself contain semicolons or colons, as
// a cookie or a Basic-auth credential does; only the first colon separates
// name from value. Errors name the variable, the
// line and the reason, never the line's contents, which are credentials. The
// second result names the variable the headers came from, for later errors.
func loadCustomHeaders(prefix string) (http.Header, string, error) {
	inline, inlineSet := os.LookupEnv(prefix + "_CUSTOM_HEADERS")
	path, pathSet := os.LookupEnv(prefix + "_CUSTOM_HEADERS_FILE")
	if inlineSet && pathSet {
		return nil, "", fmt.Errorf("set either %s_CUSTOM_HEADERS or %s_CUSTOM_HEADERS_FILE, not both", prefix, prefix)
	}
	var raw, source string
	escaped := false
	switch {
	case pathSet:
		content, err := os.ReadFile(path) //nolint:gosec // G304: reading the operator-nominated header file is the point of this variable
		if err != nil {
			return nil, "", fmt.Errorf("%s_CUSTOM_HEADERS_FILE %q could not be read: %w", prefix, path, err)
		}
		// Windows Notepad starts a UTF-8 file with a byte-order mark, which
		// would otherwise be read as part of the first header's name.
		raw = strings.TrimPrefix(string(content), "\ufeff")
		source = prefix + "_CUSTOM_HEADERS_FILE"
		if strings.TrimSpace(raw) == "" {
			return nil, "", fmt.Errorf("%s_CUSTOM_HEADERS_FILE %q is empty; write the headers to it or unset the variable", prefix, path)
		}
	case inlineSet:
		raw = inline
		source = prefix + "_CUSTOM_HEADERS"
		escaped = true
	default:
		return nil, "", nil
	}

	header := http.Header{}
	firstLine := map[string]int{}
	for i, line := range headerLines(raw, escaped) {
		n := i + 1
		// Only spaces and tabs are trimmed. Any control character at either
		// end, a CR that is not part of a CRLF line end included, stays for
		// the check below to refuse, rather than being dropped from the value
		// without a word.
		line = strings.Trim(line, " \t")
		if line == "" {
			continue
		}
		name, value, found := strings.Cut(line, ":")
		name = strings.Trim(name, " \t")
		value = strings.Trim(value, " \t")
		if !found || name == "" {
			return nil, "", fmt.Errorf("%s line %d is not a \"Name: value\" pair", source, n)
		}
		if !validHeaderName(name) {
			return nil, "", fmt.Errorf("%s line %d has an invalid header name: ASCII letters, digits and !#$%%&'*+-.^_`|~ only", source, n)
		}
		if value == "" {
			return nil, "", fmt.Errorf("%s line %d has nothing after the colon. A proxy credential is never empty, "+
				"so this is usually a shell variable that was not set", source, n)
		}
		if hasControlChar(value) {
			return nil, "", fmt.Errorf("%s line %d has a control character in its value", source, n)
		}
		key := http.CanonicalHeaderKey(name)
		for _, managed := range managedHeaders {
			if strings.EqualFold(name, managed) {
				return nil, "", fmt.Errorf("%s line %d cannot set %s; it is managed by the server", source, n, managed)
			}
		}
		// A repeated name would keep only the last value, so a credential on
		// the first line would be dropped without a word.
		if first, repeated := firstLine[key]; repeated {
			return nil, "", fmt.Errorf("%s line %d sets %s again (it is already set on line %d); give each header once", source, n, key, first)
		}
		firstLine[key] = n
		header.Set(key, value)
	}
	if len(header) == 0 {
		return nil, "", nil
	}
	return header, source, nil
}

// headerLines splits custom headers into lines at a line feed or a CRLF and,
// when escaped is set, at the two characters \n. The variable sets escaped,
// for the places a setting takes a single line: an MCP Registry install form,
// docker --env-file, systemd. A file is read with real line breaks only, so a
// value that contains a backslash followed by n goes there.
//
// It reads raw once, left to right, and changes nothing in it. Rewriting the
// text in steps instead (decoding \n, then folding CRLF) let one step build a
// separator out of what another left, and a CR before the two characters \n
// vanished from the value rather than being refused.
func headerLines(raw string, escaped bool) []string {
	var lines []string
	start := 0
	for i := 0; i < len(raw); {
		width := 0
		switch {
		case raw[i] == '\n':
			width = 1
		case raw[i] == '\r' && i+1 < len(raw) && raw[i+1] == '\n':
			width = 2
		case escaped && raw[i] == '\\' && i+1 < len(raw) && raw[i+1] == 'n':
			width = 2
		}
		if width == 0 {
			i++
			continue
		}
		lines = append(lines, raw[start:i])
		i += width
		start = i
	}
	return append(lines, raw[start:])
}

// managedHeaders are refused in custom headers:
//   - Host, Content-Length, Connection, Content-Type and Transfer-Encoding
//     belong to the transport or the request body;
//   - Upgrade is refused by Go's HTTP/2 client before the request is sent, so
//     every request over HTTPS to a proxy that negotiates HTTP/2 would fail;
//   - Go leaves out a Trailer set by hand over HTTP/1.1, and Keep-Alive and
//     Proxy-Connection over HTTP/2, so the proxy would never see them while
//     -check listed them as sent;
//   - Go only decompresses a gzip reply when it added Accept-Encoding itself;
//   - the transport treats a request carrying an idempotency key as safe to
//     resend, which would silently replay a write after a dropped connection;
//   - X-FTL-SID is set per request from the login session.
var managedHeaders = []string{
	"Host",
	"Content-Length",
	"Connection",
	"Content-Type",
	"Transfer-Encoding",
	"Upgrade",
	"Trailer",
	"Keep-Alive",
	"Proxy-Connection",
	"Accept-Encoding",
	"Idempotency-Key",
	"X-Idempotency-Key",
	"X-FTL-SID",
}

// validHeaderName reports whether name is a valid RFC 9110 header name: a
// non-empty run of ASCII token characters only. Unicode letters are refused,
// because the HTTP library rejects a request whose header name carries one.
func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		if !isTokenChar(name[i]) {
			return false
		}
	}
	return true
}

func isTokenChar(b byte) bool {
	switch {
	case 'a' <= b && b <= 'z', 'A' <= b && b <= 'Z', '0' <= b && b <= '9':
		return true
	}
	return strings.IndexByte("!#$%&'*+-.^_`|~", b) >= 0
}

func hasControlChar(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// parseList splits a comma-separated environment value, trimming each entry and
// dropping empties.
func parseList(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		s := strings.TrimSpace(p)
		if s == "" {
			continue
		}
		out = append(out, s)
	}
	return out
}

// loadAuthToken resolves the shared bearer token for the HTTP and SSE
// transports from PIHOLE_HTTP_AUTH_TOKEN or PIHOLE_HTTP_AUTH_TOKEN_FILE.
//
// The file form exists because an environment variable set on the command line
// is visible in `ps` to every user on the host, and container platforms mount
// secrets as files. Surrounding whitespace is stripped from both forms: a file
// written by `echo` ends in a newline, and a trailing space in an exported
// variable is never intentional.
//
// An empty value is treated as "not set" rather than "empty token", so a
// misconfigured secret mount cannot silently disable authentication while
// looking configured.
func loadAuthToken() (string, error) {
	inline, inlineSet := os.LookupEnv("PIHOLE_HTTP_AUTH_TOKEN")
	path, pathSet := os.LookupEnv("PIHOLE_HTTP_AUTH_TOKEN_FILE")
	inline, path = strings.TrimSpace(inline), strings.TrimSpace(path)
	inlineSet, pathSet = inlineSet && inline != "", pathSet && path != ""

	switch {
	case inlineSet && pathSet:
		return "", fmt.Errorf("set either PIHOLE_HTTP_AUTH_TOKEN or PIHOLE_HTTP_AUTH_TOKEN_FILE, not both")
	case pathSet:
		raw, err := os.ReadFile(path) //nolint:gosec // G304: reading the operator-nominated secret file is the point of this variable
		if err != nil {
			return "", fmt.Errorf("PIHOLE_HTTP_AUTH_TOKEN_FILE %q could not be read: %w", path, err)
		}
		token := strings.TrimSpace(string(raw))
		if token == "" {
			return "", fmt.Errorf("PIHOLE_HTTP_AUTH_TOKEN_FILE %q is empty; write the token to it or unset the variable", path)
		}
		return token, validateAuthToken(token, "PIHOLE_HTTP_AUTH_TOKEN_FILE "+path)
	case inlineSet:
		return inline, validateAuthToken(inline, "PIHOLE_HTTP_AUTH_TOKEN")
	default:
		return "", nil
	}
}

// validateAuthToken rejects a token short enough to be guessed. source names
// the variable or file the value came from so the message is actionable.
func validateAuthToken(token, source string) error {
	if len(token) < minAuthTokenLength {
		return fmt.Errorf("%s must be at least %d characters (got %d); generate one with: openssl rand -base64 32",
			source, minAuthTokenLength, len(token))
	}
	return nil
}

// parseTrustedProxies parses a comma-separated list of CIDR blocks and bare IP
// addresses into prefixes. A bare address becomes a single-host prefix.
//
// Nothing is trusted by default. X-Forwarded-For is client-supplied, so a
// server that believes it unconditionally lets any caller pick its own
// rate-limit bucket; the header is only consulted when the immediate peer is
// one of these.
func parseTrustedProxies(raw string) ([]netip.Prefix, error) {
	parts := strings.Split(raw, ",")
	out := make([]netip.Prefix, 0, len(parts))
	for _, p := range parts {
		entry := strings.TrimSpace(p)
		if entry == "" {
			continue
		}
		if strings.Contains(entry, "/") {
			prefix, err := netip.ParsePrefix(entry)
			if err != nil {
				return nil, fmt.Errorf("PIHOLE_TRUSTED_PROXIES entry %q is not a valid CIDR block: %w", entry, err)
			}
			out = append(out, prefix.Masked())
			continue
		}
		addr, err := netip.ParseAddr(entry)
		if err != nil {
			return nil, fmt.Errorf("PIHOLE_TRUSTED_PROXIES entry %q is not a valid IP address or CIDR block (for example 10.0.0.0/8 or 192.168.1.5): %w", entry, err)
		}
		addr = addr.Unmap()
		out = append(out, netip.PrefixFrom(addr, addr.BitLen()))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("PIHOLE_TRUSTED_PROXIES must contain at least one IP address or CIDR block, or be unset")
	}
	return out, nil
}

// RedactURL hides the credentials in a URL such as http://user:secret@host,
// which a Pi-hole behind a reverse proxy with basic authentication needs, so
// the URL can be printed. Error messages, -check output and logs all print
// the configured URL, and used to print the password with it.
func RedactURL(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.User != nil && !atAfterHost(u) {
		return u.Redacted()
	}
	// Unparseable, parsed without seeing the userinfo (no scheme), or with an
	// @ after the host: hide everything before the last @ all the same.
	at := strings.LastIndex(raw, "@")
	if at < 0 {
		return raw
	}
	// Keep the scheme only when it is http or https at the very start. With
	// the scheme left off, "admin:pass://word@pi.hole" has a "://" inside
	// the password, and keeping everything up to it would print "pass".
	start := 0
	for _, scheme := range []string{"http://", "https://"} {
		if len(raw) >= len(scheme) && strings.EqualFold(raw[:len(scheme)], scheme) && len(scheme) <= at {
			start = len(scheme)
		}
	}
	// Everything up to the last @ is hidden, even when a / ? or # comes
	// before it. A password may contain those characters unescaped, and then
	// url.Parse either fails or reads part of the password as the host, so
	// the only safe reading is the one that hides the most. A URL with an @
	// in its path loses its host from the display, which costs nothing.
	return raw[:start] + "xxxxx" + raw[at:]
}

// atAfterHost reports whether a literal @ follows the host, in the path,
// query or fragment as written. A percent-encoded one (%40) is part of a path
// such as a reverse proxy's prefix, and is not counted.
func atAfterHost(u *url.URL) bool {
	return strings.Contains(u.EscapedPath()+"?"+u.RawQuery+"#"+u.EscapedFragment(), "@")
}

// reservedInstanceNames cannot name an instance. "all" is what the instance
// argument uses for every instance at once, so an instance called that could
// never be addressed on its own. The rest are the first segment of a resource
// template: an instance called "clients" would publish pihole://clients/status,
// which pihole://clients/{client} also matches.
var reservedInstanceNames = []string{"all", "clients", "domains", "lists", "instances", "status", "summary"}

// maxInstanceNameLen bounds an instance name, which appears in every result
// labelled with its instance and in its resource URIs.
const maxInstanceNameLen = 64

// validateInstanceName rejects a PIHOLE_<n>_NAME that cannot work. Anything
// else is accepted, spaces included: names are escaped where they appear in
// resource URIs, and an existing configuration with a name such as
// "Living Room" keeps working.
func validateInstanceName(name string) error {
	for _, r := range reservedInstanceNames {
		if strings.EqualFold(name, r) {
			return fmt.Errorf("%q is reserved: %q addresses every instance at once or begins a resource URI. Choose another name", name, r)
		}
	}
	if len(name) > maxInstanceNameLen {
		return fmt.Errorf("is %d characters long; the limit is %d", len(name), maxInstanceNameLen)
	}
	if strings.TrimSpace(name) != name {
		return fmt.Errorf("%q starts or ends with a space", name)
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return fmt.Errorf("%q contains a control character", name)
		}
	}
	return nil
}
