package tools

import (
	"net/http"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNetworkDevices_Normal(t *testing.T) {
	vendor := "Apple"
	hostname := "desktop"

	h := piholeHandler(map[string]any{
		"/network/devices": map[string]any{
			"devices": []any{
				map[string]any{
					"id": 1, "hwaddr": "AA:BB:CC:DD:EE:FF", "interface": "eth0",
					"firstSeen": 1700000000, "lastQuery": 1700000000, "numQueries": 1500,
					"macVendor": vendor,
					"ips": []any{
						map[string]any{"ip": "192.168.1.10", "name": hostname, "lastSeen": 1700000000, "nameUpdated": 1700000000},
					},
				},
			},
		},
	})
	c := newTestClient(t, h)

	text := callTool(t, networkDevicesHandler, c, nil)
	if !strings.Contains(text, "1 devices") {
		t.Errorf("expected device count, got: %s", text)
	}
	if !strings.Contains(text, "AA:BB:CC:DD:EE:FF") {
		t.Errorf("expected MAC address, got: %s", text)
	}
	if !strings.Contains(text, "Apple") {
		t.Errorf("expected vendor, got: %s", text)
	}
	if !strings.Contains(text, "192.168.1.10") {
		t.Errorf("expected IP address, got: %s", text)
	}
	if !strings.Contains(text, "1,500") {
		t.Errorf("expected formatted query count, got: %s", text)
	}

	// Both caps ride in the query string and neither appears in the rendered
	// table. Dropping them hands the model whatever Pi-hole's own defaults
	// happen to be, and a device list truncated at a different point reads as a
	// complete one.
	req := h.Only(t, "GET", "/network/devices")
	req.AssertQuery(t, "max_devices", "20")
	req.AssertQuery(t, "max_addresses", "3")
}

// TestNetworkDevices_ForwardsExplicitCaps pins that a caller-supplied cap
// reaches Pi-hole rather than being applied locally after the fact. A device
// table on a large network is the one response in this package big enough to
// matter, so trimming after the reply would defeat the point of asking for a
// smaller one.
func TestNetworkDevices_ForwardsExplicitCaps(t *testing.T) {
	h := piholeHandler(map[string]any{
		"/network/devices": map[string]any{"devices": []any{}},
	})
	c := newTestClient(t, h)

	callTool(t, networkDevicesHandler, c, map[string]any{
		"max_devices":   5.0,
		"max_addresses": 1.0,
	})

	req := h.Only(t, "GET", "/network/devices")
	req.AssertQuery(t, "max_devices", "5")
	req.AssertQuery(t, "max_addresses", "1")
}

func TestNetworkDevices_Minimal(t *testing.T) {
	c := newTestClient(t, piholeHandler(map[string]any{
		"/network/devices": map[string]any{
			"devices": []any{
				map[string]any{"id": 1, "hwaddr": "AA:BB:CC:DD:EE:FF", "interface": "eth0", "firstSeen": 1700000000, "lastQuery": 1700000000, "numQueries": 100, "ips": []any{}},
			},
		},
	}))

	text := callTool(t, networkDevicesHandler, c, map[string]any{"detail": "minimal"})
	if !strings.Contains(text, "1 network devices.") {
		t.Errorf("expected minimal count, got: %s", text)
	}
}

func TestNetworkDevices_CSV(t *testing.T) {
	c := newTestClient(t, piholeHandler(map[string]any{
		"/network/devices": map[string]any{
			"devices": []any{
				map[string]any{"id": 1, "hwaddr": "AA:BB:CC:DD:EE:FF", "interface": "eth0", "firstSeen": 1700000000, "lastQuery": 1700000000, "numQueries": 100, "ips": []any{map[string]any{"ip": "192.168.1.10", "lastSeen": 1700000000, "nameUpdated": 1700000000}}},
			},
		},
	}))

	text := callTool(t, networkDevicesHandler, c, map[string]any{"format": "csv"})
	if !strings.Contains(text, "ID,MAC,Vendor,IPs,Queries,LastQuery") {
		t.Errorf("expected CSV headers, got: %s", text)
	}
	if !strings.Contains(text, "AA:BB:CC:DD:EE:FF") {
		t.Errorf("expected MAC in CSV, got: %s", text)
	}
}

func TestNetworkDevices_Empty(t *testing.T) {
	c := newTestClient(t, piholeHandler(map[string]any{
		"/network/devices": map[string]any{"devices": []any{}},
	}))

	text := callTool(t, networkDevicesHandler, c, nil)
	if text != "No network devices found." {
		t.Errorf("expected empty message, got: %s", text)
	}
}

// TestNetworkDevices_InvalidUTF8Vendor locks in that invalid UTF-8 bytes
// in the macVendor field do NOT crash the handler. Pi-hole FTL #2868
// reports that the upstream API can emit non-UTF-8 bytes in this field
// (corrupted OUI lookup-table rows). Go's encoding/json silently replaces
// the invalid sequence with U+FFFD during unquoting, so the rendered
// output contains the replacement character and remains valid UTF-8.
// This test pins the behaviour so a future stricter decoder swap can't
// regress it without the maintainer noticing.
func TestNetworkDevices_InvalidUTF8Vendor(t *testing.T) {
	// Inject a 0xb0 byte (the exact byte reported in FTL #2868) into the
	// JSON response body. Cannot go through piholeHandler because that
	// re-encodes through json.Marshal, which would sanitise on the way out
	// before the client ever sees it.
	body := []byte(`{"devices":[{"id":1,"hwaddr":"AA:BB:CC:DD:EE:FF","interface":"eth0","firstSeen":1700000000,"lastQuery":1700000000,"numQueries":50,"macVendor":"Vendor ` + string([]byte{0xb0}) + `Corp","ips":[]}]}`)
	c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth" {
			writeTestJSON(w, map[string]any{"session": map[string]any{"valid": true, "sid": "test-sid"}})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))

	text := callTool(t, networkDevicesHandler, c, nil)
	if !utf8.ValidString(text) {
		t.Fatalf("rendered output must remain valid UTF-8 even with corrupted vendor bytes, got bytes=%x", []byte(text))
	}
	if !strings.Contains(text, "AA:BB:CC:DD:EE:FF") {
		t.Errorf("expected device to render despite vendor corruption, got: %s", text)
	}
}

