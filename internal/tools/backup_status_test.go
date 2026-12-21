package tools

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hexamatic/pihole-mcp/internal/pihole"
	"github.com/hexamatic/pihole-mcp/internal/pihole/piholefake"
	"github.com/hexamatic/pihole-mcp/internal/pihole/wiretest"
)

// The backup path used to accept any reply. An expired session, a refusal or a
// reverse proxy's login page all came back as "Backup saved", and
// pihole_instance_sync kept the same bytes as its rollback point and went on to
// change the target. These tests pin each way a backup can fail.

func TestTeleporterExport_ErrorReplyIsAnErrorAndWritesNothing(t *testing.T) {
	c := newTestClient(t, piholeErrorServer(http.StatusInternalServerError, "server_error", "Unable to create archive", ""))
	out := filepath.Join(t.TempDir(), "backup.zip")

	text := callToolExpectError(t, teleporterExportHandler, c, map[string]any{"output_path": out})
	if !strings.Contains(text, "Unable to create archive") {
		t.Errorf("error should carry Pi-hole's message, got: %s", text)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Errorf("a failed export left a file at output_path (stat err %v)", err)
	}
}

func TestTeleporterExport_NonZipReplyIsAnErrorAndWritesNothing(t *testing.T) {
	// A reverse proxy in front of Pi-hole answering 200 with its own login page.
	c := newTestClient(t, piholeRawHandler(nil, map[string]string{
		"/teleporter": "<html><body>Please sign in</body></html>",
	}))
	out := filepath.Join(t.TempDir(), "backup.zip")

	text := callToolExpectError(t, teleporterExportHandler, c, map[string]any{"output_path": out})
	if !strings.Contains(text, "not a zip archive") && !strings.Contains(text, "other than a zip archive") {
		t.Errorf("error should say the reply was not an archive, got: %s", text)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Errorf("a non-archive reply was written to output_path (stat err %v)", err)
	}
}

// exportEntries are the entries of a teleporter export captured from FTL v6.9.
var exportEntries = []string{
	"etc/pihole/pihole.toml", "etc/hosts", "etc/pihole/dhcp.leases", "etc/pihole/gravity.db", "etc/pihole/pihole-FTL.db",
}

