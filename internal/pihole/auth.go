package pihole

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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
		apiErr := c.parseError(resp.StatusCode, resp.Header, "/api/auth", respBody)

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
		var refused authResponse
		if json.Unmarshal(respBody, &refused) == nil && refused.Session.Message != "" {
			authErr.Message = refused.Session.Message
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
			Message:    "authentication failed: " + authResp.Session.Message,
			Endpoint:   "/api/auth",
		}}
	}

	// No-password Pi-hole instances return valid=true with no SID.
	// In this case we store an empty SID — the client will still work
	// because Pi-hole won't require auth on subsequent requests.
	c.sid = authResp.Session.SID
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

// handleAuthRetry re-authenticates after cause, a 401 response.
// Uses compare-and-swap to avoid thundering herd: if another goroutine
// already refreshed, we use the new SID without re-authenticating.
//
// A 401 from Pi-hole means the session is already gone there. A 401 that did
// not come from Pi-hole is a proxy in front of it refusing the request, and
// the session may still be live, holding one of webserver.api.max_sessions
// seats until it times out. It is logged out first, so a proxy that refuses
// now and then does not fill the pool with abandoned sessions and lock out the
// web interface. The login still follows: a proxy that rewrites the body of
// Pi-hole's own 401 looks the same, and the session it hides must be replaced.
// So when the proxy refuses the logout too, the old session is left to time
// out, as every refused session was before. Keeping it instead, until a
// logout is confirmed, would leave a server behind such a proxy holding a
// session Pi-hole had already expired, refused on every call until restarted.
func (c *Client) handleAuthRetry(ctx context.Context, oldSID string, cause error) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// Another goroutine already refreshed.
	if c.sid != oldSID {
		return c.sid, nil
	}

	var authErr *AuthError
	if oldSID != "" && errors.As(cause, &authErr) && authErr.NotFromPiHole {
		_ = c.logout(ctx, oldSID)
	}

	// Clear stale SID and re-authenticate.
	c.sid = ""
	if err := c.login(ctx); err != nil {
		return "", err
	}
	return c.sid, nil
}
