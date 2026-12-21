package tools

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/hexamatic/pihole-mcp/internal/format"
	"github.com/hexamatic/pihole-mcp/internal/pihole"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// zipSignature is the local file header every zip archive starts with. FTL
// checks the same four bytes before it will import an upload.
var zipSignature = []byte("PK\x03\x04")

// openBackupStream requests a teleporter export and confirms the reply is a
// zip archive before anything is written to disk. done closes the response.
//
// Both callers used to copy whatever came back straight into a file and
// report success. An error reply therefore became a 70-byte "backup", and
// pihole_instance_sync kept one as its rollback point and went on to change
// the target. The status check in DoRaw stops the error replies; the
// signature check stops anything else that is not an archive, such as a
// login page from a reverse proxy, before a file exists.
func openBackupStream(ctx context.Context, c *pihole.Client) (archive io.Reader, done func(), err error) {
	resp, err := c.DoRaw(ctx, http.MethodGet, "/teleporter", nil) //nolint:bodyclose // closed below on failure, otherwise by the returned done
	if err != nil {
		return nil, nil, err
	}
	br := bufio.NewReader(resp.Body)
	head, err := br.Peek(len(zipSignature))
	if err != nil || !bytes.Equal(head, zipSignature) {
		_ = resp.Body.Close()
		return nil, nil, fmt.Errorf("pi-hole answered the backup request with something other than a zip archive "+
			"(HTTP %d, Content-Type %q), so nothing was saved", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	return br, func() { _ = resp.Body.Close() }, nil
}

// backupConfigEntry is the entry every teleporter export holds. FTL fails the
// export rather than leave its configuration out (src/zip/teleporter.c).
const backupConfigEntry = "etc/pihole/pihole.toml"

// saveBackup copies an export into out, closes it, and checks that what was
// saved is an archive Pi-hole could import. On any failure the file is
// removed and an error returned: a truncated or unreadable archive looks like
// a backup until the day it is needed.
//
// The signature check in openBackupStream sees only the first four bytes. A
// transfer cut short, or a body that merely began like an archive, used to be
// reported as "Backup saved", and imports and syncs kept it as their rollback
// point.
func saveBackup(out *os.File, archive io.Reader) (int64, error) {
	n, err := io.Copy(out, archive)
	if err == nil {
		// Checked through the open file, not by opening its path again,
		// which could by now lead somewhere else.
		err = checkBackupArchive(out, n)
	}
	if closeErr := out.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(out.Name())
		return 0, err
	}
	return n, nil
}

// maxBackupEntry bounds how far checkBackupArchive inflates one entry. Far
// above any real gravity or query database; an entry that reaches it fails.
const maxBackupEntry = 8 << 30 // 8 GiB

// checkBackupArchive reads a saved export as a zip archive, every entry to its
// end, which checks each one's CRC: a rollback point with a damaged gravity
// database cannot restore the lists, rules, groups and clients it holds. It
// must hold the configuration, which every Pi-hole v6 export does.
func checkBackupArchive(r io.ReaderAt, size int64) error {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return fmt.Errorf("the archive Pi-hole sent is not a complete zip file (%w); the transfer may have been cut short", err)
	}
	hasConfig := false
	for _, f := range zr.File {
		hasConfig = hasConfig || f.Name == backupConfigEntry
		rc, err := f.Open()
		if err == nil {
			var n int64
			n, err = io.CopyN(io.Discard, rc, maxBackupEntry)
			switch {
			case errors.Is(err, io.EOF):
				err = nil
			case err == nil && n == maxBackupEntry:
				err = fmt.Errorf("it inflates to more than %d GiB", maxBackupEntry>>30)
			}
			_ = rc.Close()
		}
		if err != nil {
			return fmt.Errorf("the archive Pi-hole sent is damaged: %s cannot be read (%w)", format.Untrusted(f.Name), err)
		}
	}
	if !hasConfig {
		return fmt.Errorf("the archive Pi-hole sent holds no %s, which every Pi-hole v6 backup contains", backupConfigEntry)
	}
	return nil
}