// archiveBytes builds a zip archive holding the named entries.
func archiveBytes(t *testing.T, names ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range names {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("data for " + name))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// exportArchive is a teleporter export body with the entries FTL writes.
func exportArchive(t *testing.T) string {
	t.Helper()
	return string(archiveBytes(t, exportEntries...))
}

// unreadableArchives are export replies that start like a zip archive but
// could not be imported to roll anything back.
func unreadableArchives(t *testing.T) map[string]string {
	t.Helper()
	whole := exportArchive(t)
	return map[string]string{
		// A transfer cut short loses the central directory at the end.
		"truncated":   whole[:len(whole)/2],
		"header only": "PK\x03\x04fakezipdata",
		// FTL fails the export rather than leave out its configuration
		// (src/zip/teleporter.c), so an archive without it is not one.
		"no configuration": string(archiveBytes(t, "etc/hosts", "etc/pihole/gravity.db")),
		// Only the configuration was read back, so a damaged gravity
		// database passed, and the rollback could not restore the lists,
		// rules, groups and clients it holds.
		"damaged gravity database": damagedEntryArchive(t, "etc/pihole/gravity.db"),
	}
}

// damagedEntryArchive is a whole export, stored uncompressed, with one byte
// of the named entry's data changed, so only its CRC can tell.
func damagedEntryArchive(t *testing.T, damaged string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range exportEntries {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("data for " + name))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	body := buf.String()
	data := "data for " + damaged
	if strings.Count(body, data) != 1 {
		t.Fatalf("cannot find the data of %s to damage it", damaged)
	}
	return strings.Replace(body, data, "DATA"+data[4:], 1)
}

func TestSnapshotSizeNote_WarnsOnlyWhenTooLargeToImport(t *testing.T) {
	// Pi-hole refuses an import over 50 MiB, so a larger rollback backup
	// cannot go back through pihole_teleporter_import.
	dir := t.TempDir()
	small, large := filepath.Join(dir, "small.zip"), filepath.Join(dir, "large.zip")
	for path, size := range map[string]int64{small: 1 << 20, large: maxTeleporterFileSize + 1} {
		f, err := os.Create(path) //nolint:gosec // built from t.TempDir()
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(size); err != nil {
			t.Fatal(err)
		}
		_ = f.Close()
	}
	if note := snapshotSizeNote(small); note != "" {
		t.Errorf("a 1 MiB backup needs no warning, got %q", note)
	}
	if note := snapshotSizeNote(large); !strings.Contains(note, "pihole-FTL --teleporter") || !strings.Contains(note, "50 MiB") {
		t.Errorf("a backup over the import limit should say how to restore it, got %q", note)
	}
}

func TestTeleporterExport_UnreadableArchiveIsAnErrorAndWritesNothing(t *testing.T) {
	// Only the first four bytes were checked. A reply that began like an
	// archive was saved as "Backup saved" whether or not it could be opened.
	for name, body := range unreadableArchives(t) {
		t.Run(name, func(t *testing.T) {
			rec := piholeRawHandler(nil, map[string]string{"/teleporter": body})
			out := filepath.Join(t.TempDir(), "backup.zip")

			text := callToolExpectError(t, teleporterExportHandler, newTestClient(t, rec), map[string]any{"output_path": out})
			if strings.Contains(text, "Backup saved") || !strings.Contains(text, "Run the export again") {
				t.Errorf("error should say the backup failed and to retry, got: %s", text)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Errorf("an unreadable archive was left at output_path (stat err %v)", err)
			}
			rec.Only(t, "GET", "/teleporter")
		})
	}
}

func TestTeleporterImport_UnreadableSnapshotStopsTheImport(t *testing.T) {
	// The rollback point is what makes an import safe to run. One that could
	// not be opened was accepted all the same, and the import went ahead.
	for name, body := range unreadableArchives(t) {
		t.Run(name, func(t *testing.T) {
			// The archive to import lives in the backup directory too, since
			// an import reads only from there once one is set.
			dir := withBackupDir(t)
			backup := filepath.Join(dir, "import.zip")
			if err := os.WriteFile(backup, archiveBytes(t, exportEntries...), 0o600); err != nil {
				t.Fatal(err)
			}
			rec := piholeRawHandler(
				map[string]any{
					"POST /teleporter": map[string]any{"files": []any{"etc/pihole/pihole.toml"}, "took": 0.1},
					"/info/ftl":        map[string]any{"ftl": map[string]any{"uptime": 0}},
				},
				map[string]string{"GET /teleporter": body},
			)

			text := callToolExpectError(t, teleporterImportHandler, newTestClient(t, rec), map[string]any{"file_path": backup})
			if !strings.Contains(text, "nothing was imported") || !strings.Contains(text, "snapshot=false") {
				t.Errorf("error should say nothing was imported and how to proceed, got: %s", text)
			}
			rec.AssertNone(t, "POST", "/teleporter")
			if left, _ := os.ReadDir(dir); len(left) != 1 {
				t.Errorf("the unreadable snapshot was left behind beside import.zip: %v", left)
			}
		})
	}
}

func TestSync_UnreadableSnapshotChangesNothing(t *testing.T) {
	src := piholefake.New()
	t.Cleanup(src.Close)
	tgt := piholefake.New()
	t.Cleanup(tgt.Close)
	seedSource(src)

	// Half an archive, as a transfer cut short leaves it.
	whole := exportArchive(t)
	inner := tgt.Handler()
	tgtSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/teleporter" {
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write([]byte(whole[:len(whole)/2]))
			return
		}
		inner.ServeHTTP(w, r)
	}))
	t.Cleanup(tgtSrv.Close)
	reg := pihole.NewRegistry([]pihole.InstanceConfig{
		{Name: "primary", URL: src.URL(), Password: "x"},
		{Name: "secondary", URL: tgtSrv.URL, Password: "x"},
	})
	t.Cleanup(reg.Close)
	dir := withBackupDir(t)

	plan := syncOutput(t, reg, map[string]any{"target": "secondary"})
	res := callRaw(t, instanceSyncHandler(reg), map[string]any{
		"target": "secondary", "mode": "apply", "confirm_token": plan.ConfirmToken,
	})
	if !res.IsError || !strings.Contains(resultText(res), "nothing was changed") {
		t.Fatalf("apply went ahead after an unreadable rollback snapshot: %s", resultText(res))
	}
	if tgt.DomainCount() != 0 || tgt.ListCount() != 0 || tgt.GroupCount() != 0 || len(tgt.Hosts()) != 0 {
		t.Errorf("target was changed after an unreadable snapshot: domains=%d lists=%d groups=%d hosts=%v",
			tgt.DomainCount(), tgt.ListCount(), tgt.GroupCount(), tgt.Hosts())
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Errorf("the unreadable snapshot was left behind: %v", left)
	}
}

