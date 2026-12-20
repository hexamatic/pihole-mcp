package tools

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hexamatic/pihole-mcp/internal/format"
	"github.com/hexamatic/pihole-mcp/internal/pihole"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// syncCategoriesDesc lists the categories accepted by the diff/sync tools.
const syncCategoriesDesc = "Comma-separated categories to compare. Default: all of groups, lists, domains, clients, local_dns, cname. Host-specific and secret config (DHCP, interfaces, passwords, TLS) is never synced."

// InstanceDiffOutput is the structured output for pihole_instance_diff.
type InstanceDiffOutput struct {
	Source     string               `json:"source" jsonschema:"Instance treated as the source of truth"`
	Target     string               `json:"target" jsonschema:"Instance compared against the source"`
	InSync     bool                 `json:"in_sync" jsonschema:"True when the target already matches the source"`
	Added      int                  `json:"added" jsonschema:"Entries on the source but missing from the target"`
	Changed    int                  `json:"changed" jsonschema:"Entries present on both but differing"`
	Removed    int                  `json:"removed" jsonschema:"Entries on the target but missing from the source"`
	Categories []DiffCategoryOutput `json:"categories" jsonschema:"Per-category difference counts"`
	Plan       []pihole.PlanStep    `json:"plan,omitempty" jsonschema:"Ordered add/update steps a non-pruning sync would apply"`
}

// DiffCategoryOutput is the per-category breakdown for a diff.
type DiffCategoryOutput struct {
	Category string `json:"category" jsonschema:"Category identifier"`
	Added    int    `json:"added"`
	Changed  int    `json:"changed"`
	Removed  int    `json:"removed"`
}

// InstanceSyncOutput is the structured output for pihole_instance_sync.
type InstanceSyncOutput struct {
	Source       string            `json:"source"`
	Target       string            `json:"target"`
	Mode         string            `json:"mode" jsonschema:"plan or apply"`
	InSync       bool              `json:"in_sync"`
	Prune        bool              `json:"prune"`
	ConfirmToken string            `json:"confirm_token,omitempty" jsonschema:"Token to pass back with mode=apply"`
	Plan         []pihole.PlanStep `json:"plan,omitempty"`
	SnapshotPath string            `json:"snapshot_path,omitempty" jsonschema:"Path to the target backup taken before applying"`
	Applied      int               `json:"applied,omitempty"`
	Failed       int               `json:"failed,omitempty"`
	Ops          []pihole.OpResult `json:"ops,omitempty"`
	Restarted    bool              `json:"restarted,omitempty" jsonschema:"Whether the sync restarted FTL on the target to apply CNAME changes"`
	RestartError string            `json:"restart_error,omitempty" jsonschema:"Why changes that need an FTL restart may not have taken effect"`
}

// RegisterSync registers the multi-instance diff and sync tools. They only
// exist when more than one instance is configured, and are registered directly
// (not via addTool) because they take explicit source/target arguments rather
// than the shared "instance" selector.
func RegisterSync(s *server.MCPServer, r *pihole.Registry) {
	if r.Len() < 2 {
		return
	}

	diffTool := mcp.NewTool("pihole_instance_diff",
		mcp.WithTitleAnnotation("Compare Instances"),
		mcp.WithDescription("Compare configuration between two Pi-hole instances (adlists, allow/deny rules, groups, clients, local DNS). Read-only: reports what a sync would change. Which groups an entry belongs to is not compared."),
		mcp.WithString("source", mcp.Description("Source-of-truth instance name. Default: the first configured instance.")),
		mcp.WithString("target", mcp.Required(), mcp.Description("Instance compared against the source.")),
		mcp.WithString("categories", mcp.Description(syncCategoriesDesc)),
		detailParam,
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithOpenWorldHintAnnotation(false),
		mcp.WithOutputSchema[InstanceDiffOutput](),
	)
	normaliseReadOnlyAnnotations(&diffTool)
	applyToolTitle(&diffTool)
	recordTool(diffTool)
	s.AddTool(diffTool, withTracing(diffTool.Name, instanceDiffHandler(r)))

	syncTool := mcp.NewTool("pihole_instance_sync",
		mcp.WithTitleAnnotation("Sync Instances"),
		mcp.WithDescription("Reconcile a target Pi-hole towards a source. Runs as a dry-run plan by default; re-call with mode=apply and the returned confirm_token to apply. Pushes one direction only (source to target). Which groups an entry belongs to is not synced, since group IDs differ between Pi-holes; set them with the groups parameter of the add and update tools."),
		mcp.WithString("source", mcp.Description("Source-of-truth instance name. Default: the first configured instance.")),
		mcp.WithString("target", mcp.Required(), mcp.Description("Instance to update. Only this instance is written to.")),
		mcp.WithString("categories", mcp.Description(syncCategoriesDesc)),
		mcp.WithString("mode", mcp.Description("'plan' (default, dry-run) or 'apply'."), mcp.Enum("plan", "apply")),
		mcp.WithString("confirm_token", mcp.Description("Token returned by a plan; required for mode=apply.")),
		mcp.WithBoolean("prune", mcp.Description("Also delete target entries missing from the source (default false: add and update only). A group that rules, lists or clients kept on the target still belong to is never deleted: the sync refuses and names them.")),
		mcp.WithBoolean("snapshot", mcp.Description("Export a teleporter backup of the target before applying (default true).")),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(true),
		mcp.WithOpenWorldHintAnnotation(false),
		mcp.WithOutputSchema[InstanceSyncOutput](),
	)
	applyToolTitle(&syncTool)
	recordTool(syncTool)
	s.AddTool(syncTool, withTracing(syncTool.Name, instanceSyncHandler(r)))
}

