package pihole

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"
)

// login performs POST /api/auth to obtain a session ID.
func (c *Client) login(ctx context.Context) error {
	body, err := json.Marshal(authRequest{Password: c.password}) //nolint:gosec // password is not a hardcoded credential
	if err != nil {
		return fmt.Errorf("marshalling auth request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/api/auth", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("creating auth request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	c.applyCustomHeaders(req.Header)

	resp, err := send(c.httpClient, req)
	if err != nil {
		return &loginError{fmt.Errorf("sending auth request: %w", err)}
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return &loginError{fmt.Errorf("reading auth response: %w", err)}
	}

	if resp.StatusCode != http.StatusOK {
		apiErr := c.parseError(resp.StatusCode, resp.Header, "/api/auth", respBody, "")

		// A 401 is a genuinely bad password. Anything else — a full session pool,
		// the failed-login limiter, a wedged server — is Pi-hole declining to
		// answer, not a credentials problem, and must not be reported as one.
		var authErr *AuthError
		if !errors.As(apiErr, &authErr) {
			return &loginError{apiErr}
		}
		// FTL refuses a login with its session object rather than its error
		// envelope ({"session":{"valid":false,"message":"password incorrect"}}),
		// so the parsed error carried only "HTTP 401" and the reason was lost.
		// A reply that is not Pi-hole's keeps "HTTP 401": its text is the
		// proxy's, and may echo what it was sent.
		var refused authResponse
		if !authErr.NotFromPiHole && json.Unmarshal(respBody, &refused) == nil && refused.Session.Message != "" {
			authErr.Message = c.redact(refused.Session.Message)
		}
		authErr.Message = "authentication failed: " + authErr.Message
		return authErr
	}

	var authResp authResponse
	if err := json.Unmarshal(respBody, &authResp); err != nil {
		return fmt.Errorf("unmarshalling auth response: %w", err)
	}

	if !authResp.Session.Valid {
		return &AuthError{&APIError{
			StatusCode: http.StatusUnauthorized,
			Key:        "unauthorized",
			Message:    "authentication failed: " + c.redact(authResp.Session.Message),
			Endpoint:   "/api/auth",
		}}
	}

	// No-password Pi-hole instances return valid=true with no SID.
	// In this case we store an empty SID — the client will still work
	// because Pi-hole won't require auth on subsequent requests.
	c.sid = authResp.Session.SID
	c.sidIssued = time.Now()
	return nil
}

// ensureAuth returns the current SID, performing a login if necessary.
// Caller must NOT hold c.mu.
func (c *Client) ensureAuth(ctx context.Context) (string, error) {
	c.mu.RLock()
	sid := c.sid
	c.mu.RUnlock()

	if sid != "" {
		return sid, nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	// Double-check after acquiring write lock.
	if c.sid != "" {
		return c.sid, nil
	}

	if err := c.login(ctx); err != nil {
		return "", err
	}
	return c.sid, nil
}

// abandonedLimit and abandonedWindow bound the sessions this server leaves
// live on Pi-hole: each one refused by a proxy, whose logout Pi-hole did not
// confirm, and replaced by a fresh login. Pi-hole frees a seat only when a
// session times out (webserver.session.timeout, 30 minutes by default) or FTL
// restarts, and keeps 16 by default (webserver.api.max_sessions), so at the
// defaults no more than 5 of them are ever this server's leftovers: 4, and one
// more for the probe that waits out a restart (see handleAuthRetry).
const (
	abandonedLimit  = 4
	abandonedWindow = 30 * time.Minute
)

// reauthAndReplay recovers from cause, a 401 on sid: it logs in again (see
// handleAuthRetry) and calls replay with the session that results.
func (c *Client) reauthAndReplay(ctx context.Context, sid string, cause error, replay func(sid string) error) error {
	newSID, err := c.handleAuthRetry(ctx, sid, cause, abandonedLimit)
	if err != nil {
		return err
	}
	return replay(newSID)
}

// handleAuthRetry re-authenticates after cause, a 401 response, and returns
// the new session. Uses compare-and-swap to avoid thundering herd: if another
// goroutine already refreshed, we use the new SID without re-authenticating.
//
// A 401 from Pi-hole means the session is already gone there. A 401 that did
// not come from Pi-hole is a proxy in front of it refusing the request, and
// the session may still be live, holding one of webserver.api.max_sessions
// seats until it times out. It is logged out first, so a proxy that refuses
// now and then does not fill the pool and lock out the web interface.
//
// When Pi-hole does not confirm the logout, the login still follows, because
// a proxy that rewrites the body of Pi-hole's own 401 looks the same and the
// session it hides must be replaced. The old session is then recorded as
// abandoned, and once abandonedLimit are recorded the session is kept and the
// refusal returned instead, so a proxy that refuses requests and logouts alike
// cannot take Pi-hole's seats one login at a time. A record lasts until
// abandonedWindow has passed or this server sees FTL restart, which ends
// every session issued before it: behind a proxy that rewrites error pages,
// each restart makes one record, and a run of configuration changes would
// otherwise reach the limit with no seat taken.
//
// limit is how many records may stand once the old session's is added. It is
// abandonedLimit, except for the probe that waits out a restart this server
// asked for, which gets one more: behind a proxy that rewrites error pages,
// the restart ended the probe's session, and the probe must log in to see FTL
// come back. Only one more, so a proxy that refuses the probe itself cannot
// take a seat on every poll.
func (c *Client) handleAuthRetry(ctx context.Context, oldSID string, cause error, limit int) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Another goroutine already refreshed.
	if c.sid != oldSID {
		return c.sid, nil
	}

	// A request whose context has ended cannot log in again, and clearing
	// the session here would lose track of one that may still be live.
	if err := ctx.Err(); err != nil {
		return "", err
	}

	var authErr *AuthError
	if oldSID != "" && errors.As(cause, &authErr) && authErr.NotFromPiHole {
		ended, _ := c.logout(ctx, oldSID)
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if !ended && !c.reserveAbandoned(c.sidIssued, time.Now(), limit) {
			return "", cause
		}
	}

	// Clear stale SID and re-authenticate.
	c.sid = ""
	if err := c.login(ctx); err != nil {
		return "", err
	}
	return c.sid, nil
}

// abandonedSession records a session left live on Pi-hole: when it was
// issued, which says whether a restart ended it, and when it was abandoned,
// which says when it times out.
type abandonedSession struct{ issued, at time.Time }

// reserveAbandoned records a session issued at issued that is about to be
// left live on Pi-hole, and reports false, recording nothing, when limit
// records already fall within abandonedWindow of now. Caller holds c.mu.
func (c *Client) reserveAbandoned(issued, now time.Time, limit int) bool {
	c.abandoned = slices.DeleteFunc(c.abandoned, func(s abandonedSession) bool { return now.Sub(s.at) >= abandonedWindow })
	if len(c.abandoned) >= limit {
		return false
	}
	c.abandoned = append(c.abandoned, abandonedSession{issued: issued, at: now})
	return true
}

// forgetAbandonedBefore drops the records of sessions issued before t, the
// earliest the running FTL can have started: a restart ended them all.
func (c *Client) forgetAbandonedBefore(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.abandoned = slices.DeleteFunc(c.abandoned, func(s abandonedSession) bool { return s.issued.Before(t) })
}