func TestTeleporterExport_AppPasswordRefusalExplainsAppSudo(t *testing.T) {
	// FTL v6.8 refuses an export to an application-password session unless
	// webserver.api.app_sudo is on, with this exact message and hint.
	c := newTestClient(t, piholeErrorServer(http.StatusForbidden, "forbidden", "Unable to export configuration",
		"The current app session is not allowed to export Pi-hole config settings (webserver.api.app_sudo is false)"))

	text := callToolExpectError(t, teleporterExportHandler, c, map[string]any{
		"output_path": filepath.Join(t.TempDir(), "backup.zip"),
	})
	for _, want := range []string{"application password", "webserver.api.app_sudo", "admin password"} {
		if !strings.Contains(text, want) {
			t.Errorf("app_sudo refusal should mention %q, got: %s", want, text)
		}
	}
}

func TestTeleporterExport_LogsInAgainAfterAnExpiredSession(t *testing.T) {
	// FTL forgets sessions when it restarts. The first export after that gets a
	// 401, which used to be saved to disk as the backup.
	var logins atomic.Int32
	archive := exportArchive(t)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth" {
			n := logins.Add(1)
			writeTestJSON(w, map[string]any{"session": map[string]any{"valid": true, "sid": "sid-" + strconv.Itoa(int(n))}})
			return
		}
		if r.Header.Get("X-FTL-SID") == "sid-1" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"key":"unauthorized","message":"Unauthorized"}}`))
			return
		}
		_, _ = w.Write([]byte(archive))
	})
	c := newTestClient(t, h)
	out := filepath.Join(t.TempDir(), "backup.zip")

	callTool(t, teleporterExportHandler, c, map[string]any{"output_path": out})
	got, err := os.ReadFile(out) //nolint:gosec // built from t.TempDir()
	if err != nil {
		t.Fatalf("reading the backup: %v", err)
	}
	if !bytes.HasPrefix(got, zipSignature) {
		t.Errorf("backup = %q, want the archive from the replayed request", got)
	}
	if n := logins.Load(); n != 2 {
		t.Errorf("logins = %d, want 2 (the original and one after the 401)", n)
	}
}

func TestTeleporterImport_ListsTheFilesPiholeReports(t *testing.T) {
	backup := writeTestBackup(t)
	c := newTestClient(t, piholeHandler(map[string]any{
		"/teleporter": map[string]any{
			"files": []any{"etc/pihole/pihole.toml", "gravity.db->adlist"},
			"took":  0.2,
		},
		"/info/ftl": map[string]any{"ftl": map[string]any{"uptime": 0}},
	}))

	text := callTool(t, teleporterImportHandler, c, map[string]any{"file_path": backup, "snapshot": false})
	for _, want := range []string{"etc/pihole/pihole.toml", "gravity.db->adlist", "2 item", "restarted to apply it"} {
		if !strings.Contains(text, want) {
			t.Errorf("import result should list %q, got: %s", want, text)
		}
	}
}

func TestTeleporterImport_NothingImportedIsAnError(t *testing.T) {
	backup := writeTestBackup(t)
	c := newTestClient(t, piholeHandler(map[string]any{
		"/teleporter": map[string]any{"files": []any{}, "took": 0.1},
	}))

	text := callToolExpectError(t, teleporterImportHandler, c, map[string]any{"file_path": backup, "snapshot": false})
	if !strings.Contains(text, "importing nothing") {
		t.Errorf("an empty import should say nothing was imported, got: %s", text)
	}
}

func writeTestBackup(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "backup.zip")
	if err := os.WriteFile(path, []byte("PK\x03\x04fakezipdata"), 0o600); err != nil {
		t.Fatalf("writing test backup: %v", err)
	}
	return path
}

// failingExport wraps a fake so its teleporter export answers with status
// while every other endpoint behaves normally.
func failingExport(f *piholefake.Fake, status int) http.Handler {
	inner := f.Handler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/teleporter" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"error":{"key":"server_error","message":"Unable to create archive"}}`))
			return
		}
		inner.ServeHTTP(w, r)
	})
}