// snapshotSizeNote is the warning for a rollback backup larger than Pi-hole
// accepts for an import (maxTeleporterFileSize), which pihole_teleporter_import
// therefore cannot restore; "" otherwise.
func snapshotSizeNote(path string) string {
	info, err := os.Stat(path)
	if err != nil || info.Size() <= maxTeleporterFileSize {
		return ""
	}
	return fmt.Sprintf("The backup is %.0f MiB, more than the %d MiB Pi-hole accepts for an import, so pihole_teleporter_import "+
		"cannot restore it; restore it on the Pi-hole host with `pihole-FTL --teleporter <file>` instead.",
		float64(info.Size())/(1<<20), maxTeleporterFileSize>>20)
}

// RegisterTeleporter registers teleporter export and import tools.
func RegisterTeleporter(s *server.MCPServer, r *pihole.Registry) {
	addTool(s, r, mcp.NewTool("pihole_teleporter_export",
		mcp.WithTitleAnnotation("Export Backup"),
		mcp.WithDescription("Export a full Pi-hole configuration backup as a zip archive to a new file on the server's host, and return its path and size. It never replaces an existing file. A file this server names in the system temp directory is removed after a day; one in PIHOLE_BACKUP_DIR or at output_path is kept. Under Docker, only a mounted volume outlives the container."),
		mcp.WithString("output_path", mcp.Description("Absolute path for the new .zip file, which must not exist yet (inside PIHOLE_BACKUP_DIR when that is set). Defaults to a new file in PIHOLE_BACKUP_DIR or the system temp directory.")),
		// It writes a file on the server's host, so it is not read-only, and
		// it is not offered in read-only mode. It replaces nothing, so it is
		// not destructive either.
		mcp.WithDestructiveHintAnnotation(false),
		mcp.WithIdempotentHintAnnotation(false),
	), teleporterExportHandler(r))

	addTool(s, r, mcp.NewTool("pihole_teleporter_import",
		mcp.WithTitleAnnotation("Import Backup"),
		mcp.WithDescription("Import a Pi-hole configuration backup from a zip archive, replacing the configuration, gravity tables or DHCP leases it holds. Backs up the current configuration first; mode=plan shows what the archive holds without importing."),
		mcp.WithString("file_path", mcp.Required(), mcp.Description("Absolute path to the backup zip file.")),
		mcp.WithBoolean("config", mcp.Description("Import Pi-hole configuration (default true).")),
		mcp.WithBoolean("gravity", mcp.Description("Import gravity database tables (default true).")),
		mcp.WithBoolean("dhcp_leases", mcp.Description("Import DHCP leases (default true).")),
		mcp.WithString("mode", mcp.Enum("apply", "plan"), mcp.Description("'apply' (default) imports; 'plan' lists what the archive holds and what would be replaced, and changes nothing.")),
		mcp.WithBoolean("snapshot", mcp.Description("Export a backup of the current configuration before importing, as a rollback point (default true).")),
		mcp.WithDestructiveHintAnnotation(true),
	), teleporterImportHandler(r))
}

func teleporterExportHandler(r *pihole.Registry) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := getInstance(req, r)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		outputPath := req.GetString("output_path", "")
		// Checked before Pi-hole is asked for anything: a backup with nowhere
		// valid to land should not be fetched at all.
		if err := checkOutputPath(outputPath); err != nil {
			return mcp.NewToolResultError("Invalid " + err.Error()), nil
		}

		reapStaleBackups(outputPath)

		archive, done, err := openBackupStream(ctx, c)
		if err != nil {
			return toolError("export backup", err), nil
		}
		defer done()

		// 0600: the archive holds the admin password's hash, every DHCP lease
		// and the long-term query database.
		out, err := createBackupFile(outputPath, "backup")
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Failed to create the backup file, so nothing was saved: %v", err)), nil
		}

		n, err := saveBackup(out, archive)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Failed to save the backup, so its file was removed: %v. Run the export again.", err)), nil
		}

		keep := "The file persists on disk; deleting it is your responsibility."
		if reapedBackup(out.Name()) {
			keep = "It is in the system temp directory under a name of the kind this server gives its own backups, " +
				"which it removes after a day. Move it, or use another name or directory, to keep it."
		}
		return mcp.NewToolResultText(fmt.Sprintf(
			"**Backup saved.** File: %s (%s bytes, %s). %s",
			out.Name(), format.Number(int(n)),
			format.Timestamp(float64(time.Now().Unix())), keep)), nil
	}
}