// resolveSourceTarget resolves the source (default: first instance) and target
// clients, rejecting an absent or self-referential target.
func resolveSourceTarget(req mcp.CallToolRequest, r *pihole.Registry) (source, target *pihole.Client, err error) {
	target, err = r.Get(req.GetString("target", ""))
	if err != nil {
		return nil, nil, err
	}
	if name := req.GetString("source", ""); name != "" {
		source, err = r.Get(name)
		if err != nil {
			return nil, nil, err
		}
	} else {
		source = r.Default()
	}
	if source.Name() == target.Name() {
		return nil, nil, fmt.Errorf("source and target must be different instances (both are %q)", target.Name())
	}
	return source, target, nil
}

// parseSyncCategories resolves the optional categories argument to a validated
// category list, defaulting to the safe set when omitted.
func parseSyncCategories(req mcp.CallToolRequest) ([]pihole.SyncCategory, error) {
	raw := strings.TrimSpace(req.GetString("categories", ""))
	if raw == "" {
		return pihole.DefaultSyncCategories, nil
	}
	var cats []pihole.SyncCategory
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		cat, err := pihole.ParseSyncCategory(part)
		if err != nil {
			return nil, err
		}
		cats = append(cats, cat)
	}
	if len(cats) == 0 {
		return nil, fmt.Errorf("no valid categories supplied")
	}
	return cats, nil
}

func instanceDiffHandler(r *pihole.Registry) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		source, target, err := resolveSourceTarget(req, r)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		cats, err := parseSyncCategories(req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		diff, err := pihole.ComputeDiff(ctx, source, target, cats)
		if err != nil {
			return toolError("compare instances", err), nil
		}

		added, changed, removed := diff.Totals()
		output := InstanceDiffOutput{
			Source:  source.Name(),
			Target:  target.Name(),
			InSync:  diff.InSync(true),
			Added:   added,
			Changed: changed,
			Removed: removed,
			Plan:    untrustedPlan(diff.Plan(false)),
		}
		for _, c := range diff.Counts() {
			output.Categories = append(output.Categories, DiffCategoryOutput{
				Category: c.Category, Added: c.Added, Changed: c.Changed, Removed: c.Removed,
			})
		}

		var b strings.Builder
		fmt.Fprintf(&b, "**%s → %s**\n", source.Name(), target.Name())
		if output.InSync {
			b.WriteString("Instances are in sync for the compared categories.\n")
			return mcp.NewToolResultStructured(output, b.String()), nil
		}
		fmt.Fprintf(&b, "%d to add, %d to update, %d only on target.\n", added, changed, removed)
		for _, c := range diff.Counts() {
			if c.Added+c.Changed+c.Removed == 0 {
				continue
			}
			fmt.Fprintf(&b, "- %s: +%d add, ~%d update, -%d remove\n", c.Label, c.Added, c.Changed, c.Removed)
		}
		if getDetail(req) == "full" {
			b.WriteString("\nPlan (add/update; deletes need prune):\n")
			for _, step := range diff.Plan(false) {
				writePlanStep(&b, step)
			}
		}
		b.WriteString("\nRun pihole_instance_sync to apply.")
		return mcp.NewToolResultStructured(output, b.String()), nil
	}
}