func TestSync_SnapshotFailureChangesNothing(t *testing.T) {
	src := piholefake.New()
	t.Cleanup(src.Close)
	tgt := piholefake.New()
	t.Cleanup(tgt.Close)
	seedSource(src)

	tgtSrv := httptest.NewServer(failingExport(tgt, http.StatusInternalServerError))
	t.Cleanup(tgtSrv.Close)
	reg := pihole.NewRegistry([]pihole.InstanceConfig{
		{Name: "primary", URL: src.URL(), Password: "x"},
		{Name: "secondary", URL: tgtSrv.URL, Password: "x"},
	})
	t.Cleanup(reg.Close)

	plan := syncOutput(t, reg, map[string]any{"target": "secondary"})
	res := callRaw(t, instanceSyncHandler(reg), map[string]any{
		"target": "secondary", "mode": "apply", "confirm_token": plan.ConfirmToken,
	})
	if !res.IsError {
		t.Fatalf("apply went ahead after the rollback snapshot failed: %s", resultText(res))
	}
	if text := resultText(res); !strings.Contains(text, "nothing was changed") || !strings.Contains(text, "snapshot=false") {
		t.Errorf("snapshot failure should say nothing changed and how to proceed, got: %s", text)
	}
	if tgt.DomainCount() != 0 || tgt.ListCount() != 0 || tgt.GroupCount() != 0 || len(tgt.Hosts()) != 0 {
		t.Errorf("target was changed after a failed snapshot: domains=%d lists=%d groups=%d hosts=%v",
			tgt.DomainCount(), tgt.ListCount(), tgt.GroupCount(), tgt.Hosts())
	}
}

func TestSync_DefaultSnapshotIsARealArchive(t *testing.T) {
	// Every other sync test passes snapshot=false, so the default path, the one
	// users get, went untested.
	reg, f1, f2 := twoFakeRegistry(t)
	seedSource(f1)

	plan := syncOutput(t, reg, map[string]any{"target": "secondary"})
	applied := syncOutput(t, reg, map[string]any{
		"target": "secondary", "mode": "apply", "confirm_token": plan.ConfirmToken,
	})
	if applied.SnapshotPath == "" {
		t.Fatal("apply with the default snapshot setting recorded no snapshot")
	}
	t.Cleanup(func() { _ = os.Remove(applied.SnapshotPath) })

	got, err := os.ReadFile(applied.SnapshotPath)
	if err != nil {
		t.Fatalf("reading the snapshot: %v", err)
	}
	if !bytes.HasPrefix(got, zipSignature) {
		t.Errorf("snapshot does not start with a zip header: %q", got)
	}
	if applied.Failed != 0 || f2.DomainCount() != 1 {
		t.Errorf("apply after a good snapshot: failed=%d target domains=%d", applied.Failed, f2.DomainCount())
	}
}

func TestTeleporterImport_BacksUpTheCurrentConfigurationFirst(t *testing.T) {
	// An import replaces whole parts of the configuration with no way back
	// through the API, so the current state is exported before it.
	f := piholefake.New()
	t.Cleanup(f.Close)
	rec := wiretest.Proxy(f.Handler())
	c := newTestClient(t, rec)

	text := callTool(t, teleporterImportHandler, c, map[string]any{"file_path": writeTestBackup(t)})
	_, after, ok := strings.Cut(text, "backed up at ")
	if !ok {
		t.Fatalf("expected the reply to give the backup's path, got: %s", text)
	}
	path, _, _ := strings.Cut(after, ";")
	t.Cleanup(func() { _ = os.Remove(path) })
	data, err := os.ReadFile(path) //nolint:gosec // a path this test just received from the tool
	if err != nil || !bytes.HasPrefix(data, []byte("PK\x03\x04")) {
		t.Fatalf("backup at %q is not a zip archive (%v)", path, err)
	}

	var order []string
	for _, r := range rec.Select("", "/teleporter") {
		order = append(order, r.Method)
	}
	if strings.Join(order, ",") != "GET,POST" {
		t.Errorf("teleporter requests = %v, want the export before the import", order)
	}
}

