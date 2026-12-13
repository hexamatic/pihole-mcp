package tools

import (
	"net/http"
	"strings"
	"testing"

	"github.com/hexamatic/pihole-mcp/internal/pihole"
)

func TestAuthSessions_Normal(t *testing.T) {
	h := piholeHandler(map[string]any{
		"/auth/sessions": map[string]any{
			"sessions": []any{
				map[string]any{"id": 1, "remote_addr": "192.168.1.10", "user_agent": "curl/8.0", "valid_until": 1700003600.0, "current_session": false},
				map[string]any{"id": 2, "remote_addr": "192.168.1.20", "user_agent": "Mozilla/5.0", "valid_until": 1700007200.0, "current_session": false},
			},
		},
	})
	c := newTestClient(t, h)

	text := callTool(t, authSessionsHandler, c, nil)
	if !strings.Contains(text, "192.168.1.10") {
		t.Errorf("expected first session address, got: %s", text)
	}
	if !strings.Contains(text, "192.168.1.20") {
		t.Errorf("expected second session address, got: %s", text)
	}

	// Listing sessions must be a read. The route table answers on path alone,
	// so a method slip here would have gone unnoticed, and on a real Pi-hole
	// anything but GET on the session endpoints tears sessions down rather
	// than reporting them: a security-audit tool that logs everybody out.
	h.Only(t, "GET", "/auth/sessions")
}

func TestAuthSessions_CurrentMarker(t *testing.T) {
	c := newTestClient(t, piholeHandler(map[string]any{
		"/auth/sessions": map[string]any{
			"sessions": []any{
				map[string]any{"id": 1, "remote_addr": "192.168.1.10", "user_agent": "curl/8.0", "valid_until": 1700003600.0, "current_session": true},
			},
		},
	}))

	text := callTool(t, authSessionsHandler, c, nil)
	if !strings.Contains(text, "(current)") {
		t.Errorf("expected '(current)' marker for current session, got: %s", text)
	}
}

func TestAuthSessions_Empty(t *testing.T) {
	c := newTestClient(t, piholeHandler(map[string]any{
		"/auth/sessions": map[string]any{"sessions": []any{}},
	}))

	text := callTool(t, authSessionsHandler, c, nil)
	if !strings.Contains(text, "No active sessions") {
		t.Errorf("expected empty sessions message, got: %s", text)
	}
}

func TestAuthSessions_RealFixture(t *testing.T) {
	// Real captured response — protects against shape drift.
	c := newTestClient(t, piholeHandler(map[string]any{
		"/auth/sessions": loadFixture(t, "auth_sessions"),
	}))

	text := callTool(t, authSessionsHandler, c, nil)
	if text == "" {
		t.Fatal("expected non-empty sessions output from real fixture")
	}
	if !strings.Contains(strings.ToLower(text), "session") {
		t.Errorf("expected the word 'session' (any case) in fixture output, got: %s", text)
	}
}

func TestAuthRevokeSession_Success(t *testing.T) {
	h := piholeHandler(map[string]any{
		"/auth/session/5": nil,
		"/auth/sessions":  map[string]any{"sessions": []any{}},
	})
	c := newTestClient(t, h)

	text := callTool(t, authRevokeSessionHandler, c, map[string]any{
		"id": 5.0,
	})
	if !strings.Contains(text, "revoked") {
		t.Errorf("expected 'revoked' message, got: %s", text)
	}
	if !strings.Contains(text, "5") {
		t.Errorf("expected session ID in response, got: %s", text)
	}
	// The confirmation text is built from the argument, not from the reply, so
	// it says "Session 5 revoked" whatever went onto the wire. Two things can
	// only be seen here: that the request was a DELETE, and that it addressed
	// the singular /auth/session/{id} rather than the plural listing endpoint
	// next door, where a DELETE would take out every session at once.
	req := h.Only(t, "DELETE", "")
	req.AssertRawPath(t, "/auth/session/5")
	req.AssertNoBody(t)
	req.AssertNoQueryString(t)
}

func TestAuthRevokeSession_ZeroID(t *testing.T) {
	// RequireInt distinguishes a supplied 0 from an absent argument, so a
	// caller revoking session 0 (a legitimate session ID) gets it revoked
	// rather than a spurious "id is required".
	h := piholeHandler(map[string]any{
		"/auth/session/0": nil,
		"/auth/sessions":  map[string]any{"sessions": []any{}},
	})
	c := newTestClient(t, h)

	text := callTool(t, authRevokeSessionHandler, c, map[string]any{"id": 0.0})
	if !strings.Contains(text, "Session 0 revoked") {
		t.Errorf("expected deletion confirmation, got: %s", text)
	}
	h.Only(t, "DELETE", "").AssertRawPath(t, "/auth/session/0")
}