func instanceSyncHandler(r *pihole.Registry) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		source, target, err := resolveSourceTarget(req, r)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		cats, err := parseSyncCategories(req)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		prune, err := boolArg(req, "prune", false)
		if err != nil {
			return mcp.NewToolResultError(withAdvice(err.Error(), "Nothing was changed.")), nil
		}
		takeSnapshot, err := boolArg(req, "snapshot", true)
		if err != nil {
			return mcp.NewToolResultError(withAdvice(err.Error(), "Nothing was changed.")), nil
		}
		mode := req.GetString("mode", "plan")

		diff, err := pihole.ComputeDiff(ctx, source, target, cats)
		if err != nil {
			return toolError("compare instances", err), nil
		}
		token := diff.Token(prune)
		inSync := diff.InSync(prune)

		// A source with nothing in a category, pruned against a target that
		// has entries in it, deletes every one of them. That is far more
		// often a new, misconfigured or misbehaving source than an intent
		// to empty the target, so it is refused in both modes.
		if wipes := diff.PruneWipes(); prune && len(wipes) > 0 {
			var parts []string
			for _, w := range wipes {
				parts = append(parts, fmt.Sprintf("%d %s", w.Removed, w.Label))
			}
			return mcp.NewToolResultError(fmt.Sprintf("Refusing to prune: %s has none of the categories below, so pruning would delete all of "+
				"%s's: %s. Nothing was changed. Check that %s is the instance you meant as the source. To empty those categories on %s, "+
				"delete the entries there directly, or sync the other categories with prune.",
				source.Name(), target.Name(), strings.Join(parts, ", "), source.Name(), target.Name())), nil
		}

		// FTL takes a deleted group's members out of it with it, so pruning a
		// group that entries staying on the target still belong to changes
		// them too, which no plan step shows. Refused in both modes.
		if prune {
			inUse, err := diff.GroupsInUse(ctx, target)
			if err != nil {
				return toolError("check which entries use the groups a prune would delete, so nothing was changed", err), nil
			}
			if len(inUse) > 0 {
				return mcp.NewToolResultError(groupsInUseText(source.Name(), target.Name(), inUse)), nil
			}
		}

		// pihole_lists_add refuses a file:// list on an FTL release that lets
		// one read any file Pi-hole can read; a sync must not add one either.
		if added := diff.FileListsWritten(); len(added) > 0 {
			if res := refuseFileListSync(ctx, target, added, cats); res != nil {
				return res, nil
			}
		}

		output := InstanceSyncOutput{
			Source: source.Name(),
			Target: target.Name(),
			Mode:   mode,
			InSync: inSync,
			Prune:  prune,
			Plan:   untrustedPlan(diff.Plan(prune)),
		}

		if mode != "apply" {
			output.ConfirmToken = token
			var b strings.Builder
			fmt.Fprintf(&b, "**Plan: %s → %s** (prune=%v)\n", source.Name(), target.Name(), prune)
			if inSync {
				b.WriteString("Already in sync — nothing to apply.")
				return mcp.NewToolResultStructured(output, b.String()), nil
			}
			for _, step := range diff.Plan(prune) {
				writePlanStep(&b, step)
			}
			fmt.Fprintf(&b, "\nTo apply: re-run with mode=apply and confirm_token=%s", token)
			return mcp.NewToolResultStructured(output, b.String()), nil
		}

		// mode == apply.
		provided := req.GetString("confirm_token", "")
		if provided == "" {
			return mcp.NewToolResultError("mode=apply requires confirm_token from a prior plan"), nil
		}
		if provided != token {
			return mcp.NewToolResultError("confirm_token does not match the current plan — the configuration changed since planning. Re-run with mode=plan and use the new token."), nil
		}
		if inSync {
			output.ConfirmToken = ""
			return mcp.NewToolResultStructured(output, fmt.Sprintf("**%s → %s**: already in sync — nothing applied.", source.Name(), target.Name())), nil
		}

		if takeSnapshot {
			path, serr := exportSnapshot(ctx, target)
			if serr != nil {
				return mcp.NewToolResultError(withAdvice(toolErrorText(
					fmt.Sprintf("back up %q before changing it, so nothing was changed", target.Name()), serr),
					"To sync without a rollback point, pass snapshot=false.")), nil
			}
			output.SnapshotPath = path
		}

		res := pihole.ApplyPlan(ctx, target, diff, prune)
		output.Applied = res.Applied
		output.Failed = res.Failed
		output.Ops = untrustedOps(res.Ops)
		output.Restarted = res.Restarted
		output.RestartError = format.Untrusted(res.RestartError)
		// Every step applied, so the target now matches. in_sync used to keep
		// the value from before the apply and read false after a clean sync.
		// A CNAME change whose FTL restart failed is saved but may not be
		// served, so it is not finished either.
		unfinished := res.Failed > 0 || res.RestartError != ""
		output.InSync = !unfinished

		sendLog(ctx, mcp.LoggingLevelInfo, "sync", map[string]any{
			"event": "instance_sync", "source": source.Name(), "target": target.Name(),
			"applied": res.Applied, "failed": res.Failed, "prune": prune,
		})

		var b strings.Builder
		switch {
		case res.Failed > 0:
			fmt.Fprintf(&b, "**Sync %s → %s did not finish.** %d applied, %d failed, so %s is only partly synced.\n",
				source.Name(), target.Name(), res.Applied, res.Failed, target.Name())
		case res.RestartError != "":
			fmt.Fprintf(&b, "**Sync %s → %s did not finish.** %d applied, but the FTL restart the CNAME changes need did not complete, "+
				"so %s may not be serving them yet.\n", source.Name(), target.Name(), res.Applied, target.Name())
		default:
			fmt.Fprintf(&b, "**Synced %s → %s.** %d applied, %d failed.\n", source.Name(), target.Name(), res.Applied, res.Failed)
		}
		if output.SnapshotPath != "" {
			fmt.Fprintf(&b, "Target backup: %s\n", output.SnapshotPath)
			if note := snapshotSizeNote(output.SnapshotPath); note != "" {
				b.WriteString(note + "\n")
			}
		}
		for _, op := range res.Ops {
			if op.Err != "" {
				fmt.Fprintf(&b, "- FAILED %s %s (%s): %s\n", op.Action, op.Category, format.Untrusted(op.Item), format.Untrusted(op.Err))
			}
		}
		switch {
		case res.RestartError != "":
			fmt.Fprintf(&b, "FTL restart: %s. Check that %s is answering before making further changes.\n", output.RestartError, target.Name())
		case res.Restarted:
			fmt.Fprintf(&b, "%s restarted once to apply the CNAME changes and is answering again.\n", target.Name())
		}
		if res.Failed > 0 {
			b.WriteString("Fix what the failed steps say, then run the sync again with mode=plan to see what is left.")
			if output.SnapshotPath != "" {
				fmt.Fprintf(&b, " To put the target back as it was, import the backup with pihole_teleporter_import, "+
					"file_path=%q and instance=%q; without instance it would go to the default instance.", output.SnapshotPath, target.Name())
			}
			b.WriteString("\n")
		}
		result := mcp.NewToolResultStructured(output, b.String())
		// Any failed step makes the call an error, with the per-step results
		// and the backup kept in it. Only a sync where nothing applied used
		// to be one, so a partly applied sync read as a success.
		result.IsError = unfinished
		return result, nil
	}
}