func TestTeleporterImport_AFailedBackupImportsNothing(t *testing.T) {
	f := piholefake.New()
	t.Cleanup(f.Close)
	rec := wiretest.Proxy(failingExport(f, http.StatusInternalServerError))
	c := newTestClient(t, rec)

	text := callToolExpectError(t, teleporterImportHandler, c, map[string]any{"file_path": writeTestBackup(t)})
	if !strings.Contains(text, "so nothing was imported") || !strings.Contains(text, ". To import without a rollback point, pass snapshot=false.") {
		t.Errorf("expected the failed backup to stop the import and say how to skip it, got: %s", text)
	}
	rec.AssertNone(t, "POST", "/teleporter")
}

func TestTeleporterImport_PlanListsWhatWouldBeReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backup.zip")
	out, err := os.Create(path) //nolint:gosec // a path inside the test's own temp dir
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	for _, name := range []string{"etc/pihole/pihole.toml", "etc/pihole/gravity.db", "etc/pihole/dhcp.leases", "etc/hosts"} {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte("data"))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = out.Close()

	rec := piholeHandler(map[string]any{
		"/config/files/gravity": gravitySetting("/etc/pihole/gravity.db", false),
	})
	text := callTool(t, teleporterImportHandler, newTestClient(t, rec), map[string]any{
		"file_path": path, "mode": "plan", "dhcp_leases": false,
	})
	for _, want := range []string{
		"Nothing has been changed",
		"etc/pihole/pihole.toml: replaces the Pi-hole configuration",
		"etc/pihole/gravity.db: replaces the lists, rules, groups and clients",
		"etc/pihole/dhcp.leases: skipped, since dhcp_leases=false",
		"etc/hosts: not imported",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in the plan, got:\n%s", want, text)
		}
	}
	// The archive is read locally; the only request is for where this
	// Pi-hole keeps its gravity database.
	rec.Only(t, "GET", "/config/files/gravity")
	if n := len(rec.Requests()); n != 1 {
		t.Errorf("a plan changes nothing, but %d request(s) reached Pi-hole:\n%s", n, rec.Dump())
	}
}

// writeArchive writes a zip holding the named entries and returns its path.
func writeArchive(t *testing.T, dir string, pattern string, names ...string) string {
	t.Helper()
	out, err := os.CreateTemp(dir, pattern)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	for _, name := range names {
		w, _ := zw.Create(name)
		_, _ = w.Write([]byte("data"))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = out.Close()
	return out.Name()
}

func TestTeleporterImport_PlanFollowsThePiholesGravityPath(t *testing.T) {
	// FTL takes the gravity database from the archive entry named by its own
	// files.gravity setting, so a Pi-hole keeping it elsewhere imports a
	// different entry from the default one.
	path := writeArchive(t, t.TempDir(), "backup-*.zip", "data/gravity.db", "etc/pihole/gravity.db")
	rec := piholeHandler(map[string]any{
		"/config/files/gravity": gravitySetting("/data/gravity.db", false),
	})
	text := callTool(t, teleporterImportHandler, newTestClient(t, rec), map[string]any{
		"file_path": path, "mode": "plan", "config": false, "dhcp_leases": false,
	})
	if !strings.Contains(text, "data/gravity.db: replaces the lists") || !strings.Contains(text, "etc/pihole/gravity.db: not imported") {
		t.Errorf("expected the plan to follow files.gravity, got:\n%s", text)
	}
}

// writeArchiveEntries writes a zip holding the entries in order, each a
// name and its content, and returns its path.
func writeArchiveEntries(t *testing.T, entries ...[2]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "backup.zip")
	out, err := os.Create(path) //nolint:gosec // a path inside the test's own temp dir
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(out)
	for _, e := range entries {
		w, _ := zw.Create(e[0])
		_, _ = w.Write([]byte(e[1]))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = out.Close()
	return path
}

func TestTeleporterImport_PlanFollowsTheArchivesGravityPath(t *testing.T) {
	// An imported pihole.toml replaces FTL's configuration part-way through
	// the import, and FTL matches the entries after it against the archive's
	// own files.gravity, not the one it started with.
	toml := "[dns]\n  upstreams = []\n\n[files] # paths\n  database = \"/etc/pihole/pihole-FTL.db\"\n" +
		"  gravity = \"/data/gravity.db\" ### CHANGED, default = \"/etc/pihole/gravity.db\"\n  gravity_tmp = \"/tmp\"\n"
	path := writeArchiveEntries(t,
		[2]string{"etc/pihole/pihole.toml", toml},
		[2]string{"etc/pihole/gravity.db", "data"},
		[2]string{"data/gravity.db", "data"},
	)
	rec := piholeHandler(map[string]any{
		"/config/files/gravity": gravitySetting("/etc/pihole/gravity.db", false),
	})

	text := callTool(t, teleporterImportHandler, newTestClient(t, rec), map[string]any{"file_path": path, "mode": "plan"})
	for _, want := range []string{
		"data/gravity.db: replaces the lists",
		"etc/pihole/gravity.db: not imported",
		"keeps the gravity database at `/data/gravity.db`",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in the plan, got:\n%s", want, text)
		}
	}

	// Without the configuration, the Pi-hole's own setting holds throughout.
	text = callTool(t, teleporterImportHandler, newTestClient(t, rec), map[string]any{"file_path": path, "mode": "plan", "config": false})
	if !strings.Contains(text, "etc/pihole/gravity.db: replaces the lists") || !strings.Contains(text, "data/gravity.db: not imported") ||
		strings.Contains(text, "keeps the gravity database") {
		t.Errorf("with config=false the plan should follow the Pi-hole's own files.gravity, got:\n%s", text)
	}
}

