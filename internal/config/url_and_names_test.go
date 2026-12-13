package config

import (
	"strings"
	"testing"
)

func TestRedactURL_HidesCredentials(t *testing.T) {
	for raw, want := range map[string]string{ //nolint:gosec // G101: made-up credentials, there to be redacted
		"http://admin:s3cret@pi.hole":      "http://admin:xxxxx@pi.hole",
		"https://admin@pi.hole:8443/admin": "https://admin@pi.hole:8443/admin",
		"admin:s3cret@pi.hole":             "xxxxx@pi.hole",
		// An @ after a / is hidden too: "http://admin:123/ss@pi.hole" parses
		// cleanly with "admin:123" as the host, so the two cannot be told
		// apart, and hiding a host costs nothing next to printing a password.
		"http://pi.hole/path@not-credentials": "http://xxxxx@not-credentials",
		// Unescaped / ? # in the password: url.Parse fails or misreads the
		// host, and every one of these used to come back whole.
		"http://admin:pa?ss@pi.hole":  "http://xxxxx@pi.hole",
		"http://admin:pa/ss@pi.hole":  "http://xxxxx@pi.hole",
		"http://admin:pa#ss@pi.hole":  "http://xxxxx@pi.hole",
		"http://admin:123/ss@pi.hole": "http://xxxxx@pi.hole",
		"http://192.168.1.2":          "http://192.168.1.2",
		// With the scheme left off, a "://" inside the password is not a
		// scheme, and keeping everything up to it printed part of it.
		"admin:marble://trail@pi.hole": "xxxxx@pi.hole",
		// Userinfo that parses, with another @ after the host.
		"http://admin:a@b/c@pi.hole": "http://xxxxx@pi.hole",
	} {
		if got := RedactURL(raw); got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestLoadInstance_ErrorsDoNotPrintThePassword(t *testing.T) {
	// A URL with credentials but no scheme fails validation, and the error
	// quoted it whole.
	t.Setenv("PIHOLE_URL", "admin:s3cret@pi.hole")
	t.Setenv("PIHOLE_PASSWORD", "x")
	_, err := loadInstance("PIHOLE", "primary")
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("err = %v, want an error without the password", err)
	}
}

func TestLoad_InvalidURLErrorDoesNotPrintThePassword(t *testing.T) {
	// A reverse-proxy password with an unescaped / ? or # makes the URL fail
	// to parse, and the configuration error quoted the URL whole, so the
	// password reached the MCP client's log or `docker logs`.
	for _, raw := range []string{"http://admin:pa?ss@pi.hole", "http://admin:pa/ss@pi.hole"} { //nolint:gosec // G101: made-up credentials, there to be redacted
		t.Run(raw, func(t *testing.T) {
			t.Setenv("PIHOLE_URL", raw)
			t.Setenv("PIHOLE_PASSWORD", "x")
			_, err := loadInstance("PIHOLE", "primary")
			if err != nil && (strings.Contains(err.Error(), "pa?ss") || strings.Contains(err.Error(), "pa/ss")) {
				t.Errorf("configuration error discloses the proxy password: %v", err)
			}
		})
	}
}

func TestLoadInstance_RefusesAnAtAfterTheHost(t *testing.T) {
	// "admin:123" is a valid host and port, so these parse, and the server
	// would connect to a host called admin, then print the whole URL,
	// password included, in the transport error.
	for _, raw := range []string{"http://admin:123/ss@pi.hole", "http://admin:123?ss@pi.hole", "http://admin:a@b/c@pi.hole"} { //nolint:gosec // G101: made-up credentials, there to be redacted
		t.Run(raw, func(t *testing.T) {
			t.Setenv("PIHOLE_URL", raw)
			t.Setenv("PIHOLE_PASSWORD", "x")
			_, err := loadInstance("PIHOLE", "primary")
			if err == nil {
				t.Fatal("expected the URL to be refused")
			}
			if !strings.Contains(err.Error(), "percent-encode") {
				t.Errorf("error should say how to fix it: %v", err)
			}
			for _, secret := range []string{"123/ss", "123?ss", "a@b/c"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("error discloses the password: %v", err)
				}
			}
		})
	}
	// An escaped @, in the password or in a reverse proxy's path, is accepted.
	for _, ok := range []string{"http://admin:p%40ss@pi.hole", "https://proxyuser:example@proxy.example/sites/team%40lab"} { //nolint:gosec // G101: made-up credentials
		t.Setenv("PIHOLE_URL", ok)
		t.Setenv("PIHOLE_PASSWORD", "x")
		if _, err := loadInstance("PIHOLE", "primary"); err != nil {
			t.Errorf("%s should be accepted: %v", ok, err)
		}
	}
}

func TestValidateInstanceName(t *testing.T) {
	for name, ok := range map[string]bool{
		"primary":               true,
		"Living Room":           true, // escaped in resource URIs, so it keeps working
		"pi-hole.2":             true,
		"all":                   false, // instance=all means every instance
		"ALL":                   false,
		"clients":               false, // pihole://clients/status would match a template
		" padded":               false,
		"tab\there":             false,
		strings.Repeat("x", 65): false,
	} {
		if err := validateInstanceName(name); (err == nil) != ok {
			t.Errorf("validateInstanceName(%q) = %v, want ok=%v", name, err, ok)
		}
	}
}

func TestLoad_RefusesAnInstanceNamedAll(t *testing.T) {
	t.Setenv("PIHOLE_1_URL", "http://a.example")
	t.Setenv("PIHOLE_1_PASSWORD", "x")
	t.Setenv("PIHOLE_1_NAME", "all")
	if _, err := loadNumberedInstances(); err == nil || !strings.Contains(err.Error(), "PIHOLE_1_NAME") {
		t.Errorf("err = %v, want PIHOLE_1_NAME refused", err)
	}
}

func TestLoad_BackupDir(t *testing.T) {
	t.Setenv("PIHOLE_URL", "http://pi.hole")
	t.Setenv("PIHOLE_PASSWORD", "x")

	dir := t.TempDir()
	t.Setenv("PIHOLE_BACKUP_DIR", dir)
	if cfg, err := Load(); err != nil || cfg.BackupDir != dir {
		t.Fatalf("Load = %+v, %v; want BackupDir %s", cfg, err, dir)
	}
	for _, bad := range []string{"relative/dir", dir + "/missing"} {
		t.Setenv("PIHOLE_BACKUP_DIR", bad)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "PIHOLE_BACKUP_DIR") {
			t.Errorf("PIHOLE_BACKUP_DIR=%q: err = %v, want it refused", bad, err)
		}
	}
}
