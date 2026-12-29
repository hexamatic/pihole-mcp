package pihole

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Client is an HTTP client for the Pi-hole v6 REST API.
// It handles session-based authentication transparently.
type Client struct {
	name     string
	baseURL  string
	password string
	// customHeaders are attached to every request, including the login and
	// the logout, for reverse proxies in front of Pi-hole that authenticate
	// the server.
	customHeaders http.Header
	httpClient    *http.Client
	retry         RetryPolicy
	// restartWait bounds AwaitRestart; zero means restartWaitTimeout.
	restartWait time.Duration
	// locks serialises this server's read-then-write sequences (locks.go).
	locks keyedMutex
	mu    sync.RWMutex
	sid   string
	// sidIssued is when sid was issued. Guarded by mu.
	sidIssued time.Time
	// abandoned records the sessions left live on Pi-hole after an
	// unconfirmed logout (see reserveAbandoned). Guarded by mu.
	abandoned []abandonedSession
}

// Option configures the Pi-hole client.
type Option func(*Client)

// WithName sets a human-readable instance name used for log and error
// attribution when multiple Pi-holes are configured.
func WithName(name string) Option {
	return func(c *Client) {
		c.name = name
	}
}

// Name returns the configured instance name (empty for single-instance setups
// created without WithName).
func (c *Client) Name() string {
	return c.name
}

// WithTimeout sets the HTTP request timeout.
func WithTimeout(d time.Duration) Option {
	return func(c *Client) {
		c.httpClient.Timeout = d
	}
}