// gravitySetting is FTL's reply to GET /config/files/gravity?detailed=true:
// the value, with envVar set when an environment variable forces it.
func gravitySetting(path string, envVar bool) map[string]any {
	return map[string]any{"config": map[string]any{"files": map[string]any{"gravity": map[string]any{
		"value": path,
		"flags": map[string]any{"restart_dnsmasq": true, "session_reset": false, "env_var": envVar},
	}}}}
}

func TestTeleporterImport_PlanKeepsAGravityPathForcedByTheEnvironment(t *testing.T) {
	// From FTL v6.8, an import keeps a setting forced by an environment
	// variable (src/config/toml_reader.c), so FTLCONF_files_gravity still
	// decides which entry is imported after the archive's pihole.toml. FTL
	// v6.7 took the archive's value, as for any other setting.
	toml := "[files]\n  gravity = \"/data/gravity.db\"\n"
	path := writeArchiveEntries(t,
		[2]string{"etc/pihole/pihole.toml", toml},
		[2]string{"etc/pihole/gravity.db", "data"},
		[2]string{"data/gravity.db", "data"},
	)
	version := func(v string) map[string]any {
		return map[string]any{"version": map[string]any{"ftl": map[string]any{"local": map[string]any{"version": v}}}}
	}
	for _, tt := range []struct {
		ftl                 string
		imported, notImport string
		saysTheEnvironment  bool
	}{
		{"v6.9.1", "etc/pihole/gravity.db", "data/gravity.db", true},
		{"v6.8", "etc/pihole/gravity.db", "data/gravity.db", true},
		{"v6.7", "data/gravity.db", "etc/pihole/gravity.db", false},
	} {
		t.Run(tt.ftl, func(t *testing.T) {
			rec := piholeHandler(map[string]any{
				"/config/files/gravity": gravitySetting("/etc/pihole/gravity.db", true),
				"/info/version":         version(tt.ftl),
			})
			text := callTool(t, teleporterImportHandler, newTestClient(t, rec), map[string]any{"file_path": path, "mode": "plan"})
			if !strings.Contains(text, tt.imported+": replaces the lists") || !strings.Contains(text, tt.notImport+": not imported") {
				t.Errorf("expected %s to be imported and %s not, got:\n%s", tt.imported, tt.notImport, text)
			}
			if got := strings.Contains(text, "FTLCONF_files_gravity"); got != tt.saysTheEnvironment {
				t.Errorf("the plan should name the environment variable: %v, got:\n%s", tt.saysTheEnvironment, text)
			}
		})
	}
}

