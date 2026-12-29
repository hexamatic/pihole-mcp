package pihole

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestParseError_NotFromPiHole: a reply with neither FTL's error envelope nor
// its session object came from something in front of Pi-hole.
func TestParseError_NotFromPiHole(t *testing.T) {
	c := New("http://pi.hole", "test")
	for name, tc := range map[string]struct {
		status int
		path   string
		body   string
		want   bool
	}{
		"FTL error envelope":         {401, "/info/version", `{"error":{"key":"unauthorized","message":"Unauthorized","hint":null},"took":0.001}`, false},
		"FTL login refusal":          {401, "/api/auth", `{"session":{"valid":false,"totp":false,"sid":null,"validity":-1,"message":"password incorrect"},"took":0.1}`, false},
		"FTL session status refusal": {401, "/auth", `{"session":{"valid":false,"totp":false,"sid":null,"validity":-1}}`, false},
		"FTL app_sudo refusal":       {403, "/config", `{"error":{"key":"forbidden","message":"Unable to change configuration","hint":"webserver.api.app_sudo is false"}}`, false},
		"plain text from a proxy":    {401, "/info/version", "Unauthorized\n", true},
		"HTML from a proxy":          {403, "/info/version", "<html><body><h1>403 Forbidden</h1></body></html>", true},
		"empty body":                 {401, "/info/version", "", true},
		"JSON that is not FTL's":     {403, "/info/version", `{"error":"access denied"}`, true},
		"a null session":             {401, "/api/auth", `{"session":null}`, true},
		"a session that is a string": {401, "/api/auth", `{"session":"expired"}`, true},
		"a session without valid":    {401, "/api/auth", `{"session":{"message":"expired"}}`, true},
		"a session off /auth":        {401, "/info/version", `{"session":{"valid":false}}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			err := c.parseError(tc.status, http.Header{}, tc.path, []byte(tc.body), "")
			var authErr *AuthError
			var forbiddenErr *ForbiddenError
			var got bool
			switch {
			case errors.As(err, &authErr):
				got = authErr.NotFromPiHole
			case errors.As(err, &forbiddenErr):
				got = forbiddenErr.NotFromPiHole
			default:
				t.Fatalf("parseError(%d) = %T, want an AuthError or ForbiddenError", tc.status, err)
			}
			if got != tc.want {
				t.Errorf("NotFromPiHole = %v, want %v", got, tc.want)
			}
		})
	}
}

// refusingServer stands in for Pi-hole behind a proxy. Every login opens a new
// session, sid-1, sid-2 and so on, and the first request anywhere else is
// refused with refusal; after that, requests succeed. It records each request
// as "METHOD path sid" so the order can be checked.
type refusingServer struct {
	refusal func(w http.ResponseWriter)

	mu       sync.Mutex
	logins   int
	refused  bool
	requests []string
}

func (s *refusingServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, strings.TrimSpace(r.Method+" "+r.URL.Path+" "+r.Header.Get("X-FTL-SID")))
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/auth":
		s.logins++
		writeJSON(w, authResponse{Session: sessionInfo{Valid: true, SID: fmt.Sprintf("sid-%d", s.logins)}})
	case r.Method == http.MethodDelete && r.URL.Path == "/api/auth":
		w.WriteHeader(http.StatusNoContent)
	case !s.refused:
		s.refused = true
		s.refusal(w)
	case r.URL.Path == "/api/info/ftl":
		writeJSON(w, map[string]any{"ftl": map[string]any{"uptime": 1000.0}})
	default:
		writeJSON(w, map[string]any{})
	}
}

func (s *refusingServer) log() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

func proxyRefusal(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/plain")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte("Unauthorized\n"))
}

func piholeRefusal(w http.ResponseWriter) {
	w.WriteHeader(http.StatusUnauthorized)
	writeJSON(w, errorResponse{Error: errorDetail{Key: "unauthorized", Message: "Unauthorized"}})
}

// authRetryPaths are the four places a 401 leads to a fresh login.
var authRetryPaths = map[string]func(ctx context.Context, c *Client) error{
	"Do": func(ctx context.Context, c *Client) error {
		return c.Get(ctx, "/info/version", nil)
	},
	"DoRaw": func(ctx context.Context, c *Client) error {
		resp, err := c.DoRaw(ctx, http.MethodGet, "/info/version", nil)
		if err == nil {
			_ = resp.Body.Close()
		}
		return err
	},
	"PostMultipartReader": func(ctx context.Context, c *Client) error {
		return c.PostMultipartReader(ctx, "/teleporter", "backup.zip", strings.NewReader("zip"), nil, nil)
	},
	"ftlUptime": func(ctx context.Context, c *Client) error {
		_, err := c.ftlUptime(ctx)
		return err
	},
}

// TestClient_ProxyRefusalLogsOutTheOldSession: when a proxy refuses a request
// with a 401, the Pi-hole session behind it is still live and holds a seat.
// The old session is logged out, through the proxy, before the next login, so
// a proxy that refuses now and then does not fill Pi-hole's session pool.
func TestClient_ProxyRefusalLogsOutTheOldSession(t *testing.T) {
	for name, call := range authRetryPaths {
		t.Run(name, func(t *testing.T) {
			s := &refusingServer{refusal: proxyRefusal}
			srv := httptest.NewServer(s)
			defer srv.Close()
			c := New(srv.URL, "test", WithHTTPClient(srv.Client()), WithCustomHeaders(http.Header{"Cf-Access-Client-Id": {"id"}}))

			if err := call(context.Background(), c); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			log := s.log()
			logout, relogin := -1, -1
			for i, entry := range log {
				switch entry {
				case "DELETE /api/auth sid-1":
					logout = i
				case "POST /api/auth":
					if i > 0 {
						relogin = i
					}
				}
			}
			if logout < 0 {
				t.Fatalf("sid-1 was never logged out, so it holds a seat until it times out:\n%s", strings.Join(log, "\n"))
			}
			if relogin < 0 || logout > relogin {
				t.Errorf("want sid-1 logged out before the second login:\n%s", strings.Join(log, "\n"))
			}
			if last := log[len(log)-1]; !strings.HasSuffix(last, " sid-2") {
				t.Errorf("last request = %q, want the replay on sid-2", last)
			}
		})
	}
}

// TestClient_PiHoleRefusalDoesNotLogOut: Pi-hole's own 401 means the session
// is already gone there, so there is nothing to log out.
func TestClient_PiHoleRefusalDoesNotLogOut(t *testing.T) {
	for name, call := range authRetryPaths {
		t.Run(name, func(t *testing.T) {
			s := &refusingServer{refusal: piholeRefusal}
			srv := httptest.NewServer(s)
			defer srv.Close()
			c := New(srv.URL, "test", WithHTTPClient(srv.Client()))

			if err := call(context.Background(), c); err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			for _, entry := range s.log() {
				if strings.HasPrefix(entry, "DELETE /api/auth") {
					t.Errorf("logged out after Pi-hole's own 401:\n%s", strings.Join(s.log(), "\n"))
				}
			}
		})
	}
}

// TestClient_ProxyRefusalCarriesTheCustomHeaders: the logout goes through the
// same proxy as everything else, so it needs the proxy's headers too.
func TestClient_ProxyRefusalCarriesTheCustomHeaders(t *testing.T) {
	var mu sync.Mutex
	var missing []string
	s := &refusingServer{refusal: proxyRefusal}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cf-Access-Client-Id") != "id" {
			mu.Lock()
			missing = append(missing, r.Method+" "+r.URL.Path)
			mu.Unlock()
		}
		s.ServeHTTP(w, r)
	}))
	defer srv.Close()
	c := New(srv.URL, "test", WithHTTPClient(srv.Client()), WithCustomHeaders(http.Header{"Cf-Access-Client-Id": {"id"}}))

	if err := c.Get(context.Background(), "/info/version", nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(missing) > 0 {
		t.Errorf("requests without the proxy's header: %v", missing)
	}
}

// TestClient_LoginRefusedByProxy: a proxy that refuses the login itself is
// told apart from Pi-hole refusing the password.
func TestClient_LoginRefusedByProxy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyRefusal(w)
	}))
	defer srv.Close()
	c := New(srv.URL, "test", WithHTTPClient(srv.Client()))

	err := c.Get(context.Background(), "/info/version", nil)
	var authErr *AuthError
	if !errors.As(err, &authErr) {
		t.Fatalf("err = %v, want an AuthError", err)
	}
	if !authErr.NotFromPiHole {
		t.Error("NotFromPiHole = false for a plain-text 401 on /api/auth")
	}
}

// TestClient_BlockedLogoutBoundsAbandonedSessions: a proxy that lets the login
// through but refuses the request and the logout alike would have the server
// open a session on every call and leave each one live. After abandonedLimit
// of them the server keeps its session and returns the refusal instead.
func TestClient_BlockedLogoutBoundsAbandonedSessions(t *testing.T) {
	var mu sync.Mutex
	logins := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/auth":
			mu.Lock()
			logins++
			n := logins
			mu.Unlock()
			writeJSON(w, authResponse{Session: sessionInfo{Valid: true, SID: fmt.Sprintf("sid-%d", n)}})
		case r.Method == http.MethodDelete:
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("Forbidden\n"))
		default:
			proxyRefusal(w)
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "test", WithHTTPClient(srv.Client()))

	for range 10 {
		err := c.Get(context.Background(), "/info/version", nil)
		var authErr *AuthError
		if !errors.As(err, &authErr) || !authErr.NotFromPiHole {
			t.Fatalf("err = %v, want the proxy's refusal", err)
		}
	}
	if want := 1 + abandonedLimit; logins != want {
		t.Errorf("logins = %d, want %d: the first and one for each session it may abandon", logins, want)
	}
}

// TestClient_ErrorPageProxyRecoversOnceFTLRestarts: behind a proxy that puts
// its own page in place of every error, Pi-hole's 401 for an expired session,
// and for the logout of one, look like the proxy's, so each expiry leaves a
// record. An FTL restart the server sees ends every session, so the records
// from before it go, and the server logs in again rather than stalling.
func TestClient_ErrorPageProxyRecoversOnceFTLRestarts(t *testing.T) {
	var mu sync.Mutex
	logins := 0
	live := ""
	started := time.Now().Add(-time.Hour)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/auth":
			logins++
			live = fmt.Sprintf("sid-%d", logins)
			writeJSON(w, authResponse{Session: sessionInfo{Valid: true, SID: live}})
		case r.Header.Get("X-FTL-SID") != live:
			// Pi-hole's 401, with the proxy's page in place of its body.
			proxyRefusal(w)
		case r.URL.Path == "/api/info/ftl":
			writeJSON(w, map[string]any{"ftl": map[string]any{"uptime": float64(time.Since(started).Milliseconds())}})
		default:
			writeJSON(w, map[string]any{})
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "test", WithRetry(0, time.Second), WithRestartWait(2*time.Second))
	restart := func() {
		mu.Lock()
		live, started = "", time.Now()
		mu.Unlock()
	}

	if err := c.Get(context.Background(), "/info/version", nil); err != nil {
		t.Fatalf("first call: %v", err)
	}
	// Each expiry costs a record, until the limit stops the replacement logins.
	for i := range abandonedLimit {
		restart()
		if err := c.Get(context.Background(), "/info/version", nil); err != nil {
			t.Fatalf("call %d: %v", i+1, err)
		}
	}
	restart()
	sent := time.Now()
	if err := c.Get(context.Background(), "/info/version", nil); err == nil {
		t.Fatal("the limit did not stop a replacement login")
	}
	// A change restarts FTL, and the server waits it out with the stale
	// session still in place: the probe must get past the limit to log in.
	restart()
	if err := c.AwaitRestart(context.Background(), sent); err != nil {
		t.Fatalf("AwaitRestart: %v, want the probe's login let through", err)
	}
	// The restart ended every session the records stood for.
	c.mu.RLock()
	left := len(c.abandoned)
	c.mu.RUnlock()
	if left != 0 {
		t.Errorf("%d records left after the restart, want none", left)
	}
	restart()
	if err := c.Get(context.Background(), "/info/version", nil); err != nil {
		t.Errorf("after the restart: %v, want the records from before it dropped", err)
	}
}

// TestClient_RestartProbeBoundsAbandonedSessions: the probe that waits out a
// restart may log in past abandonedLimit, for the session the restart ended,
// but only once. Behind a proxy that refuses the probe and blocks the logout,
// a login on every poll would fill Pi-hole's session pool within one wait.
func TestClient_RestartProbeBoundsAbandonedSessions(t *testing.T) {
	var mu sync.Mutex
	logins := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/auth":
			mu.Lock()
			logins++
			n := logins
			mu.Unlock()
			writeJSON(w, authResponse{Session: sessionInfo{Valid: true, SID: fmt.Sprintf("sid-%d", n)}})
		case r.Method == http.MethodDelete:
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("Forbidden\n"))
		default:
			proxyRefusal(w)
		}
	}))
	defer srv.Close()
	// Three seconds of polling is a dozen probes, more than the limit allows.
	c := New(srv.URL, "test", WithHTTPClient(srv.Client()), WithRetry(0, time.Second), WithRestartWait(3*time.Second))

	if err := c.AwaitRestart(context.Background(), time.Now()); err == nil {
		t.Fatal("AwaitRestart = nil, want the proxy's refusals to time it out")
	}
	mu.Lock()
	defer mu.Unlock()
	if want := 1 + abandonedLimit + 1; logins != want {
		t.Errorf("logins = %d, want %d: the first, one per record, and one past the limit", logins, want)
	}
}

// TestReserveAbandoned: a record falls out of the count once abandonedWindow
// has passed, when Pi-hole would have timed the session out at its default.
func TestReserveAbandoned(t *testing.T) {
	c := New("http://pi.hole", "test")
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	for i := range abandonedLimit {
		if !c.reserveAbandoned(t0, t0, abandonedLimit) {
			t.Fatalf("reservation %d refused below the limit", i+1)
		}
	}
	if c.reserveAbandoned(t0, t0.Add(abandonedWindow-time.Second), abandonedLimit) {
		t.Error("a reservation past the limit was granted inside the window")
	}
	if !c.reserveAbandoned(t0, t0.Add(abandonedWindow), abandonedLimit) {
		t.Error("a reservation was refused after the window had passed")
	}
}

// TestForgetAbandonedBefore: a restart ends the sessions issued before it,
// however late they were abandoned, and only those.
func TestForgetAbandonedBefore(t *testing.T) {
	c := New("http://pi.hole", "test")
	t0 := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	restart := t0.Add(90 * time.Second)
	c.abandoned = []abandonedSession{
		{issued: t0, at: t0.Add(5 * time.Minute)}, // abandoned after the restart, which had ended it
		{issued: t0.Add(time.Minute), at: t0.Add(time.Minute)},
		{issued: t0.Add(2 * time.Minute), at: t0.Add(3 * time.Minute)},
	}
	c.forgetAbandonedBefore(restart)
	if len(c.abandoned) != 1 || !c.abandoned[0].issued.Equal(t0.Add(2*time.Minute)) {
		t.Errorf("abandoned = %v, want only the session issued after the restart", c.abandoned)
	}
}

// TestClient_LogoutNeedsPiHolesConfirmation: FTL ends a session with a 204.
// A 200 is something in front of it answering, and confirms nothing.
func TestClient_LogoutNeedsPiHolesConfirmation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("OK\n"))
	}))
	defer srv.Close()
	c := New(srv.URL, "test", WithRetry(0, time.Second))
	if ended, err := c.logout(context.Background(), "sid-1"); err != nil || ended {
		t.Errorf("logout = %v, %v; want a 200 left unconfirmed", ended, err)
	}
}

// TestHandleAuthRetry_EndedContextKeepsTheSession: a request whose context has
// ended can neither log out nor log in, and must not drop a session that may
// still be live.
func TestHandleAuthRetry_EndedContextKeepsTheSession(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		writeJSON(w, map[string]any{})
	}))
	defer srv.Close()
	c := New(srv.URL, "test", WithHTTPClient(srv.Client()))
	c.sid = "sid-1"

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cause := &AuthError{&APIError{StatusCode: http.StatusUnauthorized, NotFromPiHole: true}}
	if _, err := c.handleAuthRetry(ctx, "sid-1", cause, abandonedLimit); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if c.sid != "sid-1" {
		t.Errorf("sid = %q, want sid-1 kept", c.sid)
	}
	if n := requests.Load(); n != 0 {
		t.Errorf("%d requests sent on an ended context", n)
	}
}

// TestClient_NotPiHolesReplyIsNotSuccess: a redirect status without a
// Location, or a web page, is something in front of Pi-hole answering. Both
// used to pass for success, so a deletion that never reached Pi-hole was
// reported done.
func TestClient_NotPiHolesReplyIsNotSuccess(t *testing.T) {
	for name, tc := range map[string]struct {
		reply func(w http.ResponseWriter)
		check func(err error) bool
	}{
		"redirect without a Location": {
			reply: func(w http.ResponseWriter) { w.WriteHeader(http.StatusFound) },
			check: func(err error) bool { var e *RedirectError; return errors.As(err, &e) },
		},
		"sign-in page with a malformed Content-Type": {
			reply: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "text/html; charset")
				_, _ = w.Write([]byte("<html><body>Sign in</body></html>"))
			},
			check: func(err error) bool { var e *WebPageError; return errors.As(err, &e) },
		},
		"empty 200 labelled HTML": {
			reply: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "text/html")
				w.Header().Set("Content-Length", "0")
			},
			check: func(err error) bool { var e *WebPageError; return errors.As(err, &e) },
		},
		"sign-in page with 200": {
			reply: func(w http.ResponseWriter) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte("<html><body>Sign in</body></html>"))
			},
			check: func(err error) bool { var e *WebPageError; return errors.As(err, &e) && e.Status == http.StatusOK },
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/auth" {
					writeJSON(w, authResponse{Session: sessionInfo{Valid: true, SID: "sid-1"}})
					return
				}
				tc.reply(w)
			}))
			defer srv.Close()
			c := New(srv.URL, "test", WithRetry(0, time.Second))

			for call, do := range map[string]func() error{
				"Delete": func() error { return c.Delete(context.Background(), "/domains/deny/exact/ads.example") },
				"DoStream": func() error {
					resp, err := c.DoStream(context.Background(), http.MethodPost, "/action/gravity", nil)
					if err == nil {
						_ = resp.Body.Close()
					}
					return err
				},
			} {
				if err := do(); !tc.check(err) {
					t.Errorf("%s: err = %T %v, want it refused as not Pi-hole's reply", call, err, err)
				}
			}
		})
	}
}

// TestClient_SignInPageAtLogin: a proxy that serves its sign-in page for the
// login is reported as such, with the advice for proxy credentials.
func TestClient_SignInPageAtLogin(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>Sign in</html>"))
	}))
	defer srv.Close()

	err := New(srv.URL, "test", WithRetry(0, time.Second)).Get(context.Background(), "/info/version", nil)
	var page *WebPageError
	if !errors.As(err, &page) {
		t.Fatalf("err = %T %v, want a WebPageError", err, err)
	}
	for _, want := range []string{"web page", "not Pi-hole's API", "PIHOLE_CUSTOM_HEADERS"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q: %v", want, err)
		}
	}
}

// TestClient_RedactsCredentialsInReplies: a proxy can echo what it was sent in
// a reply shaped like Pi-hole's, and that text reaches tool errors and -check.
// Every credential the client sends is hidden in it; a short word is not, so
// ordinary messages are left alone.
func TestClient_RedactsCredentialsInReplies(t *testing.T) {
	c := New("https://svc:url-password-1@pi.example", "admin", WithCustomHeaders(http.Header{
		"Cf-Access-Client-Secret": {"cf-secret-value-1"},
		"Authorization":           {"Bearer token-value-1"},
		"X-Tenant":                {"la"},
	}))
	basic := base64.StdEncoding.EncodeToString([]byte("svc:url-password-1"))
	body := `{"error":{"key":"forbidden","message":"rejected cf-secret-value-1 and Bearer token-value-1 for la",` +
		`"hint":"saw token-value-1, admin, url-password-1, Basic ` + basic + ` and session sid-secret-1"}}`
	err := c.parseError(http.StatusForbidden, http.Header{}, "/config", []byte(body), "sid-secret-1")
	for _, secret := range []string{"cf-secret-value-1", "token-value-1", "admin", "url-password-1", basic, "sid-secret-1"} {
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error shows %q: %v", secret, err)
		}
	}
	if !strings.Contains(err.Error(), "for la") {
		t.Errorf("a two-letter value was hidden too, mangling the message: %v", err)
	}
}

// TestClient_RedactsTheBasicTokenForAUsernameAlone: Go sends HTTP Basic for
// a URL with a username and no password, and the token it builds is a
// credential like any other.
func TestClient_RedactsTheBasicTokenForAUsernameAlone(t *testing.T) {
	c := New("https://svc-account@pi.example", "pihole-password-1")
	basic := base64.StdEncoding.EncodeToString([]byte("svc-account:"))
	err := c.parseError(http.StatusForbidden, http.Header{}, "/config",
		[]byte(`{"error":{"key":"forbidden","message":"bad Basic `+basic+`"}}`), "")
	if strings.Contains(err.Error(), basic) {
		t.Errorf("error shows the Basic token: %v", err)
	}
}

// TestClient_ShortPasswordWithholdsTheText: a password too short to hide in
// place takes the text it appears in with it.
func TestClient_ShortPasswordWithholdsTheText(t *testing.T) {
	c := New("https://pi.example", "pw")
	err := c.parseError(http.StatusForbidden, http.Header{}, "/config",
		[]byte(`{"error":{"key":"forbidden","message":"you sent pw"}}`), "")
	if strings.Contains(err.Error(), "you sent") || !strings.Contains(err.Error(), "withheld") {
		t.Errorf("err = %v, want the text withheld", err)
	}
	err = c.parseError(http.StatusForbidden, http.Header{}, "/config",
		[]byte(`{"error":{"key":"forbidden","message":"Unable to change configuration"}}`), "")
	if !strings.Contains(err.Error(), "Unable to change configuration") {
		t.Errorf("err = %v, want text without the password kept", err)
	}
}

// TestClient_LoginKeepsAProxysTextOut: the session message is Pi-hole's reason
// for refusing a login, and is only taken from a reply that is Pi-hole's.
func TestClient_LoginKeepsAProxysTextOut(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"session":{"message":"bad token echo-me-1"}}`))
	}))
	defer srv.Close()

	err := New(srv.URL, "test", WithRetry(0, time.Second)).Get(context.Background(), "/info/version", nil)
	if err == nil || strings.Contains(err.Error(), "echo-me-1") {
		t.Errorf("err = %v, want the proxy's text left out", err)
	}
}

// TestClient_FTLsEmptyRepliesAreNotPages: FTL v6.9.1 sends Content-Type
// text/html with every empty reply, the 204 for a deletion and for a logout
// included (captured from pihole/pihole:2026.12.0 on 29 December 2026). A
// page needs a body, so these are Pi-hole's success, and the logout counts as
// confirmed.
func TestClient_FTLsEmptyRepliesAreNotPages(t *testing.T) {
	var logouts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/auth":
			writeJSON(w, authResponse{Session: sessionInfo{Valid: true, SID: "sid-1"}})
		case r.Method == http.MethodDelete:
			if r.URL.Path == "/api/auth" {
				logouts.Add(1)
			}
			w.Header().Set("Content-Type", "text/html")
			w.Header().Set("Content-Length", "0")
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "test", WithRetry(0, time.Second))

	if err := c.Delete(context.Background(), "/domains/deny/exact/ads.example"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if ended, err := c.logout(context.Background(), "sid-1"); err != nil || !ended {
		t.Errorf("logout = %v, %v; want FTL's 204 taken as the session ended", ended, err)
	}
	if n := logouts.Load(); n != 1 {
		t.Errorf("logouts = %d, want 1", n)
	}
}