// groupsInUseText refuses a pruning sync that would delete groups entries
// staying on the target still belong to, naming them.
func groupsInUseText(source, target string, inUse []pihole.GroupInUse) string {
	const shown = 5
	parts := make([]string, 0, len(inUse))
	for _, g := range inUse {
		users := make([]string, 0, min(len(g.Users), shown))
		for _, u := range g.Users[:min(len(g.Users), shown)] {
			users = append(users, format.Untrusted(u))
		}
		names := strings.Join(users, ", ")
		if more := len(g.Users) - shown; more > 0 {
			names += fmt.Sprintf(" and %d more", more)
		}
		parts = append(parts, fmt.Sprintf("%s (%s)", format.Untrusted(g.Group), names))
	}
	return fmt.Sprintf("Refusing to prune: these groups are only on %s, and rules, lists or clients that the sync keeps there "+
		"still belong to them: %s. Pi-hole takes the entries out of a group when it deletes the group, which the plan "+
		"cannot show. Nothing was changed. Take the entries out of the group on %s first (the groups parameter of "+
		"pihole_clients_update, pihole_domains_update and pihole_lists_update), add the group to %s, or sync without prune.",
		target, strings.Join(parts, "; "), target, source)
}

// refuseFileListSync refuses a sync that adds a file:// list to a target
// whose FTL release lets one read any file, or whose release cannot be read.
func refuseFileListSync(ctx context.Context, target *pihole.Client, added []string, cats []pihole.SyncCategory) *mcp.CallToolResult {
	err := pihole.CheckFileLists(ctx, target)
	if err == nil {
		return nil
	}
	var unsafe *pihole.UnsafeFileListError
	if !errors.As(err, &unsafe) {
		return mcp.NewToolResultError(withAdvice(toolErrorText(
			fmt.Sprintf("check %s's FTL version before adding a file:// list to it, so nothing was changed", target.Name()), err),
			"Run the sync again once it answers, or sync without the lists category."))
	}
	lists := make([]string, 0, len(added))
	for _, l := range added {
		lists = append(lists, format.Untrusted(l))
	}
	advice := fmt.Sprintf("Update Pi-hole on %s, or add the list in its web interface.", target.Name())
	var others []string
	for _, c := range cats {
		if c != pihole.CategoryLists {
			others = append(others, string(c))
		}
	}
	if len(others) > 0 {
		advice = fmt.Sprintf("Update Pi-hole on %s, or sync without the lists category (categories=%s).", target.Name(), strings.Join(others, ","))
	}
	return mcp.NewToolResultError(fmt.Sprintf("Refusing to sync: the plan adds the file:// list %s to %s, which runs FTL %s. "+
		"That release lets a local list read any file Pi-hole can read (GHSA-667h-gpmh-7gxc, fixed in FTL %s). Nothing was changed. %s",
		strings.Join(lists, ", "), target.Name(), format.ValueOr(format.Untrusted(unsafe.Version), "of an unknown version"),
		pihole.FileListsSafeFrom, advice))
}