func teleporterImportHandler(r *pihole.Registry) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := getInstance(req, r)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		// Input schema validation is off, so the enum on mode is advice, and
		// anything that was not exactly "plan" used to run a live import.
		// Only a mode left out means apply. An explicit null is refused with
		// the rest: this is the one tool here that replaces a Pi-hole's
		// configuration, so it does not guess.
		mode := "apply"
		if v, given := req.GetArguments()["mode"]; given {
			s, ok := v.(string)
			if !ok {
				s = argText(v)
			}
			if err := checkEnum("mode", s, []string{"apply", "plan"}); err != nil {
				return mcp.NewToolResultError(withAdvice(err.Error(), "Nothing was imported. Use mode=plan to see "+
					"what the archive holds, or leave mode out to import it.")), nil
			}
			mode = s
		}

		// Every flag is read before anything else happens, and one that is not
		// true or false refuses the import: each defaults to true, so reading it
		// as the default would widen what the import replaces. A flag left out
		// takes its default, but one given as null is refused, as mode is.
		var importConfig, importGravity, importDHCP, takeSnapshot bool
		for _, flag := range []struct {
			name string
			dst  *bool
		}{{"config", &importConfig}, {"gravity", &importGravity}, {"dhcp_leases", &importDHCP}, {"snapshot", &takeSnapshot}} {
			if raw, given := req.GetArguments()[flag.name]; given && raw == nil {
				return mcp.NewToolResultError(withAdvice(flag.name+" must be true or false (got null)",
					"Nothing was imported. Give true or false, or leave it out for true.")), nil
			}
			v, err := boolArg(req, flag.name, true)
			if err != nil {
				return mcp.NewToolResultError(withAdvice(err.Error(), "Nothing was imported.")), nil
			}
			*flag.dst = v
		}

		filePath, err := req.RequireString("file_path")
		if err != nil {
			return mcp.NewToolResultError("Parameter 'file_path' is required"), nil
		}
		archiveFile, archiveInfo, err := openBackupForImport(filePath)
		if err != nil {
			return mcp.NewToolResultError("Invalid file_path: " + err.Error()), nil
		}
		defer func() { _ = archiveFile.Close() }()

		importOptions := map[string]any{
			"config":      importConfig,
			"dhcp_leases": importDHCP,
			"gravity": map[string]any{
				"group":               importGravity,
				"adlist":              importGravity,
				"adlist_by_group":     importGravity,
				"domainlist":          importGravity,
				"domainlist_by_group": importGravity,
				"client":              importGravity,
				"client_by_group":     importGravity,
			},
		}

		if mode == "plan" {
			return importPlan(archiveFile, archiveInfo, readGravityPath(ctx, c), importConfig, importGravity, importDHCP), nil
		}

		// An import replaces whole parts of the configuration and cannot be
		// undone through the API, so the current state is kept first.
		var snapshot string
		if takeSnapshot {
			path, serr := exportSnapshot(ctx, c, filePath)
			if serr != nil {
				return mcp.NewToolResultError(withAdvice(toolErrorText("back up the current configuration before importing, so nothing was imported", serr),
					"To import without a rollback point, pass snapshot=false.")), nil
			}
			snapshot = path
		}

		sent := time.Now()
		var result pihole.TeleporterImportResponse
		if err := c.PostMultipartReader(ctx, "/teleporter", archiveInfo.Name(), archiveFile, importOptions, &result); err != nil {
			text := toolErrorText("import backup", err)
			if snapshot != "" {
				text = withAdvice(text, "The configuration from before the import is backed up at "+snapshot+".")
				if note := snapshotSizeNote(snapshot); note != "" {
					text = withAdvice(text, note)
				}
			}
			return mcp.NewToolResultError(text), nil
		}

		imported := result.ImportedFiles()
		if len(imported) == 0 && (importConfig || importGravity || importDHCP) {
			text := "Pi-hole accepted the archive but reported importing nothing from it. " +
				"Check that the file is a Pi-hole v6 teleporter export and that the parts you asked for are in it."
			if snapshot != "" {
				// Said on every path after the backup exists: it holds the
				// password hash and the query database, and an unmentioned
				// file is one nobody deletes.
				text += " The backup taken before the import is at " + snapshot + "."
			}
			return mcp.NewToolResultError(text), nil
		}

		var b strings.Builder
		fmt.Fprintf(&b, "**Import complete.** Pi-hole imported %d item(s):\n", len(imported))
		for _, item := range imported {
			fmt.Fprintf(&b, "- %s\n", format.Untrusted(item))
		}
		if snapshot != "" {
			fmt.Fprintf(&b, "The configuration from before the import is backed up at %s; import it to roll back.\n", snapshot)
			if note := snapshotSizeNote(snapshot); note != "" {
				b.WriteString(note + "\n")
			}
		}
		// FTL always restarts after an import (src/api/teleporter.c).
		b.WriteString(strings.TrimSpace(awaitRestartNote(ctx, c, sent)) + "\n")

		return mcp.NewToolResultText(b.String()), nil
	}
}