func TestNetworkDevices_NilVendor(t *testing.T) {
	c := newTestClient(t, piholeHandler(map[string]any{
		"/network/devices": map[string]any{
			"devices": []any{
				map[string]any{
					"id": 1, "hwaddr": "AA:BB:CC:DD:EE:FF", "interface": "eth0",
					"firstSeen": 1700000000, "lastQuery": 1700000000, "numQueries": 50,
					"macVendor": nil,
					"ips":       []any{},
				},
			},
		},
	}))

	text := callTool(t, networkDevicesHandler, c, nil)
	if !strings.Contains(text, "unknown") {
		t.Errorf("expected 'unknown' for nil vendor, got: %s", text)
	}
}

func TestNetworkGateway_Normal(t *testing.T) {
	c := newTestClient(t, piholeHandler(map[string]any{
		"/network/gateway": map[string]any{
			"gateway": []any{
				map[string]any{"address": "192.168.1.1", "family": "inet", "interface": "eth0", "local": []any{"192.168.1.100"}},
			},
		},
	}))

	text := callTool(t, networkGatewayHandler, c, nil)
	if !strings.Contains(text, "Gateway") {
		t.Errorf("expected gateway header, got: %s", text)
	}
	if !strings.Contains(text, "192.168.1.1") {
		t.Errorf("expected gateway address, got: %s", text)
	}
	if !strings.Contains(text, "inet") {
		t.Errorf("expected address family, got: %s", text)
	}
}

func TestNetworkGateway_Empty(t *testing.T) {
	c := newTestClient(t, piholeHandler(map[string]any{
		"/network/gateway": map[string]any{"gateway": []any{}},
	}))

	text := callTool(t, networkGatewayHandler, c, nil)
	if text != "No gateway information available." {
		t.Errorf("expected empty message, got: %s", text)
	}
}

func TestNetworkInfo_Normal(t *testing.T) {
	h := piholeHandler(map[string]any{
		"/network/routes":     map[string]any{"routes": []any{map[string]any{"family": "inet", "dst": "default", "gateway": "192.168.1.1", "oif": "eth0"}}},
		"/network/interfaces": map[string]any{"interfaces": []any{map[string]any{"name": "eth0", "type": "ether", "state": "UP"}}},
	})
	c := newTestClient(t, h)

	text := callTool(t, networkInfoHandler, c, nil)
	if !strings.Contains(text, "1 routes") {
		t.Errorf("expected route count, got: %s", text)
	}
	if !strings.Contains(text, "192.168.1.1") {
		t.Errorf("expected gateway in routes, got: %s", text)
	}
	if !strings.Contains(text, "1 interfaces") {
		t.Errorf("expected interface count, got: %s", text)
	}
	if !strings.Contains(text, "eth0") {
		t.Errorf("expected interface name, got: %s", text)
	}
	if !strings.Contains(text, "UP") {
		t.Errorf("expected interface state, got: %s", text)
	}

	// This is the one tool in the file that stitches two endpoints together.
	// Exactly one call each: a duplicated fetch would render identically while
	// doubling the cost of every invocation, and this tool is called from the
	// audit_network prompt against instances that also serve real DNS.
	h.AssertCount(t, "GET", "/network/routes", 1)
	h.AssertCount(t, "GET", "/network/interfaces", 1)
}