// WithTLSSkipVerify disables TLS certificate verification. An explicit
// opt-in for Pi-hole instances serving self-signed certificates; it has
// no effect on plain-HTTP instances.
func WithTLSSkipVerify(skip bool) Option {
	return func(c *Client) {
		if !skip {
			return
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = &tls.Config{
			InsecureSkipVerify: true, //nolint:gosec // explicit user opt-in for self-signed certificates
		}
		c.httpClient.Transport = &noRedirectTransport{base: transport}
	}
}

// WithCustomHeaders sets headers attached to every request to this instance,
// including the login and the logout. Used for reverse proxies (Cloudflare
// Access, Authentik, Authelia, nginx auth_request) that authenticate the
// server in front of Pi-hole.
func WithCustomHeaders(h http.Header) Option {
	return func(c *Client) {
		if len(h) == 0 {
			return
		}
		c.customHeaders = h.Clone()
	}
}

// applyCustomHeaders attaches the custom headers for a reverse proxy in
// front of Pi-hole to a request the client builds itself, the login and the
// logout included, so the proxy lets every request through, not only the ones
// the API paths send.
func (c *Client) applyCustomHeaders(h http.Header) {
	for name, values := range c.customHeaders {
		for _, v := range values {
			h.Add(name, v)
		}
	}
}

// WithHTTPClient sets a custom HTTP client (useful for testing).
func WithHTTPClient(hc *http.Client) Option {
	return func(c *Client) {
		c.httpClient = hc
	}
}

// RedirectError is returned when Pi-hole, or something in front of it,
// answers with a redirect.
type RedirectError struct {
	// Location is where the reply pointed, with any credentials hidden, or
	// "" when it could not be read.
	Location string
	// Base is the address to set PIHOLE_URL to: Location up to its /api
	// path. "" when Location is not under one, as for a sign-in page.
	Base string
	// Upgrade is set when the redirect moves the same host from http to
	// https, as a proxy's automatic HTTPS does.
	Upgrade bool
	// Downgrade is set when the redirect moves from https to http.
	Downgrade bool
	// OtherOrigin is set when Location is on another host, or on another
	// port of the same host, than the request.
	OtherOrigin bool
}

// proxyCredentialsAdvice ends the errors for a reply that an authenticating
// proxy in front of Pi-hole gave instead of Pi-hole.
const proxyCredentialsAdvice = "give this server credentials the proxy accepts instead: user:password in PIHOLE_URL " +
	"for HTTP Basic, or PIHOLE_CUSTOM_HEADERS for anything else, such as a Cloudflare Access service token " +
	"(PIHOLE_<n>_URL or PIHOLE_<n>_CUSTOM_HEADERS for a numbered instance)"

func (e *RedirectError) Error() string {
	const follow = "this server does not follow redirects"
	switch {
	case e.Location == "":
		return "pi-hole's address answered with a redirect to an address that could not be read; " + follow +
			", so set PIHOLE_URL to Pi-hole's own address"
	case e.Upgrade:
		return fmt.Sprintf("pi-hole's address redirects from http to https; set PIHOLE_URL to %s, since %s. "+
			"Until then every request, the login included, goes out unencrypted before it is redirected", e.Base, follow)
	case e.Base != "" && e.Downgrade:
		return fmt.Sprintf("pi-hole's address redirected from https to http, to %s, and %s. Setting PIHOLE_URL "+
			"to %s would send the Pi-hole password and any custom headers unencrypted, so find out why the https "+
			"address redirects before you do", e.Location, follow, e.Base)
	case e.Base != "" && e.OtherOrigin:
		// Every login sends the password, and every request the custom
		// headers, to PIHOLE_URL, so another origin must not be taken on trust.
		return fmt.Sprintf("pi-hole's address redirected to %s, on another host or port. If that is your Pi-hole, "+
			"set PIHOLE_URL to %s, since %s; check first, because the Pi-hole password and any custom headers "+
			"go to PIHOLE_URL with every login", e.Location, e.Base, follow)
	case e.Base != "":
		return fmt.Sprintf("pi-hole's address redirected to %s; set PIHOLE_URL to %s, since %s", e.Location, e.Base, follow)
	default:
		return fmt.Sprintf("pi-hole's address redirected to %s, which is not Pi-hole's API: probably a sign-in page "+
			"or another service in front of it. This server needs the API itself, and %s, "+
			"so set PIHOLE_URL to an address that reaches Pi-hole without redirecting. If an authenticating proxy "+
			"sent it there, %s", e.Location, follow, proxyCredentialsAdvice)
	}
}

// WebPageError is returned when the reply is a web page. Pi-hole's API never
// answers with HTML, so a page is something in front of it answering instead,
// most often an authenticating proxy's sign-in page served without a
// redirect. Reading it as Pi-hole's reply reported success for a change that
// never reached Pi-hole, and a gravity rebuild that never started.
type WebPageError struct{ Status int }

func (e *WebPageError) Error() string {
	return fmt.Sprintf("pi-hole's address answered with a web page (HTTP %d), which is not Pi-hole's API: probably "+
		"a sign-in page or another service in front of it. Set PIHOLE_URL to an address that reaches Pi-hole's API, "+
		"or, if an authenticating proxy served the page, %s", e.Status, proxyCredentialsAdvice)
}

// isWebPage reports whether a reply is labelled as an HTML page. FTL labels
// its 204, for a deletion or a logout, text/html (FTL v6.9.1), so a 204 is
// never one. Any other success labelled HTML is, even an empty one: FTL
// answers every other request with JSON, a stream or a file.
func isWebPage(resp *http.Response) bool {
	if resp.StatusCode == http.StatusNoContent {
		return false
	}
	contentType := resp.Header.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		// "text/html; charset" fails to parse, and is a page all the same.
		before, _, _ := strings.Cut(contentType, ";")
		mediaType = strings.ToLower(strings.TrimSpace(before))
	}
	return mediaType == "text/html" || mediaType == "application/xhtml+xml"
}