func TestTeleporterImport_PlanSaysWhenItCannotTellWhetherTheEnvironmentWins(t *testing.T) {
	// Whether an import keeps a forced files.gravity depends on the FTL
	// release, so when the release cannot be read each entry whose fate
	// depends on it says what each release does, and nothing else does.
	toml := "[files]\n  gravity = \"/data/gravity.db\"\n"
	both := writeArchiveEntries(t,
		[2]string{"etc/pihole/pihole.toml", toml},
		[2]string{"etc/pihole/gravity.db", "data"},
		[2]string{"data/gravity.db", "data"},
	)
	unreadable := writeArchiveEntries(t,
		[2]string{"etc/pihole/pihole.toml", "[files]\n  gravity = \"\"\"\n/data/gravity.db\"\"\"\n"},
		[2]string{"etc/pihole/gravity.db", "data"},
		[2]string{"data/gravity.db", "data"},
	)
	onlyEtc := writeArchiveEntries(t,
		[2]string{"etc/pihole/pihole.toml", toml},
		[2]string{"etc/pihole/gravity.db", "data"},
	)
	const (
		replaces = "replaces the lists, rules, groups and clients (4 B)"
		newer    = " on FTL v6.8 and later; "
		older    = " on FTL v6.7 and earlier"
	)
	for _, tt := range []struct {
		name    string
		path    string
		args    map[string]any
		want    []string
		notWant []string
	}{
		{"both entries", both, nil, []string{
			"- etc/pihole/gravity.db: " + replaces + newer + "not imported" + older,
			"- data/gravity.db: not imported" + newer + replaces + older,
			"- etc/pihole/pihole.toml: replaces the Pi-hole configuration",
			"could not be read",
		}, nil},
		{"gravity=false", both, map[string]any{"gravity": false}, []string{
			"- etc/pihole/gravity.db: skipped, since gravity=false\n",
			"- data/gravity.db: not imported\n",
			"makes no difference to what these options import",
		}, []string{"replaces the lists", "would import", "FTL v6.7 and earlier\n"}},
		{"the archive's setting unreadable", unreadable, nil, []string{
			"cannot read the archive's setting",
		}, []string{"makes no difference"}},
		{"the archive's entry absent", onlyEtc, nil, []string{
			"- etc/pihole/gravity.db: " + replaces + newer + "not imported" + older,
		}, []string{"data/gravity.db:"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rec := piholeHandler(map[string]any{"/config/files/gravity": gravitySetting("/etc/pihole/gravity.db", true)})
			args := map[string]any{"file_path": tt.path, "mode": "plan"}
			for k, v := range tt.args {
				args[k] = v
			}
			text := callTool(t, teleporterImportHandler, newTestClient(t, rec), args)
			for _, want := range tt.want {
				if !strings.Contains(text, want) {
					t.Errorf("expected %q in the plan, got:\n%s", want, text)
				}
			}
			for _, bad := range tt.notWant {
				if strings.Contains(text, bad) {
					t.Errorf("did not expect %q in the plan, got:\n%s", bad, text)
				}
			}
		})
	}
}

func TestArchiveGravityPath(t *testing.T) {
	for _, tc := range []struct {
		name, toml, want string
		ok, unreadable   bool
	}{
		{"files table", "[files]\n  gravity = \"/data/g.db\"\n", "/data/g.db", true, false},
		{"literal string", "[files]\ngravity = '/data/g.db' # moved\n", "/data/g.db", true, false},
		{"dotted key", "files.gravity = \"/data/g.db\"\n[dns]\n", "/data/g.db", true, false},
		{"absent", "[files]\n  database = \"/x.db\"\n", "", false, false},
		{"other table", "[webserver]\n  gravity = \"/data/g.db\"\n", "", false, false},
		{"not gravity_tmp", "[files]\n  gravity_tmp = \"/tmp\"\n", "", false, false},
		{"commented out", "[files]\n  # gravity = \"/data/g.db\"\n", "", false, false},
		{"escaped", "[files]\n  gravity = \"/data/\\u0067.db\"\n", "/data/g.db", true, false},
		{"escaped quote", "[files]\n  gravity = \"/data/\\\"q\\\".db\" # x\n", "/data/\"q\".db", true, false},
		{"multi-line", "[files]\n  gravity = \"\"\"\n/data/g.db\"\"\"\n", "", false, true},
		{"empty", "[files]\n  gravity = \"\"\n", "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeArchiveEntries(t, [2]string{"etc/pihole/pihole.toml", tc.toml})
			zr, err := zip.OpenReader(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = zr.Close() }()
			got, ok, unreadable := archiveGravityPath(zr.File[0])
			if got != tc.want || ok != tc.ok || unreadable != tc.unreadable {
				t.Errorf("archiveGravityPath = %q, %v, %v; want %q, %v, %v", got, ok, unreadable, tc.want, tc.ok, tc.unreadable)
			}
		})
	}
}