func TestNetworkRoutes_Normal(t *testing.T) {
	c := newTestClient(t, piholeHandler(map[string]any{
		"/network/routes": map[string]any{
			"routes": []any{
				map[string]any{"family": "inet", "dst": "default", "gateway": "192.168.1.1", "dev": "eth0", "scope": "global", "src": "192.168.1.100"},
				map[string]any{"family": "inet", "dst": "192.168.1.0/24", "dev": "eth0", "scope": "link"},
			},
		},
	}))

	text := callTool(t, networkRoutesHandler, c, nil)
	if !strings.Contains(text, "2 routes") {
		t.Errorf("expected route count, got: %s", text)
	}
	if !strings.Contains(text, "default via 192.168.1.1 on eth0") {
		t.Errorf("expected formatted default route, got: %s", text)
	}
	if !strings.Contains(text, "192.168.1.0/24 via direct on eth0") {
		t.Errorf("expected formatted link route with 'direct' fallback, got: %s", text)
	}
	if !strings.Contains(text, "scope global") {
		t.Errorf("expected scope label, got: %s", text)
	}
	if !strings.Contains(text, "src 192.168.1.100") {
		t.Errorf("expected source label, got: %s", text)
	}
}

func TestNetworkRoutes_Empty(t *testing.T) {
	c := newTestClient(t, piholeHandler(map[string]any{
		"/network/routes": map[string]any{"routes": []any{}},
	}))

	text := callTool(t, networkRoutesHandler, c, nil)
	if text != "No routes available." {
		t.Errorf("expected empty message, got: %s", text)
	}
}

func TestNetworkInterfaces_Normal(t *testing.T) {
	c := newTestClient(t, piholeHandler(map[string]any{
		"/network/interfaces": map[string]any{
			"interfaces": []any{
				map[string]any{
					"name": "eth0", "type": "ether", "state": "UP", "speed": 1000,
					"carrier": true,
					"addresses": []any{
						map[string]any{"family": "inet", "address": "192.168.1.100", "prefixlen": 24, "scope": "global", "local": "192.168.1.100"},
						map[string]any{"family": "inet6", "address": "fe80::1", "prefixlen": 64, "scope": "link"},
					},
					"stats": map[string]any{
						"bits":     64,
						"rx_bytes": map[string]any{"unit": "M", "value": 12.5},
						"tx_bytes": map[string]any{"unit": "M", "value": 8.0},
					},
				},
			},
		},
	}))

	text := callTool(t, networkInterfacesHandler, c, nil)
	if !strings.Contains(text, "1 interfaces") {
		t.Errorf("expected interface count, got: %s", text)
	}
	if !strings.Contains(text, "**eth0**") {
		t.Errorf("expected formatted interface name, got: %s", text)
	}
	if !strings.Contains(text, "speed=1000Mb/s") {
		t.Errorf("expected speed label, got: %s", text)
	}
	if !strings.Contains(text, "192.168.1.100/24") {
		t.Errorf("expected IPv4 with prefix, got: %s", text)
	}
	if !strings.Contains(text, "fe80::1/64") {
		t.Errorf("expected IPv6 with prefix, got: %s", text)
	}
	if !strings.Contains(text, "rx 12.50MB") {
		t.Errorf("expected rx stats with unit, got: %s", text)
	}
	if !strings.Contains(text, "tx 8.00MB") {
		t.Errorf("expected tx stats with unit, got: %s", text)
	}
}

func TestNetworkInterfaces_NullSpeed(t *testing.T) {
	// Loopback interfaces have speed=null in the real API; the handler must
	// not crash and must omit the speed label.
	c := newTestClient(t, piholeHandler(map[string]any{
		"/network/interfaces": map[string]any{
			"interfaces": []any{
				map[string]any{
					"name":  "lo",
					"type":  "loopback",
					"state": "unknown",
					"speed": nil,
				},
			},
		},
	}))

	text := callTool(t, networkInterfacesHandler, c, nil)
	if !strings.Contains(text, "**lo**") {
		t.Errorf("expected loopback interface name, got: %s", text)
	}
	if strings.Contains(text, "speed=") {
		t.Errorf("speed label should be absent for null speed, got: %s", text)
	}
}

func TestNetworkInterfaces_RealFixture(t *testing.T) {
	c := newTestClient(t, piholeHandler(map[string]any{
		"/network/interfaces": loadFixture(t, "network_interfaces"),
	}))

	text := callTool(t, networkInterfacesHandler, c, nil)
	if text == "" {
		t.Fatal("expected non-empty output from real fixture")
	}
	if !strings.Contains(text, "interfaces:") {
		t.Errorf("expected interfaces header, got: %s", text)
	}
}