// newRedirectError describes a redirect from the request URL from to loc,
// with credentials and query left out. apiRoot is the path of PIHOLE_URL's
// API root, such as "/api" or "/pihole/api", or "" when it is not known.
func newRedirectError(from *url.URL, loc, apiRoot string) *RedirectError {
	to, err := from.Parse(loc)
	// Only an http or https address with a host is shown. A malformed one,
	// such as "http:user:secret@host", parses as opaque text that User does
	// not cover, so printing it would print the credentials.
	if err != nil || to.Opaque != "" || to.Host == "" || (to.Scheme != "http" && to.Scheme != "https") {
		return &RedirectError{}
	}
	to.User = nil
	to.RawQuery = ""
	to.Fragment = ""
	e := &RedirectError{Location: to.String()}
	// Where the redirect kept the endpoint the request was for, Pi-hole's
	// address is whatever comes before it. A proxy prefix can itself hold
	// "/api/", so the first one is only the fallback.
	i := -1
	if endpoint, ok := strings.CutPrefix(from.Path, apiRoot); ok && apiRoot != "" {
		if tail := "/api" + endpoint; strings.HasSuffix(to.Path, tail) {
			i = len(to.Path) - len(tail)
		}
	}
	if i < 0 {
		i = strings.Index(to.Path, "/api/")
	}
	if i < 0 && strings.HasSuffix(to.Path, "/api") {
		i = len(to.Path) - len("/api")
	}
	if i >= 0 {
		base := *to
		base.Path, base.RawPath = to.Path[:i], ""
		e.Base = base.String()
		sameHost := strings.EqualFold(from.Hostname(), to.Hostname())
		// A move to https is an upgrade when it keeps the port, as a server
		// does for plain http sent to its TLS port, or goes from http's usual
		// port to https's. To any other port it may be another service on the
		// same host.
		fromPort, toPort := effectivePort(from), effectivePort(to)
		e.Upgrade = from.Scheme == "http" && to.Scheme == "https" && sameHost &&
			(fromPort == toPort || (fromPort == "80" && toPort == "443"))
		e.Downgrade = from.Scheme == "https" && to.Scheme == "http"
		e.OtherOrigin = !sameHost || (!e.Upgrade && fromPort != toPort)
	}
	return e
}

// effectivePort is u's port, or its scheme's default when it names none.
func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

// noRedirectTransport turns any redirect into a *RedirectError before
// net/http sees it. net/http parses the Location header before it consults
// CheckRedirect, and when the header does not parse its error quotes it raw,
// credentials and all, so refusing in CheckRedirect alone was too late. A
// redirect status without a Location used to pass through as a success, and
// a web page comes back as a *WebPageError for the same reason.
type noRedirectTransport struct {
	base http.RoundTripper
	// apiRoot is the path of the client's API root, set by New.
	apiRoot string
}

// RoundTrip sends req through the wrapped transport and returns a redirect
// as a *RedirectError rather than a response.
func (t *noRedirectTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return resp, err
	}
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		_ = resp.Body.Close()
		if loc := resp.Header.Get("Location"); loc != "" {
			return nil, newRedirectError(req.URL, loc, t.apiRoot)
		}
		return nil, &RedirectError{}
	case resp.StatusCode < 300 && isWebPage(resp):
		_ = resp.Body.Close()
		return nil, &WebPageError{Status: resp.StatusCode}
	}
	return resp, nil
}

// refuseRedirect stops the HTTP client following a redirect. Go copies the
// headers it set to the new address, X-FTL-SID among them, even on another
// host, and a 307 or 308 sends the request body again there, which for a
// login is the password. Pi-hole's API never redirects, so a redirect means
// a proxy or a wrong address, and the fix is to configure the final one.
func refuseRedirect(req *http.Request, via []*http.Request) error {
	from := req.URL
	if len(via) > 0 {
		from = via[len(via)-1].URL
	}
	return newRedirectError(from, req.URL.String(), "")
}

// send performs one HTTP request. A refused redirect comes back as the bare
// *RedirectError: net/http wraps it in a url.Error whose URL is the raw
// Location header, credentials and all, and that error text reached tool
// replies and -check output. A *WebPageError comes back bare too, so its
// advice is not buried behind the request URL.
func send(hc *http.Client, req *http.Request) (*http.Response, error) {
	resp, err := hc.Do(req)
	if err != nil {
		var redirect *RedirectError
		var page *WebPageError
		switch {
		case errors.As(err, &redirect):
			err = redirect
		case errors.As(err, &page):
			err = page
		default:
			return resp, err
		}
		if resp != nil {
			_ = resp.Body.Close()
		}
		return nil, err
	}
	return resp, err
}