// untrustedPlan and untrustedOps flatten the Pi-hole text in plan steps and
// step results onto one line for structured output, as the text reply
// already does. The diff keeps the raw values for its comparisons and writes.
func untrustedPlan(steps []pihole.PlanStep) []pihole.PlanStep {
	out := make([]pihole.PlanStep, len(steps))
	for i, s := range steps {
		s.Item, s.From, s.To = format.Untrusted(s.Item), format.Untrusted(s.From), format.Untrusted(s.To)
		out[i] = s
	}
	return out
}

func untrustedOps(ops []pihole.OpResult) []pihole.OpResult {
	out := make([]pihole.OpResult, len(ops))
	for i, op := range ops {
		op.Item, op.Err = format.Untrusted(op.Item), format.Untrusted(op.Err)
		out[i] = op
	}
	return out
}

// writePlanStep renders one plan step, with the settings it changes where
// the category compares them.
func writePlanStep(b *strings.Builder, step pihole.PlanStep) {
	fmt.Fprintf(b, "- %s %s: %s", step.Action, step.Category, format.Untrusted(step.Item))
	switch {
	case step.Action == "update":
		fmt.Fprintf(b, " (%s → %s)", format.Untrusted(step.From), format.Untrusted(step.To))
	case step.Action == "add" && step.To != "":
		fmt.Fprintf(b, " (%s)", format.Untrusted(step.To))
	}
	b.WriteString("\n")
}

// exportSnapshot downloads a teleporter backup of the client to a temp file and
// returns its path. Used as a rollback point before a sync or an import
// changes the client. keep names files the stale-backup clean-up must leave
// alone, such as the archive an import is about to read.
func exportSnapshot(ctx context.Context, c *pihole.Client, keep ...string) (string, error) {
	reapStaleBackups(keep...)

	archive, done, err := openBackupStream(ctx, c)
	if err != nil {
		return "", err
	}
	defer done()

	tmp, err := createBackupFile("", sanitiseName(c.Name())+"-snapshot")
	if err != nil {
		return "", err
	}
	if _, err := saveBackup(tmp, archive); err != nil {
		return "", err
	}
	return tmp.Name(), nil
}

// sanitiseName makes an instance name safe for use in a temp file name.
func sanitiseName(name string) string {
	if name == "" {
		return "instance"
	}
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		default:
			return '-'
		}
	}, name)
}