// gravityPath is this Pi-hole's files.gravity setting as an import plan
// needs it.
type gravityPath struct {
	// entry is the archive entry FTL reads the gravity database from: the
	// setting without the leading slash (src/zip/teleporter.c), so a
	// Pi-hole with the database elsewhere looks for a different entry. ""
	// when the setting cannot be read.
	entry string
	// kept is true when an environment variable forces the setting and this
	// FTL keeps such a value through an import, so the archive's own
	// files.gravity does not move the entry.
	kept bool
	// unsure is true when the setting is forced but the FTL release could
	// not be read, so kept is the likelier case rather than a known one.
	unsure bool
}

// envKeptThroughImportFrom is the first FTL release whose import keeps a
// setting forced by an environment variable (src/config/toml_reader.c);
// v6.7 took the archive's value.
var envKeptThroughImportFrom = pihole.FTLVersion{Major: 6, Minor: 8}

// readGravityPath reads files.gravity, and whether an import keeps it.
func readGravityPath(ctx context.Context, c *pihole.Client) gravityPath {
	var resp struct {
		Config struct {
			Files struct {
				Gravity struct {
					Value string `json:"value"`
					Flags struct {
						EnvVar bool `json:"env_var"`
					} `json:"flags"`
				} `json:"gravity"`
			} `json:"files"`
		} `json:"config"`
	}
	if err := c.Get(ctx, "/config/files/gravity?detailed=true", &resp); err != nil {
		return gravityPath{}
	}
	g := resp.Config.Files.Gravity
	p := gravityPath{entry: strings.TrimPrefix(g.Value, "/")}
	if g.Flags.EnvVar {
		// A release that cannot be read is taken to be a current one, and
		// the plan says it could not tell.
		var ver pihole.VersionInfo
		p.kept, p.unsure = true, true
		if c.Get(ctx, "/info/version", &ver) == nil {
			if v, ok := pihole.ParseFTLVersion(ver.Version.FTL.Local.Version); ok {
				p.kept, p.unsure = !v.Before(envKeptThroughImportFrom), false
			}
		}
	}
	return p
}

// maxPlanTOML bounds how much of an archive's pihole.toml the plan reads.
// FTL writes about 60 KB, comments included.
const maxPlanTOML = 4 << 20