// New creates a new Pi-hole API client.
func New(baseURL, password string, opts ...Option) *Client {
	c := &Client{
		baseURL:  strings.TrimRight(baseURL, "/"),
		password: password,
		httpClient: &http.Client{
			Timeout:       30 * time.Second,
			Transport:     &noRedirectTransport{base: http.DefaultTransport},
			CheckRedirect: refuseRedirect,
		},
		retry: RetryPolicy{
			MaxRetries: DefaultMaxRetries,
			MaxDelay:   DefaultMaxRetryDelay,
		},
	}
	for _, opt := range opts {
		opt(c)
	}
	if t, ok := c.httpClient.Transport.(*noRedirectTransport); ok {
		if u, err := url.Parse(c.baseURL); err == nil {
			t.apiRoot = strings.TrimRight(u.Path, "/") + "/api"
		}
	}
	return c
}

// Do executes an authenticated API request.
//
// Transient failures are retried with backoff (see retry.go); a 401 refreshes
// the session and replays the request once, regardless of method — a rejected
// request was never processed, so replaying it is always safe.
//
// A change request that was sent but got no reply returns an *UncertainError,
// since Pi-hole may already have applied it.
func (c *Client) Do(ctx context.Context, method, path string, body, result any) error {
	live := ctx.Err() == nil
	err := c.do(ctx, method, path, body, result)
	if !idempotentMethod(method) && mayHaveApplied(err, live) {
		return &UncertainError{err}
	}
	return err
}

func (c *Client) do(ctx context.Context, method, path string, body, result any) error {
	return c.withRetry(ctx, idempotentMethod(method), func() error {
		sid, err := c.ensureAuth(ctx)
		if err != nil {
			return err
		}

		err = c.doRequest(ctx, method, path, sid, body, result)
		if err == nil {
			return nil
		}

		// On 401, re-authenticate and retry once.
		var authErr *AuthError
		if !isAuthError(err, &authErr) {
			return err
		}

		return c.reauthAndReplay(ctx, sid, err, func(sid string) error {
			return c.doRequest(ctx, method, path, sid, body, result)
		})
	})
}

// Get performs an authenticated GET request.
func (c *Client) Get(ctx context.Context, path string, result any) error {
	return c.Do(ctx, http.MethodGet, path, nil, result)
}

// Post performs an authenticated POST request.
func (c *Client) Post(ctx context.Context, path string, body, result any) error {
	return c.Do(ctx, http.MethodPost, path, body, result)
}

// Put performs an authenticated PUT request.
func (c *Client) Put(ctx context.Context, path string, body, result any) error {
	return c.Do(ctx, http.MethodPut, path, body, result)
}

// Delete performs an authenticated DELETE request.
// Returns nil on 204 No Content.
func (c *Client) Delete(ctx context.Context, path string) error {
	return c.Do(ctx, http.MethodDelete, path, nil, nil)
}

// PostMultipart uploads a file via multipart form-data with optional JSON import options.
// Used for teleporter import.
//
// The encoded body is built once and replayed from memory on retry. This is an
// upload, so it is not treated as idempotent: only a rate-limited rejection —
// which Pi-hole makes before reading the body — is ever re-sent.
func (c *Client) PostMultipart(ctx context.Context, path, filePath string, importOptions map[string]any, result any) error {
	f, err := os.Open(filePath) //nolint:gosec // file path is user-provided via MCP tool parameter
	if err != nil {
		return fmt.Errorf("opening file %s: %w", filePath, err)
	}
	defer func() { _ = f.Close() }()
	return c.PostMultipartReader(ctx, path, filepath.Base(filePath), f, importOptions, result)
}

