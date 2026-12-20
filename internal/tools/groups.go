package tools

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hexamatic/pihole-mcp/internal/format"
	"github.com/hexamatic/pihole-mcp/internal/pihole"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// RegisterGroups registers group management tools.
func RegisterGroups(s *server.MCPServer, r *pihole.Registry) {
	addTool(s, r, mcp.NewTool("pihole_groups_list",
		mcp.WithTitleAnnotation("List Groups"),
		mcp.WithDescription("List groups used for organising domains and clients into sets with independent blocking rules. Page with limit/offset."),
		mcp.WithString("name", mcp.Description("Specific group name to look up.")),
		limitParam,
		offsetParam,
		formatParam,
		mcp.WithReadOnlyHintAnnotation(true),
	), groupsListHandler(r))

	addTool(s, r, mcp.NewTool("pihole_groups_add",
		mcp.WithTitleAnnotation("Add Group"),
		mcp.WithDescription("Create a group for organising domains and clients into sets with independent blocking rules."),
		mcp.WithString("name", mcp.Required(), mcp.Description("Group name.")),
		mcp.WithString("comment", mcp.Description("Optional comment.")),
		mcp.WithBoolean("enabled", mcp.Description("Enabled state (default true).")),
		mcp.WithOpenWorldHintAnnotation(true),
	), groupsAddHandler(r))

	addTool(s, r, mcp.NewTool("pihole_groups_update",
		mcp.WithTitleAnnotation("Update Group"),
		mcp.WithDescription("Update or rename a group. Changing the name updates all associated domain and client references."),
		mcp.WithString("name", mcp.Required(), mcp.Description("Current group name.")),
		mcp.WithString("new_name", mcp.Description("New name (rename).")),
		mcp.WithString("comment", mcp.Description("Updated comment.")),
		mcp.WithBoolean("enabled", mcp.Description("Updated enabled status.")),
		mcp.WithIdempotentHintAnnotation(true),
	), groupsUpdateHandler(r))

	addTool(s, r, mcp.NewTool("pihole_groups_delete",
		mcp.WithTitleAnnotation("Delete Group"),
		mcp.WithDescription("Delete a group by name. Domains and clients assigned to this group lose the association."),
		mcp.WithString("name", mcp.Required(), mcp.Description("Group name to delete.")),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(true),
	), groupsDeleteHandler(r))

	addTool(s, r, mcp.NewTool("pihole_groups_batch_delete",
		mcp.WithTitleAnnotation("Batch Delete Groups"),
		mcp.WithDescription("Delete multiple groups at once. Provide a JSON array of group names."),
		mcp.WithString("items", mcp.Required(), mcp.Description("JSON array: [{\"item\":\"group_name\"}]")),
		mcp.WithDestructiveHintAnnotation(true),
	), groupsBatchDeleteHandler(r))
}

func groupsListHandler(r *pihole.Registry) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := getInstance(req, r)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		// Validate paging before the request: a bad parameter is a bad
		// parameter whether or not the collection turns out to be empty,
		// and an empty list is not an answer to limit=-5.
		limit, offset, err := getPage(req, maxPageLimit)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		path := "/groups"
		if name := req.GetString("name", ""); name != "" {
			path += "/" + pihole.EscapePathSegment(name)
		}

		var result pihole.GroupsResponse
		if err := c.Get(ctx, path, &result); err != nil {
			return toolError("list groups", err), nil
		}

		if len(result.Groups) == 0 {
			return mcp.NewToolResultText("No groups found."), nil
		}

		total := len(result.Groups)
		start, end := pageBounds(total, limit, offset)
		page := result.Groups[start:end]

		if wantCSV(req) {
			headers := []string{"Name", "ID", "Enabled", "Comment"}
			rows := make([][]string, 0, len(page))
			for _, g := range page {
				rows = append(rows, []string{g.Name, strconv.Itoa(g.ID), format.Bool(g.Enabled), g.Comment})
			}
			return mcp.NewToolResultText(format.CSV(headers, rows) + format.Truncate(len(page), total)), nil
		}

		var b strings.Builder
		b.WriteString(pageHeading("groups", len(page), total))
		for _, g := range page {
			status := "enabled"
			if !g.Enabled {
				status = "disabled"
			}
			fmt.Fprintf(&b, "- %s (id=%d, %s)", format.Untrusted(g.Name), g.ID, status)
			if g.Comment != "" {
				fmt.Fprintf(&b, " — %s", format.Untrusted(g.Comment))
			}
			b.WriteString("\n")
		}

		return mcp.NewToolResultText(b.String()), nil
	}
}

func groupsAddHandler(r *pihole.Registry) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := getInstance(req, r)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		vals, err := requireStrings(req, "name")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		name := vals[0]

		if err := validateMaxLength("name", name, maxNameLength); err != nil {
			return mcp.NewToolResultError("Invalid " + err.Error()), nil
		}

		body, err := crudAddBody(req, "name", name)
		if err != nil {
			return mcp.NewToolResultError("Invalid " + err.Error()), nil
		}

		var result pihole.GroupsResponse
		if err := c.Post(ctx, "/groups", body, &result); err != nil {
			return toolError("add group", err), nil
		}

		return mcp.NewToolResultText(fmt.Sprintf("**Created** group %s.", name)), nil
	}
}

func groupsUpdateHandler(r *pihole.Registry) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := getInstance(req, r)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		vals, err := requireStrings(req, "name")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		name := vals[0]

		if err := validateMaxLength("name", name, maxNameLength); err != nil {
			return mcp.NewToolResultError("Invalid " + err.Error()), nil
		}

		update, err := readEntryUpdate(req)
		if err != nil {
			return mcp.NewToolResultError("Invalid " + err.Error()), nil
		}
		newName := req.GetString("new_name", "")
		if err := validateMaxLength("new_name", newName, maxNameLength); err != nil {
			return mcp.NewToolResultError("Invalid " + err.Error()), nil
		}

		path := "/groups/" + pihole.EscapePathSegment(name)

		// The PUT replaces comment and enabled together, so whichever the
		// caller left out has to come from the group as it stands. The name is
		// not replaced: FTL keeps it when the body omits it.
		defer lockEntry(c, path)()
		var existing pihole.GroupsResponse
		if err := c.Get(ctx, path, &existing); err != nil {
			return toolError("read the group before updating it", err), nil
		}
		if len(existing.Groups) == 0 {
			return missingEntry("group named "+name, "pihole_groups_add"), nil
		}
		current := entryFields{comment: existing.Groups[0].Comment, enabled: existing.Groups[0].Enabled}

		body := update.body(current)
		if newName != "" {
			body["name"] = newName
		}

		var result pihole.GroupsResponse
		if err := c.Put(ctx, path, body, &result); err != nil {
			return toolError("update group", err), nil
		}

		return mcp.NewToolResultText(fmt.Sprintf("**Updated** group %s.", name)), nil
	}
}

func groupsDeleteHandler(r *pihole.Registry) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := getInstance(req, r)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		vals, err := requireStrings(req, "name")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		name := vals[0]

		if err := validateMaxLength("name", name, maxNameLength); err != nil {
			return mcp.NewToolResultError("Invalid " + err.Error()), nil
		}

		if err := c.Delete(ctx, "/groups/"+pihole.EscapePathSegment(name)); err != nil {
			return toolError("delete group", err), nil
		}

		return mcp.NewToolResultText(fmt.Sprintf("**Deleted** group %s.", name)), nil
	}
}

func groupsBatchDeleteHandler(r *pihole.Registry) server.ToolHandlerFunc {
	return batchDeleteHandler(r, "groups")
}
