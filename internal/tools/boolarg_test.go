package tools

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexamatic/pihole-mcp/internal/pihole"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

func TestBoolArg(t *testing.T) {
	tests := []struct {
		name    string
		args    map[string]any
		def     bool
		want    bool
		wantErr bool
	}{
		{"absent takes the default", map[string]any{}, true, true, false},
		{"null takes the default", map[string]any{"flag": nil}, true, true, false},
		{"false", map[string]any{"flag": false}, true, false, false},
		{"true", map[string]any{"flag": true}, false, true, false},
		{"the string false", map[string]any{"flag": "false"}, true, false, false},
		{"the string TRUE, spaced", map[string]any{"flag": " TRUE "}, false, true, false},
		{"the string 0", map[string]any{"flag": "0"}, true, false, false},
		{"the number 0", map[string]any{"flag": 0.0}, true, false, false},
		{"the number 1", map[string]any{"flag": 1.0}, false, true, false},
		{"no", map[string]any{"flag": "no"}, true, false, true},
		{"yes", map[string]any{"flag": "yes"}, false, false, true},
		{"an empty string", map[string]any{"flag": ""}, true, false, true},
		{"the number 2", map[string]any{"flag": 2.0}, true, false, true},
		{"a list", map[string]any{"flag": []any{false}}, true, false, true},
		{"an object", map[string]any{"flag": map[string]any{"value": false}}, true, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var req mcp.CallToolRequest
			req.Params.Arguments = tt.args
			got, err := boolArg(req, "flag", tt.def)
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "flag must be true or false") {
					t.Fatalf("boolArg = %v, %v; want an error naming the parameter", got, err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("boolArg = %v, %v; want %v, nil", got, err, tt.want)
			}
		})
	}
}

// mcp-go's GetBool returns the default for any value it cannot read, and
// input schema validation is off, so a flag given as "no" did whatever the
// default said. Where that default is true it widened the change: a restore
// limited to DHCP leases with config "no" replaced the configuration as well,
// restart "no" restarted FTL, and enabled "no" created a live rule. Each write
// tool now refuses such a value before it sends anything that changes Pi-hole.
func TestWriteToolsRefuseAnUnreadableFlag(t *testing.T) {
	backup := filepath.Join(t.TempDir(), "backup.zip")
	if err := os.WriteFile(backup, []byte("PK\x03\x04fakezipdata"), 0o600); err != nil {
		t.Fatalf("writing test backup: %v", err)
	}

	tests := []struct {
		tool    string
		handler func(*pihole.Registry) server.ToolHandlerFunc
		flag    string
		args    map[string]any
	}{
		{"teleporter_import", teleporterImportHandler, "config", map[string]any{"file_path": backup, "gravity": false, "snapshot": false}},
		{"teleporter_import", teleporterImportHandler, "gravity", map[string]any{"file_path": backup, "config": false, "snapshot": false}},
		{"teleporter_import", teleporterImportHandler, "dhcp_leases", map[string]any{"file_path": backup, "snapshot": false}},
		{"teleporter_import", teleporterImportHandler, "snapshot", map[string]any{"file_path": backup}},
		{"config_set", configSetHandler, "restart", map[string]any{"config": `{"dns":{"blocking":{"active":true}}}`}},
		{"config_add_value", configAddValueHandler, "restart", map[string]any{"element": "dns.upstreams", "value": "9.9.9.9"}},
		{"config_remove_value", configRemoveValueHandler, "restart", map[string]any{"element": "dns.upstreams", "value": "9.9.9.9"}},
		{"dns_local_add", localDNSAddHandler, "restart", map[string]any{"ip": "192.0.2.7", "hostname": "nas.lan"}},
		{"dns_local_delete", localDNSDeleteHandler, "restart", map[string]any{"ip": "192.0.2.7", "hostname": "nas.lan"}},
		{"cname_add", localCNAMEAddHandler, "restart", map[string]any{"alias": "files.lan", "target": "nas.lan"}},
		{"cname_delete", localCNAMEDeleteHandler, "restart", map[string]any{"alias": "files.lan"}},
		{"domains_add", domainsAddHandler, "enabled", map[string]any{"type": "deny", "kind": "exact", "domain": "ads.example.com"}},
		{"groups_add", groupsAddHandler, "enabled", map[string]any{"name": "kids"}},
		{"lists_add", listsAddHandler, "enabled", map[string]any{"address": "https://example.com/list.txt", "type": "block"}},
	}
	for _, tt := range tests {
		for _, bad := range []any{"no", []any{false}} {
			t.Run(fmt.Sprintf("%s/%s=%v", tt.tool, tt.flag, bad), func(t *testing.T) {
				h := piholeHandler(map[string]any{
					"/config/dns/hosts":        map[string]any{"config": map[string]any{"dns": map[string]any{"hosts": []any{"192.0.2.7 nas.lan"}}}},
					"/config/dns/cnameRecords": map[string]any{"config": map[string]any{"dns": map[string]any{"cnameRecords": []any{"files.lan,nas.lan"}}}},
				})
				args := map[string]any{tt.flag: bad}
				for k, v := range tt.args {
					args[k] = v
				}
				text := callToolExpectError(t, tt.handler, newTestClient(t, h), args)
				if !strings.Contains(text, tt.flag+" must be true or false") {
					t.Errorf("expected the refusal to name %s, got: %s", tt.flag, text)
				}
				for _, sent := range h.AllRequests() {
					if sent.Method != "GET" && sent.Path != "/auth" {
						t.Errorf("an unreadable %s must change nothing, but this was sent: %s", tt.flag, sent.Describe())
					}
				}
			})
		}
	}
}

// TestNoLenientBoolReads keeps the class closed: mcp-go's GetBool turns any
// value it cannot read into the default, so a tool reads its true-or-false
// arguments with boolArg, which refuses them instead.
func TestNoLenientBoolReads(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", name, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "GetBool" {
				t.Errorf("%s: reads a flag with GetBool; use boolArg, which refuses a value that is not true or false", fset.Position(sel.Pos()))
			}
			return true
		})
	}
}