func TestAuthRevokeSession_NegativeID(t *testing.T) {
	h := piholeHandler(map[string]any{})
	c := newTestClient(t, h)

	text := callToolExpectError(t, authRevokeSessionHandler, c, map[string]any{"id": -1.0})
	if !strings.Contains(text, "must not be negative") {
		t.Errorf("expected negative-id error, got: %s", text)
	}
	h.AssertNone(t, "", "")
}

// Session IDs start at 0, so a truncated 0.5 is a real session: the old
// RequireInt revoked session 0 for it, which may be the web interface's.
func TestAuthRevokeSession_FractionalIDRevokesNothing(t *testing.T) {
	h := piholeHandler(map[string]any{
		"/auth/session/0": nil,
		"/auth/sessions":  map[string]any{"sessions": []any{}},
	})
	c := newTestClient(t, h)

	text := callToolExpectError(t, authRevokeSessionHandler, c, map[string]any{"id": 0.5})
	if !strings.Contains(text, "whole number") || !strings.Contains(text, "Nothing was revoked") {
		t.Errorf("expected a whole-number refusal that says nothing was revoked, got: %s", text)
	}
	h.AssertNone(t, "", "")
}

func TestAuthRevokeSession_MissingIDNeverReachesTheAPI(t *testing.T) {
	h := piholeHandler(map[string]any{})
	c := newTestClient(t, h)

	text := callToolExpectError(t, authRevokeSessionHandler, c, nil)
	if !strings.Contains(text, "Parameter 'id' is required") {
		t.Errorf("expected required-id error, got: %s", text)
	}

	// RequireInt fails closed on a missing argument rather than defaulting to
	// 0, so a caller who forgot 'id' gets this error instead of silently
	// revoking session 0.
	h.AssertNone(t, "", "")
}

func TestAuthRevokeSession_RefusesThisServersOwnSession(t *testing.T) {
	rec := piholeHandler(map[string]any{
		"/auth/sessions": map[string]any{"sessions": []any{
			map[string]any{"id": 3, "remote_addr": "10.0.0.2", "current_session": true},
			map[string]any{"id": 4, "remote_addr": "10.0.0.9", "current_session": false},
		}},
		"DELETE /auth/session/4": map[string]any{},
	})
	c := newTestClient(t, rec)

	text := callToolExpectError(t, authRevokeSessionHandler, c, map[string]any{"id": 3})
	if !strings.Contains(text, "the one this server is using") {
		t.Errorf("revoking this server's own session should be refused, got: %s", text)
	}
	rec.AssertNone(t, "DELETE", "/auth/session/3")

	callTool(t, authRevokeSessionHandler, c, map[string]any{"id": 4})
	rec.Only(t, "DELETE", "/auth/session/4")
}

func TestAuthSessions_MarksThisServersSessionFromTheRealFixture(t *testing.T) {
	c := newTestClient(t, piholeHandler(map[string]any{"/auth/sessions": loadFixture(t, "auth_sessions")}))

	text := callTool(t, authSessionsHandler, c, nil)
	if !strings.Contains(text, "(current)") {
		t.Errorf("the captured response marks one session current_session, so one line should say (current), got:\n%s", text)
	}
}

// FTL v6.9 refuses to list or end sessions for an application password without
// webserver.api.app_sudo. Both bodies are as captured from pihole/pihole:2026.11.0.
// Before v0.10.1 the reply blamed configuration changes, which an app password
// may well be allowed to make, and never said the session tools were the problem.
func TestAuthSessions_AppPasswordOnFTL69ExplainsAppSudo(t *testing.T) {
	cases := []struct {
		name    string
		message string
		hint    string
		call    func(*pihole.Client) string
	}{
		{"list", "Unable to list sessions",
			"App sessions without webserver.api.app_sudo and CLI sessions cannot list sessions",
			func(c *pihole.Client) string { return callToolExpectError(t, authSessionsHandler, c, nil) }},
		{"revoke", "Unable to list sessions",
			"App sessions without webserver.api.app_sudo and CLI sessions cannot list sessions",
			func(c *pihole.Client) string {
				return callToolExpectError(t, authRevokeSessionHandler, c, map[string]any{"id": 3.0})
			}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := newTestClient(t, piholeErrorServer(http.StatusForbidden, "forbidden", tc.message, tc.hint))
			text := tc.call(c)
			for _, want := range []string{
				"list or end API sessions", "webserver.api.app_sudo", "admin password",
				"Settings > Web Interface / API", "also lets it change settings", "PIHOLE_<n>_PASSWORD",
				"two-factor authentication is off",
			} {
				if !strings.Contains(text, want) {
					t.Errorf("reply should mention %q, got: %s", want, text)
				}
			}
			if strings.Contains(text, "read settings but not change them") {
				t.Errorf("reply still gives the configuration explanation for a sessions refusal: %s", text)
			}
		})
	}
}