// archiveGravityPath reads files.gravity from an archive's pihole.toml, as
// FTL writes it: a gravity key under a [files] table, or a dotted
// files.gravity key at the top. set is false when the setting is absent,
// which leaves FTL's current one in force. unreadable is set when the
// setting is there but written in a form this cannot read.
func archiveGravityPath(f *zip.File) (path string, set, unreadable bool) {
	r, err := f.Open()
	if err != nil {
		return "", false, true
	}
	defer func() { _ = r.Close() }()
	table := ""
	sc := bufio.NewScanner(io.LimitReader(r, maxPlanTOML))
	sc.Buffer(make([]byte, 0, 64*1024), maxPlanTOML)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			table = ""
			if end := strings.IndexByte(line, ']'); end > 0 {
				table = strings.TrimSpace(line[1:end])
			}
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		key = strings.TrimSpace(key)
		if (table == "files" && key == "gravity") || (table == "" && key == "files.gravity") {
			path, ok := tomlString(strings.TrimSpace(value))
			return path, ok, !ok
		}
	}
	if sc.Err() != nil {
		return "", false, true
	}
	return "", false, false
}

// tomlString reads the single-line TOML string at the start of value,
// ignoring what follows it, such as a comment. A basic string's escapes are
// decoded; a multi-line string is not read.
func tomlString(value string) (string, bool) {
	if value == "" || strings.HasPrefix(value, `"""`) || strings.HasPrefix(value, "'''") {
		return "", false
	}
	switch value[0] {
	case '\'':
		end := strings.IndexByte(value[1:], '\'')
		if end < 1 {
			return "", false
		}
		return value[1 : end+1], true
	case '"':
		for i := 1; i < len(value); i++ {
			switch value[i] {
			case '\\':
				i++
			case '"':
				s, err := strconv.Unquote(value[:i+1])
				return s, err == nil && s != ""
			}
		}
	}
	return "", false
}

// planOutcome is what an import does with each entry of an archive, under
// one reading of which entry holds the gravity database.
type planOutcome struct {
	rows     []string // per archive entry, in order: what the import does with it
	replaces int      // how many entries it replaces something with
	entry    string   // the gravity entry once etc/pihole/pihole.toml is imported
	moved    string   // the archive's files.gravity, when it moved the entry
	unread   bool     // the archive sets files.gravity in a form the plan cannot read
	ignored  bool     // the archive sets a files.gravity the environment overrides
}

// planEntries works out what an import does with each entry of zr, starting
// from gravityEntry. envKept says whether an imported pihole.toml leaves
// files.gravity alone, as from FTL v6.8 when an environment variable forces
// it, or replaces it, as FTL does otherwise.
func planEntries(zr *zip.Reader, gravityEntry string, envKept, config, gravity, dhcp bool) planOutcome {
	// The entries FTL imports, and the option that controls each
	// (src/zip/teleporter.c, v6.7 and v6.8).
	parts := map[string]struct {
		enabled bool
		option  string
		what    string
	}{
		"etc/pihole/pihole.toml": {config, "config", "Pi-hole configuration"},
		gravityEntry:             {gravity, "gravity", "lists, rules, groups and clients"},
		"etc/pihole/dhcp.leases": {dhcp, "dhcp_leases", "DHCP leases"},
	}
	var o planOutcome
	for _, f := range zr.File {
		part, known := parts[f.Name]
		switch {
		case !known:
			o.rows = append(o.rows, "not imported")
		case part.enabled:
			o.rows = append(o.rows, fmt.Sprintf("replaces the %s (%s)", part.what, format.Bytes(float64(f.UncompressedSize64))))
			o.replaces++
		default:
			o.rows = append(o.rows, fmt.Sprintf("skipped, since %s=false", part.option))
		}
		// FTL works out the gravity entry afresh for each entry, from the
		// configuration in force, and an imported pihole.toml replaces that
		// configuration part-way through. Entries after it are matched
		// against the archive's own files.gravity (src/zip/teleporter.c),
		// unless the environment forces the setting and FTL keeps it.
		if f.Name != "etc/pihole/pihole.toml" || !config {
			continue
		}
		path, set, unreadable := archiveGravityPath(f)
		entry := strings.TrimPrefix(path, "/")
		if envKept {
			o.ignored = o.ignored || unreadable || (set && entry != gravityEntry)
			continue
		}
		o.unread = o.unread || unreadable
		if _, taken := parts[entry]; set && !taken {
			gp := parts[gravityEntry]
			delete(parts, gravityEntry)
			parts[entry] = gp
			gravityEntry, o.moved = entry, path
		}
	}
	o.entry = gravityEntry
	return o
}

