package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hexamatic/pihole-mcp/internal/config"
	"github.com/hexamatic/pihole-mcp/internal/middleware"
	"github.com/hexamatic/pihole-mcp/internal/pihole"
	"github.com/hexamatic/pihole-mcp/internal/pihole/piholefake"
	piholeserver "github.com/hexamatic/pihole-mcp/internal/server"
)

// sessionTestToken is a placeholder for the bearer token the test server
// requires; it guards nothing.
const sessionTestToken = "placeholder-token-not-real"

// sessionHeader is the session header the MCP specification names. It is
// written out rather than taken from the SDK, so an SDK that renamed it would
// fail this test instead of moving the test along with it.
const sessionHeader = "Mcp-Session-Id"

// TestServeHTTPCarriesStreamableHTTPSessions runs what `-transport http`
// runs: mcp-go's Streamable HTTP transport, the real tool registry and the
// middleware chain from serveHTTPContext, against an emulated Pi-hole. The
// other HTTP tests put a stand-in handler behind the middleware, so an mcp-go
// upgrade that changes how the transport answers, or what it calls the
// session header, would pass them all.
//
//nolint:misspell // MCP protocol method names are wire literals
func TestServeHTTPCarriesStreamableHTTPSessions(t *testing.T) {
	fake := piholefake.New()
	t.Cleanup(fake.Close)
	fake.AddDomain("deny", "exact", "ads.example.com", "", true)

	const perMinute = 6
	cfg := &config.Config{
		Instances:      []config.InstanceConfig{{Name: "primary", URL: fake.URL(), Password: "x"}},
		RequestTimeout: 5 * time.Second,
		RateLimit:      perMinute,
		AllowedOrigins: []string{"localhost", "127.0.0.1"},
		HTTPAuthToken:  sessionTestToken,
	}
	h := newStreamableHTTPHandler(piholeserver.New(newTestRegistry(t, cfg)))
	address := startHTTPServer(t, cfg, h, h.CloseSessions)

	c := mcpHTTPClient{url: "http://" + address + "/mcp"}

	a := c.initialize(t)
	if status, _ := c.post(t, a, `{"jsonrpc":"2.0","method":"notifications/initialized"}`); status != http.StatusAccepted {
		t.Fatalf("notifications/initialized: status = %d, want %d", status, http.StatusAccepted)
	}

	status, body := c.post(t, a, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if status != http.StatusOK || !strings.Contains(body, `"pihole_domains_list"`) {
		t.Fatalf("tools/list: status = %d, body does not list pihole_domains_list:\n%s", status, body)
	}

	// A real tool call, answered from the emulated Pi-hole, so the request
	// context the transport hands to handlers is the one the tools work with.
	status, body = c.post(t, a, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"pihole_domains_list","arguments":{}}}`)
	if status != http.StatusOK || !strings.Contains(body, "ads.example.com") || strings.Contains(body, `"isError":true`) {
		t.Fatalf("tools/call pihole_domains_list: status = %d, want a successful reply listing ads.example.com:\n%s", status, body)
	}

	// A request outside any session, and one whose session ID is not in the
	// form the server issues, are refused by the transport rather than served.
	// A well-formed ID the server never issued is served, as it was before
	// mcp-go 1.10.0: the bearer token admits a caller, not the session.
	if status, body := c.post(t, "", `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`); status != http.StatusBadRequest {
		t.Errorf("tools/list with no session: status = %d, want %d\n%s", status, http.StatusBadRequest, body)
	}
	if status, body := c.post(t, "not-a-session-id", `{"jsonrpc":"2.0","id":5,"method":"tools/list"}`); status != http.StatusNotFound {
		t.Errorf("tools/list with a malformed session ID: status = %d, want %d\n%s", status, http.StatusNotFound, body)
	}

	// Each session has its own budget beneath the per-address ceiling. The
	// limiter finds the session through the header the transport issues, so
	// if the two ever disagree, session a is only stopped by the ceiling,
	// four times further on, and this loop fails.
	b := c.initialize(t)
	burst := middleware.ComputeBurst(perMinute)
	refusedAt := 0
	for i := 1; i <= burst; i++ {
		status, _ := c.post(t, a, `{"jsonrpc":"2.0","id":6,"method":"tools/list"}`)
		if status == http.StatusTooManyRequests {
			refusedAt = i
			break
		}
		if status != http.StatusOK {
			t.Fatalf("tools/list %d on session a: status = %d", i, status)
		}
	}
	if refusedAt == 0 {
		t.Fatalf("session a was never rate limited within its burst of %d", burst)
	}
	if status, body := c.post(t, b, `{"jsonrpc":"2.0","id":7,"method":"tools/list"}`); status != http.StatusOK {
		t.Fatalf("session b after session a ran out: status = %d, want %d\n%s", status, http.StatusOK, body)
	}
}

// TestServeHTTPAcceptsHostsTheAllowlistNames covers a reverse proxy on the
// same machine. It reaches the server over loopback and, by default in Caddy
// among others, passes on the Host the client asked for. PIHOLE_ALLOWED_ORIGINS
// decides which of those hosts are served, on both transports.
//
//nolint:misspell // MCP protocol method names are wire literals
func TestServeHTTPAcceptsHostsTheAllowlistNames(t *testing.T) {
	named := []string{"localhost", "127.0.0.1", "mcp.example.com"}
	tests := []struct {
		name    string
		allowed []string
		host    string
		want    int
	}{
		{"a host the allowlist names", named, "mcp.example.com", http.StatusOK},
		{"any host with enforcement switched off", []string{"*"}, "mcp.example.com", http.StatusOK},
		{"a host the allowlist does not name", named, "elsewhere.example", http.StatusForbidden},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{
				Instances:      []config.InstanceConfig{{Name: "primary", URL: "http://127.0.0.1:1", Password: "x"}},
				RequestTimeout: 5 * time.Second,
				AllowedOrigins: tt.allowed,
				HTTPAuthToken:  sessionTestToken,
			}

			t.Run("http", func(t *testing.T) {
				h := newStreamableHTTPHandler(piholeserver.New(newTestRegistry(t, cfg)))
				address := startHTTPServer(t, cfg, h, h.CloseSessions)
				req := newAuthorisedRequest(t, http.MethodPost, "http://"+address+"/mcp",
					`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"host-test","version":"1"}}}`)
				req.Host = tt.host
				if status, body := send(t, req); status != tt.want {
					t.Fatalf("status = %d, want %d\n%s", status, tt.want, body)
				}
			})

			t.Run("sse", func(t *testing.T) {
				h := newSSEHandler(piholeserver.New(newTestRegistry(t, cfg)))
				address := startHTTPServer(t, cfg, h, func(context.Context) { h.CloseSessions() })
				// The event stream stays open, so only the status is read.
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				req := newAuthorisedRequest(t, http.MethodGet, "http://"+address+"/sse", "")
				req = req.WithContext(ctx)
				req.Host = tt.host
				resp, err := http.DefaultClient.Do(req)
				if err != nil {
					t.Fatalf("GET /sse: %v", err)
				}
				status := resp.StatusCode
				_ = resp.Body.Close()
				if status != tt.want {
					t.Fatalf("status = %d, want %d", status, tt.want)
				}
			})
		})
	}
}

// newTestRegistry builds the registry cfg describes and closes it after the
// test.
func newTestRegistry(t *testing.T, cfg *config.Config) *pihole.Registry {
	t.Helper()
	registry := newRegistry(cfg)
	t.Cleanup(registry.Close)
	return registry
}

// startHTTPServer serves h through serveHTTPContext, the middleware chain
// included, on a loopback address it returns. The server is shut down, and
// its error checked, when the test ends.
func startHTTPServer(t *testing.T, cfg *config.Config, h http.Handler, closeSessions func(context.Context)) string {
	t.Helper()
	address := freeAddress(t)
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { done <- serveHTTPContext(ctx, cfg, address, h, closeSessions) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serveHTTPContext returned %v", err)
		}
	})
	waitForListener(t, address)
	return address
}

// newAuthorisedRequest builds a request carrying the test server's bearer
// token, and an MCP JSON-RPC body when body is not empty.
func newAuthorisedRequest(t *testing.T, method, url, body string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+sessionTestToken)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
	} else {
		req.Header.Set("Accept", "text/event-stream")
	}
	return req
}

// send performs req and returns the reply's status and body.
func send(t *testing.T, req *http.Request) (int, string) {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the reply: %v", err)
	}
	return resp.StatusCode, string(raw)
}

// mcpHTTPClient sends MCP requests the way a Streamable HTTP client does.
type mcpHTTPClient struct {
	url string
}

// initialize opens a session and returns the id the server issued for it.
//
//nolint:misspell // MCP protocol method names are wire literals
func (c mcpHTTPClient) initialize(t *testing.T) string {
	t.Helper()
	status, header, body := c.do(t, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"session-test","version":"1"}}}`)
	sid := header.Get(sessionHeader)
	if status != http.StatusOK || sid == "" {
		t.Fatalf("initialize: status = %d, session id = %q, want 200 and a session id\n%s", status, sid, body)
	}
	var reply struct {
		Result struct {
			ServerInfo struct {
				Name string `json:"name"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(jsonRPCBody(body)), &reply); err != nil || reply.Result.ServerInfo.Name != "pihole-mcp" {
		t.Fatalf("initialize: server name = %q (%v), want pihole-mcp\n%s", reply.Result.ServerInfo.Name, err, body)
	}
	return sid
}

// post sends one JSON-RPC message on session sid ("" for none) and returns
// the status and body.
func (c mcpHTTPClient) post(t *testing.T, sid, message string) (int, string) {
	t.Helper()
	status, _, body := c.do(t, sid, message)
	return status, body
}

// do sends one JSON-RPC message and returns the reply's status, headers and
// body.
func (c mcpHTTPClient) do(t *testing.T, sid, message string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, c.url, strings.NewReader(message))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+sessionTestToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if sid != "" {
		req.Header.Set(sessionHeader, sid)
		req.Header.Set("MCP-Protocol-Version", "2025-11-25")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", c.url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("reading the reply: %v", err)
	}
	return resp.StatusCode, resp.Header, string(raw)
}

// jsonRPCBody returns the JSON-RPC message in a reply, which the transport
// sends either as plain JSON or as the data line of a server-sent event.
func jsonRPCBody(body string) string {
	for _, line := range strings.Split(body, "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			return data
		}
	}
	return body
}
