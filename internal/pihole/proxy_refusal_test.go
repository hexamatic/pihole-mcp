package pihole

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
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
			err := c.parseError(tc.status, http.Header{}, tc.path, []byte(tc.body))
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