// importPlan lists what an archive holds and what an import with the given
// options would replace, reading the archive locally and changing nothing.
// current is this Pi-hole's files.gravity; an empty entry means it could not
// be read and the default is assumed. When the setting is forced and the FTL
// release could not be read, an entry whose fate depends on the release says
// what each release does with it.
func importPlan(archive *os.File, info os.FileInfo, current gravityPath, config, gravity, dhcp bool) *mcp.CallToolResult {
	zr, err := zip.NewReader(archive, info.Size())
	if err != nil {
		return mcp.NewToolResultError(fmt.Sprintf("%s is not a readable zip archive: %v", archive.Name(), err))
	}

	gravityEntry := current.entry
	assumed := gravityEntry == ""
	if assumed {
		gravityEntry = "etc/pihole/gravity.db"
	}
	plan := planEntries(zr, gravityEntry, current.kept, config, gravity, dhcp)
	older := plan
	if current.unsure {
		older = planEntries(zr, gravityEntry, false, config, gravity, dhcp)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "**Import plan for %s.** Nothing has been changed.\n", info.Name())
	differs := false
	for i, f := range zr.File {
		// Rows differ in what they replace, or only in why an entry is
		// left alone, which is not worth splitting a row over.
		row := plan.rows[i]
		if older.rows[i] != row && (strings.HasPrefix(row, "replaces ") || strings.HasPrefix(older.rows[i], "replaces ")) {
			row = fmt.Sprintf("%s on FTL v6.8 and later; %s on FTL v6.7 and earlier", row, older.rows[i])
			differs = true
		}
		fmt.Fprintf(&b, "- %s: %s\n", f.Name, row)
	}
	if older.unread && !current.unsure {
		b.WriteString("\nThe archive's configuration sets files.gravity in a form this plan cannot read, so the gravity entry " +
			"Pi-hole imports after etc/pihole/pihole.toml may not be the one shown.\n")
	}
	switch {
	case current.unsure && (differs || plan.ignored):
		then := "so an entry that depends on it says what each does."
		switch {
		case older.unread:
			then = "and this plan cannot read the archive's setting, so on FTL v6.7 and earlier the entry imported after " +
				"etc/pihole/pihole.toml may not be the one shown."
		case !differs:
			then = "which makes no difference to what these options import."
		}
		b.WriteString("\nThis Pi-hole's files.gravity is set by an environment variable (FTLCONF_files_gravity), and its FTL release " +
			"could not be read. FTL v6.8 and later keep such a setting through an import; FTL v6.7 and earlier take the archive's, " +
			then + "\n")
	case plan.ignored:
		fmt.Fprintf(&b, "\nThis Pi-hole's files.gravity is set by an environment variable (FTLCONF_files_gravity), which an import keeps, "+
			"so the archive's own setting is ignored and entries after etc/pihole/pihole.toml are still matched against %s.\n", format.CodeSpan(plan.entry))
	case plan.moved != "":
		fmt.Fprintf(&b, "\nThe archive's configuration keeps the gravity database at %s, so entries after etc/pihole/pihole.toml are matched against %s.\n", format.CodeSpan(plan.moved), format.CodeSpan(plan.entry))
	}
	if assumed {
		b.WriteString("\nPi-hole's gravity database location (files.gravity) could not be read, so this assumes the default, etc/pihole/gravity.db.\n")
	}
	// FTL restarts after every import, whatever it replaced
	// (src/api/teleporter.c).
	if max(plan.replaces, older.replaces) == 0 {
		b.WriteString("\nWith these options the import would replace nothing, but Pi-hole still restarts FTL after any import.")
		return mcp.NewToolResultText(b.String())
	}
	b.WriteString("\nImporting restarts FTL. Call again without mode=plan to import; the current configuration is backed up first unless snapshot=false.")
	return mcp.NewToolResultText(b.String())
}
