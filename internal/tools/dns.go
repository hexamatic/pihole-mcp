package tools

import (
	"context"
	"fmt"
	"math"

	"github.com/hexamatic/pihole-mcp/internal/pihole"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// RegisterDNS registers DNS blocking control tools.
func RegisterDNS(s *server.MCPServer, r *pihole.Registry) {
	addTool(s, r,
		mcp.NewTool("pihole_dns_get_blocking",
			mcp.WithTitleAnnotation("Get Blocking Status"),
			mcp.WithDescription("Get the current DNS blocking status and any active timer for temporary blocking changes."),
			mcp.WithReadOnlyHintAnnotation(true),
			mcp.WithOutputSchema[BlockingStatusOutput](),
		),
		dnsGetBlockingHandler(r),
	)

	addTool(s, r,
		mcp.NewTool("pihole_dns_set_blocking",
			mcp.WithTitleAnnotation("Set Blocking"),
			mcp.WithDescription("Enable or disable DNS blocking. With a timer, Pi-hole switches to the opposite state when it expires, so blocking=false with a timer pauses blocking; repeating the call restarts the countdown."),
			mcp.WithBoolean("blocking",
				mcp.Required(),
				mcp.Description("True to enable blocking, false to disable."),
			),
			mcp.WithNumber("timer",
				mcp.Description("Seconds until Pi-hole switches to the opposite state, 1 or more. Omit for a permanent change."),
				mcp.Min(1),
			),
			mcp.WithDestructiveHintAnnotation(true),
			// Not idempotent: FTL restarts the countdown on every call with a
			// timer, and a call without one cancels a pending revert, so a
			// client that replayed this after an unclear outcome could leave
			// blocking off for longer than asked.
		),
		dnsSetBlockingHandler(r),
	)
}

func dnsGetBlockingHandler(r *pihole.Registry) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := getInstance(req, r)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		var status pihole.BlockingStatus
		if err := c.Get(ctx, "/dns/blocking", &status); err != nil {
			return toolError("get blocking status", err), nil
		}

		output := BlockingStatusOutput{
			Blocking: status.Blocking,
			Timer:    status.Timer,
		}

		text := fmt.Sprintf("**Blocking:** %s", status.Blocking)
		if status.Timer != nil {
			text += fmt.Sprintf(" (%.0fs remaining)", *status.Timer)
		}

		return mcp.NewToolResultStructured(output, text), nil
	}
}

func dnsSetBlockingHandler(r *pihole.Registry) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := getInstance(req, r)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		blocking, err := req.RequireBool("blocking")
		if err != nil {
			return mcp.NewToolResultError("Parameter 'blocking' is required (true or false)"), nil
		}

		body := pihole.BlockingRequest{Blocking: blocking}

		// FTL treats a timer of zero, a negative timer and one that is not a
		// number as no timer, so passing one through, or dropping it as this
		// used to, made a permanent change of a pause meant to end by itself.
		// JSON null is how some clients leave an optional argument out.
		var timer float64
		if v, given := req.GetArguments()["timer"]; given && v != nil {
			secs, err := req.RequireFloat("timer")
			if err != nil || math.IsNaN(secs) || math.IsInf(secs, 0) || secs < 1 {
				return mcp.NewToolResultError(fmt.Sprintf("Invalid timer %s: give the number of seconds, 1 or more, "+
					"until Pi-hole switches back, or omit timer for a permanent change. Nothing was changed.", argText(v))), nil
			}
			timer = secs
			body.Timer = &timer
		}

		// A timer switches blocking to the opposite of the requested state
		// when it expires. From FTL v6.8 that holds even when the requested
		// state is already in effect (src/api/dns.c), so enabling blocking
		// with a timer while it is on turns it off for the whole network
		// later. FTL v6.7 left it alone. Refuse rather than schedule that.
		if blocking && timer > 0 {
			var current pihole.BlockingStatus
			if err := c.Get(ctx, "/dns/blocking", &current); err != nil {
				return toolError("check blocking before setting a timer", err), nil
			}
			if current.Blocking == "enabled" {
				return mcp.NewToolResultError(fmt.Sprintf("Blocking is already enabled, so nothing was changed. With a timer, "+
					"Pi-hole would turn blocking off when the %.0f seconds run out. To keep blocking on, call again without a timer; "+
					"to pause it, set blocking=false with the timer.", timer)), nil
			}
		}

		var status pihole.BlockingStatus
		if err := c.Post(ctx, "/dns/blocking", body, &status); err != nil {
			return toolError("set blocking", err), nil
		}

		action := "enabled"
		if !blocking {
			action = "disabled"
		}
		text := fmt.Sprintf("**Blocking %s.** Status: %s", action, status.Blocking)
		if status.Timer != nil {
			text += fmt.Sprintf(" (switches back in %.0fs)", *status.Timer)
		}

		return mcp.NewToolResultText(text), nil
	}
}