// PostMultipartReader is PostMultipart for an archive the caller has already
// opened, so the file checked is the file sent. name is the upload's
// filename.
func (c *Client) PostMultipartReader(ctx context.Context, path, name string, file io.Reader, importOptions map[string]any, result any) error {
	body, contentType, err := buildMultipartBody(name, file, importOptions)
	if err != nil {
		return err
	}
	live := ctx.Err() == nil

	err = c.withRetry(ctx, false, func() error {
		sid, err := c.ensureAuth(ctx)
		if err != nil {
			return err
		}

		err = c.sendMultipart(ctx, path, sid, body, contentType, result)
		// A 401 means FTL refused the upload before reading it, typically
		// because the session expired or FTL restarted. Log in again and
		// send it once more, exactly as Do does.
		var authErr *AuthError
		if !errors.As(err, &authErr) {
			return err
		}
		return c.reauthAndReplay(ctx, sid, err, func(sid string) error {
			return c.sendMultipart(ctx, path, sid, body, contentType, result)
		})
	})
	if mayHaveApplied(err, live) {
		return &UncertainError{err}
	}
	return err
}

// sendMultipart sends one encoded multipart body and decodes the reply.
func (c *Client) sendMultipart(ctx context.Context, path, sid string, body []byte, contentType string, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api"+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("creating multipart request: %w", err)
	}
	req.Header.Set("Content-Type", contentType)
	c.applyCustomHeaders(req.Header)
	req.Header.Set("X-FTL-SID", sid)

	resp, err := send(c.httpClient, req)
	if err != nil {
		return fmt.Errorf("sending multipart request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading response: %w", err)
	}

	if resp.StatusCode >= 400 {
		return c.parseError(resp.StatusCode, resp.Header, path, respBody, sid)
	}

	if result != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, result); err != nil {
			return fmt.Errorf("unmarshalling response: %w", err)
		}
	}

	return nil
}

// buildMultipartBody encodes filePath (and any import options) as a multipart
// form, returning the body and its Content-Type.
func buildMultipartBody(name string, file io.Reader, importOptions map[string]any) ([]byte, string, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)

	part, err := writer.CreateFormFile("file", name)
	if err != nil {
		return nil, "", fmt.Errorf("creating form file: %w", err)
	}
	if _, err := io.Copy(part, file); err != nil {
		return nil, "", fmt.Errorf("copying file data: %w", err)
	}

	if importOptions != nil {
		optJSON, err := json.Marshal(importOptions)
		if err != nil {
			return nil, "", fmt.Errorf("marshalling import options: %w", err)
		}
		if err := writer.WriteField("import", string(optJSON)); err != nil {
			return nil, "", fmt.Errorf("writing import field: %w", err)
		}
	}

	if err := writer.Close(); err != nil {
		return nil, "", fmt.Errorf("closing multipart writer: %w", err)
	}

	return body.Bytes(), writer.FormDataContentType(), nil
}

// Close logs out the current session by sending DELETE /api/auth.
// Safe to call multiple times or when not authenticated.
func (c *Client) Close() {
	c.mu.RLock()
	sid := c.sid
	c.mu.RUnlock()

	if sid == "" {
		return
	}

	if _, err := c.logout(context.Background(), sid); err != nil {
		return
	}

	c.mu.Lock()
	c.sid = ""
	c.mu.Unlock()
}

// logoutTimeout bounds a logout, which is only ever a courtesy to Pi-hole's
// session pool and must not hold up shutdown or a re-login for long.
const logoutTimeout = 5 * time.Second

