package tools

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/hexamatic/pihole-mcp/internal/pihole"
	"github.com/mark3labs/mcp-go/mcp"
)

// awaitRestartNote waits for FTL to come back after a write sent at sent that
// makes it restart, and returns a sentence for the reply. A write reports
// only once FTL is answering again, so the caller's next request cannot land
// in the restart window, where FTL can apply a change and lose the reply.
//
// A restart that does not finish in time is not an error: the write itself
// succeeded. The sentence says so, and tells the caller to check first.
func awaitRestartNote(ctx context.Context, c *pihole.Client, sent time.Time) string {
	if err := c.AwaitRestart(ctx, sent); err != nil {
		return fmt.Sprintf(" Pi-hole restarts to apply this, but %v. Check that it is answering before making further changes.", err)
	}
	return " Pi-hole restarted to apply it and is answering again."
}

// restartsFor reports whether a write to the dotted config element will make
// FTL restart, when the caller has not passed restart=false. A write that
// restarts FTL must wait for it, so a caller sends nothing when this fails
// (see restartLookupFailed). A failed lookup used to count as no restart: the
// write went ahead and replied while FTL was still restarting, where the
// caller's next request could be applied and lose its reply.
func restartsFor(ctx context.Context, c *pihole.Client, element string, restart bool) (bool, error) {
	if !restart {
		return false, nil
	}
	return c.RestartsFTL(ctx, element)
}

// restartLookupFailed is the reply when restartsFor failed. Nothing was sent.
func restartLookupFailed(element string, err error) *mcp.CallToolResult {
	if errors.Is(err, pihole.ErrUnknownSetting) {
		return mcp.NewToolResultError(fmt.Sprintf("Pi-hole has no setting %s, so nothing was changed. "+
			"Check the spelling against pihole_config_get.", normaliseConfigPath(element)))
	}
	return mcp.NewToolResultError(withAdvice(toolErrorText(
		"check whether this change restarts Pi-hole, so nothing was changed", err),
		"Try again once Pi-hole is answering."))
}

// restartNoteIf is awaitRestartNote when waits is set, and "" otherwise.
func restartNoteIf(ctx context.Context, c *pihole.Client, waits bool, sent time.Time) string {
	if !waits {
		return ""
	}
	return awaitRestartNote(ctx, c, sent)
}