func TestTeleporterImport_PlanSaysWhenItCannotReadTheArchivesGravityPath(t *testing.T) {
	path := writeArchiveEntries(t,
		[2]string{"etc/pihole/pihole.toml", "[files]\n  gravity = \"\"\"\n/data/g.db\"\"\"\n"},
		[2]string{"etc/pihole/gravity.db", "data"},
	)
	rec := piholeHandler(map[string]any{
		"/config/files/gravity": gravitySetting("/etc/pihole/gravity.db", false),
	})
	text := callTool(t, teleporterImportHandler, newTestClient(t, rec), map[string]any{"file_path": path, "mode": "plan"})
	if !strings.Contains(text, "in a form this plan cannot read") {
		t.Errorf("expected the plan to say it could not read files.gravity, got:\n%s", text)
	}
}

func TestTeleporterImport_PlanSaysWhenItAssumesTheGravityPath(t *testing.T) {
	path := writeArchive(t, t.TempDir(), "backup-*.zip", "etc/pihole/gravity.db")
	text := callTool(t, teleporterImportHandler, newTestClient(t, piholeHandler(nil)), map[string]any{"file_path": path, "mode": "plan"})
	if !strings.Contains(text, "could not be read, so this assumes the default") {
		t.Errorf("expected the plan to say it assumed the default path, got:\n%s", text)
	}
}

func TestTeleporterImport_PlanWarnsOfTheRestartEvenWhenNothingIsReplaced(t *testing.T) {
	// FTL restarts after every import, whatever it replaced.
	path := writeArchive(t, t.TempDir(), "backup-*.zip", "etc/hosts")
	text := callTool(t, teleporterImportHandler, newTestClient(t, piholeHandler(nil)), map[string]any{"file_path": path, "mode": "plan"})
	if !strings.Contains(text, "replace nothing, but Pi-hole still restarts FTL") {
		t.Errorf("expected a restart warning, got:\n%s", text)
	}
}

func TestTeleporterImport_KeepsAnOldExportItIsImporting(t *testing.T) {
	// The backup taken before an import clears day-old backups from the temp
	// directory, and used to delete the very export being imported.
	// Named as the server names its own exports, so the clean-up would take it.
	input := writeArchive(t, os.TempDir(), "pihole-mcp-backup-*.zip", "etc/pihole/pihole.toml")
	t.Cleanup(func() { _ = os.Remove(input) })
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(input, old, old); err != nil {
		t.Fatal(err)
	}
	f := piholefake.New()
	t.Cleanup(f.Close)

	text := callTool(t, teleporterImportHandler, newTestClient(t, f.Handler()), map[string]any{"file_path": input})
	if _, err := os.Stat(input); err != nil {
		t.Errorf("the archive being imported was deleted: %v", err)
	}
	if _, after, ok := strings.Cut(text, "backed up at "); ok {
		snapshot, _, _ := strings.Cut(after, ";")
		_ = os.Remove(snapshot)
	}
}

func TestTeleporterImport_NothingImportedStillNamesTheBackup(t *testing.T) {
	// The backup holds the password hash and the query database, and an
	// error that did not mention it left a file nobody would delete.
	f := piholefake.New()
	t.Cleanup(f.Close)
	inner := f.Handler()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/teleporter" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"files":[],"took":0.1}`))
			return
		}
		inner.ServeHTTP(w, r)
	})
	text := callToolExpectError(t, teleporterImportHandler, newTestClient(t, h), map[string]any{"file_path": writeTestBackup(t)})
	_, after, ok := strings.Cut(text, "The backup taken before the import is at ")
	if !ok {
		t.Fatalf("expected the error to name the backup, got: %s", text)
	}
	_ = os.Remove(strings.TrimSuffix(after, "."))
}

func TestCheckBackupArchive_NamesADamagedEntryAsUntrustedText(t *testing.T) {
	// An entry name comes from the network, and went into the error with
	// its line breaks and text direction controls intact.
	name := "etc/pihole/\u202egravity\n.db"
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range []string{backupConfigEntry, name} {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: n, Method: zip.Store})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("contents of the entry"))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	// Damage the second entry's data, so its CRC fails.
	body := buf.Bytes()
	i := bytes.LastIndex(body, []byte("contents of the entry"))
	body[i] = 'C'

	err := checkBackupArchive(bytes.NewReader(body), int64(len(body)))
	if err == nil {
		t.Fatal("expected the damaged entry to fail the check")
	}
	if strings.ContainsAny(err.Error(), "\u202e\n") {
		t.Errorf("the error carries the entry name's control characters: %q", err.Error())
	}
}