// logout ends session sid with DELETE /api/auth. It reports whether Pi-hole
// confirmed the session is over: FTL answers 204 when it ends one, and its
// own 401 for one it no longer knows. Any other answer leaves that unknown,
// a 200 included, which FTL never sends here but a proxy answering for it
// might.
// The error is set only when no reply came back. It does not touch c.sid, so
// a caller may hold c.mu.
func (c *Client) logout(ctx context.Context, sid string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, logoutTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.baseURL+"/api/auth", nil)
	if err != nil {
		return false, err
	}
	c.applyCustomHeaders(req.Header)
	req.Header.Set("X-FTL-SID", sid)

	resp, err := send(c.httpClient, req)
	if err != nil {
		return false, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNoContent {
		return true, nil
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	var authErr *AuthError
	gone := errors.As(c.parseError(resp.StatusCode, resp.Header, "/api/auth", body, sid), &authErr) && !authErr.NotFromPiHole
	return gone, nil
}

// maxErrorBody bounds how much of an error response is read. FTL's error
// bodies are a few hundred bytes; anything larger is not one of them.
const maxErrorBody = 1 << 20

// DoRaw executes an authenticated request and returns the raw HTTP response,
// for an endpoint whose body the caller streams itself (teleporter export,
// gravity). The caller closes the body.
//
// The status is checked before the response is handed over. It used not to
// be, so an expired session or a refusal reached the caller as a successful
// response whose body was FTL's JSON error: pihole_teleporter_export saved
// that as "Backup saved", and pihole_instance_sync kept it as its rollback
// point and went on to write to the target. A 401 now refreshes the session
// and replays the request once, as Do does, and any other status of 400 or
// above comes back as the same typed error Do would return.
//
// Only a transport failure is retried. Once a successful response is in hand
// its body belongs to the caller.
func (c *Client) DoRaw(ctx context.Context, method, path string, body any) (*http.Response, error) {
	return c.doRaw(ctx, c.httpClient, method, path, body)
}

// DoStream is DoRaw for a response that streams for as long as the work
// behind it takes, such as a gravity rebuild. The request timeout
// (PIHOLE_REQUEST_TIMEOUT) covers reading the whole body, so it would cut
// such a stream off part way. DoStream drops that limit and leaves ctx as the
// only bound, so the caller must give ctx a deadline or cancel it when the
// stream goes quiet.
func (c *Client) DoStream(ctx context.Context, method, path string, body any) (*http.Response, error) {
	hc := *c.httpClient
	hc.Timeout = 0
	return c.doRaw(ctx, &hc, method, path, body)
}

func (c *Client) doRaw(ctx context.Context, hc *http.Client, method, path string, body any) (*http.Response, error) {
	var resp *http.Response
	err := c.withRetry(ctx, idempotentMethod(method), func() error {
		sid, err := c.ensureAuth(ctx)
		if err != nil {
			return err
		}

		resp, err = c.sendRaw(ctx, hc, method, path, sid, body) //nolint:bodyclose // returned to the caller, who closes it
		var authErr *AuthError
		if !errors.As(err, &authErr) {
			return err
		}
		return c.reauthAndReplay(ctx, sid, err, func(sid string) error {
			var replayErr error
			resp, replayErr = c.sendRaw(ctx, hc, method, path, sid, body) //nolint:bodyclose // returned to the caller, who closes it
			return replayErr
		})
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// sendRaw sends one request and returns the response when its status is below
// 400. Otherwise it reads the error body, closes it, and returns the typed
// error.
func (c *Client) sendRaw(ctx context.Context, hc *http.Client, method, path, sid string, body any) (*http.Response, error) {
	req, err := c.buildRequest(ctx, method, path, sid, body)
	if err != nil {
		return nil, err
	}

	resp, err := send(hc, req) //nolint:bodyclose // closed below on error, otherwise owned and closed by the caller
	if err != nil {
		return nil, fmt.Errorf("pi-hole API request failed: %w", err)
	}
	if resp.StatusCode < 400 {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	errBody, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	return nil, c.parseError(resp.StatusCode, resp.Header, path, errBody, sid)
}

// doRequest executes a single API request without auth retry logic.
func (c *Client) doRequest(ctx context.Context, method, path, sid string, body, result any) error {
	req, err := c.buildRequest(ctx, method, path, sid, body)
	if err != nil {
		return err
	}

	resp, err := send(c.httpClient, req)
	if err != nil {
		return fmt.Errorf("pi-hole API request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	// 204 No Content — success with no body (e.g. DELETE).
	if resp.StatusCode == http.StatusNoContent {
		return nil
	}

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading response from %s: %w", path, err)
	}

	// Error responses.
	if resp.StatusCode >= 400 {
		return c.parseError(resp.StatusCode, resp.Header, path, respBody, sid)
	}

	// Success — unmarshal if result is provided.
	if result != nil && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, result); err != nil {
			return fmt.Errorf("unmarshalling response from %s: %w", path, err)
		}
	}

	return nil
}

// buildRequest creates an HTTP request with auth header and optional JSON body.
func (c *Client) buildRequest(ctx context.Context, method, path, sid string, body any) (*http.Request, error) {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("marshalling request body: %w", err)
		}
		bodyReader = bytes.NewReader(b)
	}

	url := c.baseURL + "/api" + path
	req, err := http.NewRequestWithContext(ctx, method, url, bodyReader)
	if err != nil {
		return nil, fmt.Errorf("creating request for %s: %w", path, err)
	}

	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.applyCustomHeaders(req.Header)
	if sid != "" {
		req.Header.Set("X-FTL-SID", sid)
	}

	return req, nil
}

// parseError converts an error response into a typed error. sid is the
// session the request carried, "" for none, which is hidden in the text kept
// from the reply along with every other credential the client sends.
func (c *Client) parseError(statusCode int, header http.Header, path string, body []byte, sid string) error {
	apiErr := &APIError{
		StatusCode: statusCode,
		Endpoint:   path,
		RetryAfter: parseRetryAfter(header),
	}

	var errResp errorResponse
	if err := json.Unmarshal(body, &errResp); err == nil && errResp.Error.Key != "" {
		apiErr.Key = errResp.Error.Key
		apiErr.Message = c.redact(errResp.Error.Message, sid)
		apiErr.Hint = c.redact(errResp.Error.Hint, sid)
	} else {
		apiErr.Key = "unknown"
		apiErr.Message = fmt.Sprintf("HTTP %d", statusCode)
		apiErr.NotFromPiHole = !isSessionReply(path, body)
	}

	return classifyError(apiErr)
}

// minSecretLen is the shortest credential redact hides in place. Two
// characters cannot be told apart from the words around them: a shorter
// password withholds the whole text instead, and a shorter custom header
// value, which is no credential, is left alone.
const minSecretLen = 3

// redact hides every credential this client sends in text taken from a reply:
// the Pi-hole password, the session IDs given, the password in PIHOLE_URL
// and the HTTP Basic token Go builds from it, and each custom header value
// and the words in it, so a token after "Bearer" is caught on its own. A
// proxy can echo what it was sent, in a reply shaped like Pi-hole's, and that
// text reaches tool errors, -check output and logs.
func (c *Client) redact(s string, sids ...string) string {
	if s == "" {
		return s
	}
	passwords := []string{c.password}
	secrets := slices.Clone(sids)
	if u, err := url.Parse(c.baseURL); err == nil && u.User != nil {
		// Go sends HTTP Basic for a username alone too, with an empty password.
		password, _ := u.User.Password()
		passwords = append(passwords, password)
		secrets = append(secrets, base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+password)))
	}
	for _, password := range passwords {
		// A password too short to hide without hiding the words around it
		// takes the whole text with it, wherever it appears.
		if password != "" && len(password) < minSecretLen && strings.Contains(s, password) {
			return "(text withheld, as it may hold a credential)"
		}
	}
	secrets = append(secrets, passwords...)
	for _, values := range c.customHeaders {
		for _, v := range values {
			secrets = append(secrets, v)
			secrets = append(secrets, strings.FieldsFunc(v, func(r rune) bool {
				return r == ' ' || r == '\t' || r == ';' || r == ','
			})...)
		}
	}
	// Longest first, so a secret is hidden whole before a word inside it.
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	for _, secret := range secrets {
		if len(secret) >= minSecretLen {
			s = strings.ReplaceAll(s, secret, "xxxxx")
		}
	}
	return s
}

// isSessionReply reports whether body is FTL's session object, which is how
// it refuses a login ({"session":{"valid":false,"message":"password
// incorrect"}}) instead of with its error envelope. Only /auth answers with
// one, and always with valid as a boolean, so anything looser is not taken
// as Pi-hole's.
func isSessionReply(path string, body []byte) bool {
	if path != "/auth" && path != "/api/auth" {
		return false
	}
	var reply struct {
		Session *struct {
			Valid *bool `json:"valid"`
		} `json:"session"`
	}
	return json.Unmarshal(body, &reply) == nil && reply.Session != nil && reply.Session.Valid != nil
}

// isAuthError checks if an error is an AuthError.
func isAuthError(err error, target **AuthError) bool {
	return errors.As(err, target)
}