func TestNetworkInterfaces_Empty(t *testing.T) {
	c := newTestClient(t, piholeHandler(map[string]any{
		"/network/interfaces": map[string]any{"interfaces": []any{}},
	}))

	text := callTool(t, networkInterfacesHandler, c, nil)
	if text != "No interfaces available." {
		t.Errorf("expected empty message, got: %s", text)
	}
}

func TestNetworkDeleteDevice_Success(t *testing.T) {
	h := piholeHandler(map[string]any{
		"/network/devices/42": nil,
	})
	c := newTestClient(t, h)

	text := callTool(t, networkDeleteDeviceHandler, c, map[string]any{"id": 42.0})
	if !strings.Contains(text, "Device 42 deleted") {
		t.Errorf("expected deletion confirmation, got: %s", text)
	}

	// "Device 42 deleted" is assembled from the argument and would be printed
	// verbatim after a GET that deleted nothing at all. The method is the whole
	// substance of this tool and the fake answers any of them, so only the wire
	// says the device was actually removed. The id goes into the path, so pin
	// the path too: /network/devices with no id is the whole device table.
	req := h.Only(t, "DELETE", "")
	req.AssertRawPath(t, "/network/devices/42")
	req.AssertNoBody(t)
	req.AssertNoQueryString(t)
}

func TestNetworkDeleteDevice_MissingID(t *testing.T) {
	h := piholeHandler(map[string]any{})
	c := newTestClient(t, h)

	text := callToolExpectError(t, networkDeleteDeviceHandler, c, nil)
	if !strings.Contains(text, "Parameter 'id' is required") {
		t.Errorf("expected required-id error, got: %s", text)
	}

	// A rejected argument must be rejected locally. The error text alone cannot
	// tell "we refused to send it" from "we sent it and Pi-hole refused", and
	// for a destructive tool those are not the same outcome.
	h.AssertNone(t, "", "")
}

func TestNetworkDeleteDevice_ZeroID(t *testing.T) {
	// RequireInt distinguishes a supplied 0 from an absent argument, unlike
	// the old GetFloat("id", 0) default that made the two indistinguishable
	// and forced 0 to be treated as "missing". A caller that names device 0
	// deliberately gets it deleted, matching the pattern already established
	// at info.go's dismiss-message tool.
	h := piholeHandler(map[string]any{
		"/network/devices/0": nil,
	})
	c := newTestClient(t, h)

	text := callTool(t, networkDeleteDeviceHandler, c, map[string]any{"id": 0.0})
	if !strings.Contains(text, "Device 0 deleted") {
		t.Errorf("expected deletion confirmation, got: %s", text)
	}
	h.Only(t, "DELETE", "").AssertRawPath(t, "/network/devices/0")
}

func TestNetworkDeleteDevice_NegativeID(t *testing.T) {
	h := piholeHandler(map[string]any{})
	c := newTestClient(t, h)

	text := callToolExpectError(t, networkDeleteDeviceHandler, c, map[string]any{"id": -1.0})
	if !strings.Contains(text, "must not be negative") {
		t.Errorf("expected negative-id error, got: %s", text)
	}

	// A rejected argument must be rejected locally, not forwarded and left to
	// the API to refuse.
	h.AssertNone(t, "", "")
}

// mcp-go's RequireInt truncates a JSON number toward zero, so id 12.9 used to
// delete device 12: a record the caller never named, gone for good.
func TestNetworkDeleteDevice_FractionalIDDeletesNothing(t *testing.T) {
	h := piholeHandler(map[string]any{"/network/devices/12": nil})
	c := newTestClient(t, h)

	text := callToolExpectError(t, networkDeleteDeviceHandler, c, map[string]any{"id": 12.9})
	if !strings.Contains(text, "whole number") || !strings.Contains(text, "Nothing was deleted") {
		t.Errorf("expected a whole-number refusal that says nothing was deleted, got: %s", text)
	}
	h.AssertNone(t, "", "")
}

func TestNetworkInfo_FailureIsReported(t *testing.T) {
	// Both requests' errors were discarded, so a Pi-hole that refused them
	// was reported as having no network information.
	c := newTestClient(t, piholeErrorServer(http.StatusUnauthorized, "unauthorized", "Unauthorized", ""))
	callToolExpectError(t, networkInfoHandler, c, nil)

	c = newTestClient(t, piholeHandler(map[string]any{"/network/routes": loadFixture(t, "network_routes")}))
	text := callTool(t, networkInfoHandler, c, nil)
	if !strings.Contains(text, "Interfaces could not be read") || !strings.Contains(text, "routes:**") {
		t.Errorf("one failed request should be named alongside what did come back, got:\n%s", text)
	}
}
