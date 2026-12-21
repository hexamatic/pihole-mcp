package tools

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/hexamatic/pihole-mcp/internal/format"
	"github.com/hexamatic/pihole-mcp/internal/pihole"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// RegisterDomains registers domain management tools.
func RegisterDomains(s *server.MCPServer, r *pihole.Registry) {
	addTool(s, r, mcp.NewTool("pihole_domains_list",
		mcp.WithTitleAnnotation("List Domain Rules"),
		mcp.WithDescription("List domains on allow/deny lists. Filter by type (allow/deny) and kind (exact/regex), page with limit/offset. Use pihole_search_domains for cross-list search."),
		mcp.WithString("type", mcp.Description("Filter: 'allow' or 'deny'."), mcp.Enum("allow", "deny")),
		mcp.WithString("kind", mcp.Description("Filter: 'exact' or 'regex'."), mcp.Enum("exact", "regex")),
		limitParam,
		offsetParam,
		detailParam,
		formatParam,
		mcp.WithReadOnlyHintAnnotation(true),
		mcp.WithOutputSchema[DomainsListOutput](),
	), domainsListHandler(r))

	addTool(s, r, mcp.NewTool("pihole_domains_add",
		mcp.WithTitleAnnotation("Add Domain Rule"),
		mcp.WithDescription("Add domains to an allow or deny list. Supports bulk add via comma-separated domains. Use pihole_search_domains first to avoid duplicates."),
		mcp.WithString("type", mcp.Required(), mcp.Description("'allow' or 'deny'."), mcp.Enum("allow", "deny")),
		mcp.WithString("kind", mcp.Required(), mcp.Description("'exact' or 'regex'."), mcp.Enum("exact", "regex")),
		mcp.WithString("domain", mcp.Required(), mcp.Description("Domain(s) to add. Comma-separated for bulk when kind is exact; a regex is taken whole.")),
		mcp.WithString("comment", mcp.Description("Comment for the entry.")),
		mcp.WithBoolean("enabled", mcp.Description("Enabled state (default true).")),
		groupsParam(),
		mcp.WithOutputSchema[DomainsAddOutput](),
		mcp.WithOpenWorldHintAnnotation(true),
	), domainsAddHandler(r))

	addTool(s, r, mcp.NewTool("pihole_domains_update",
		mcp.WithTitleAnnotation("Update Domain Rule"),
		mcp.WithDescription("Update an existing domain rule's comment, enabled status or groups. type and kind identify the rule as it is; to move it to another, add it there and delete the original."),
		mcp.WithString("type", mcp.Required(), mcp.Description("Current type: 'allow' or 'deny'."), mcp.Enum("allow", "deny")),
		mcp.WithString("kind", mcp.Required(), mcp.Description("Current kind: 'exact' or 'regex'."), mcp.Enum("exact", "regex")),
		mcp.WithString("domain", mcp.Required(), mcp.Description("Domain to update.")),
		mcp.WithString("comment", mcp.Description("Updated comment.")),
		mcp.WithBoolean("enabled", mcp.Description("Updated enabled status.")),
		groupsParam(),
		mcp.WithIdempotentHintAnnotation(true),
	), domainsUpdateHandler(r))

	addTool(s, r, mcp.NewTool("pihole_domains_delete",
		mcp.WithTitleAnnotation("Delete Domain Rule"),
		mcp.WithDescription("Remove a domain from an allow or deny list. Requires the exact type, kind, and domain."),
		mcp.WithString("type", mcp.Required(), mcp.Description("'allow' or 'deny'."), mcp.Enum("allow", "deny")),
		mcp.WithString("kind", mcp.Required(), mcp.Description("'exact' or 'regex'."), mcp.Enum("exact", "regex")),
		mcp.WithString("domain", mcp.Required(), mcp.Description("Domain to remove.")),
		mcp.WithDestructiveHintAnnotation(true),
		mcp.WithIdempotentHintAnnotation(true),
	), domainsDeleteHandler(r))

	addTool(s, r, mcp.NewTool("pihole_domains_batch_delete",
		mcp.WithTitleAnnotation("Batch Delete Domain Rules"),
		mcp.WithDescription("Remove multiple domains at once. Each item needs domain, type (allow/deny), and kind (exact/regex)."),
		mcp.WithString("items", mcp.Required(), mcp.Description("JSON array: [{\"item\":\"domain\",\"type\":\"deny\",\"kind\":\"exact\"}]")),
		mcp.WithDestructiveHintAnnotation(true),
	), domainsBatchDeleteHandler(r))
}

func domainsListHandler(r *pihole.Registry) server.ToolHandlerFunc {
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
		path := "/domains"
		kind := req.GetString("kind", "")
		if kind != "" {
			if err := checkEnum("kind", kind, domainKinds); err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
		}
		if t := req.GetString("type", ""); t != "" {
			if err := checkEnum("type", t, domainTypes); err != nil {
				return mcp.NewToolResultError(err.Error()), nil
			}
			path += "/" + t
			if kind != "" {
				path += "/" + kind
			}
		}

		var result pihole.DomainsResponse
		if err := c.Get(ctx, path, &result); err != nil {
			return toolError("list domains", err), nil
		}
		// FTL's path puts the kind after the type, so a kind on its own
		// cannot go in the path. It used to be dropped, and kind=regex
		// listed every rule; it is applied here instead.
		if kind != "" && req.GetString("type", "") == "" {
			result.Domains = slices.DeleteFunc(result.Domains, func(d pihole.Domain) bool { return d.Kind != kind })
		}

		if len(result.Domains) == 0 {
			return mcp.NewToolResultText("No domains found."), nil
		}

		total := len(result.Domains)
		start, end := pageBounds(total, limit, offset)
		page := result.Domains[start:end]

		detail := getDetail(req)

		// Count is always the size of the whole collection; Domains carries
		// the page. At minimal the page is deliberately empty: the text was
		// already one short line, while the structured content still shipped
		// every gravity-sized entry behind it, so asking for less returned
		// exactly as many bytes. The field stays present and non-nil so the
		// declared output schema still matches.
		domains := make([]DomainOutput, 0, len(page))
		if detail != "minimal" {
			for _, d := range page {
				domains = append(domains, DomainOutput{
					Domain:  format.Untrusted(d.Domain),
					Type:    d.Type,
					Kind:    d.Kind,
					Enabled: d.Enabled,
					Comment: format.Untrusted(d.Comment),
				})
			}
		}
		output := DomainsListOutput{
			Domains: domains,
			Count:   total,
		}

		if detail == "minimal" {
			return mcp.NewToolResultStructured(output, fmt.Sprintf("%d domains.", total)), nil
		}

		if wantCSV(req) {
			headers := []string{"Domain", "Type", "Kind", "Enabled", "Comment"}
			rows := make([][]string, 0, len(page))
			for _, d := range page {
				rows = append(rows, []string{d.Domain, d.Type, d.Kind, format.Bool(d.Enabled), d.Comment})
			}
			return mcp.NewToolResultStructured(output, format.CSV(headers, rows)+format.Truncate(len(page), total)), nil
		}

		var b strings.Builder
		b.WriteString(pageHeading("domains", len(page), total))
		var groupNames func([]int) string
		for _, d := range page {
			status := "enabled"
			if !d.Enabled {
				status = "disabled"
			}
			fmt.Fprintf(&b, "- %s (%s/%s, %s)", format.Untrusted(d.Domain), d.Type, d.Kind, status)
			if d.Comment != "" {
				fmt.Fprintf(&b, " — %s", format.Untrusted(d.Comment))
			}
			if detail == "full" {
				if groupNames == nil {
					groupNames = groupNamer(ctx, c)
				}
				fmt.Fprintf(&b, " [id=%d, groups: %s]", d.ID, groupNames(d.Groups))
			}
			b.WriteString("\n")
		}

		return mcp.NewToolResultStructured(output, b.String()), nil
	}
}

func domainsAddHandler(r *pihole.Registry) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := getInstance(req, r)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		vals, err := requireStrings(req, "type", "kind", "domain")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		t, k, domain := vals[0], vals[1], vals[2]
		if err := checkDomainTypeKind(t, k); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		names := splitDomains(domain, k)
		if len(names) == 0 {
			return mcp.NewToolResultError("Parameter 'domain' is required"), nil
		}
		for _, d := range names {
			if err := validateDomainName(d, k); err != nil {
				return mcp.NewToolResultError(fmt.Sprintf("Invalid domain %q: %v", d, err)), nil
			}
		}

		// FTL wants the rules as an array. It rejects a comma-joined string
		// outright: "a.example.com,b.example.com" answered 400 "Invalid domain"
		// against FTL v6.7, so bulk add never worked when it was sent whole.
		body, err := crudAddBody(req, "domain", names)
		if err != nil {
			return mcp.NewToolResultError("Invalid " + err.Error()), nil
		}
		if res := applyGroups(ctx, c, req, body); res != nil {
			return res, nil
		}

		path := fmt.Sprintf("/domains/%s/%s", t, k)
		var result pihole.DomainsResponse
		if err := c.Post(ctx, path, body, &result); err != nil {
			return toolError("add domain", err), nil
		}

		// FTL adds what it can and answers 201 even when some rules failed,
		// typically because they were already on the list. It answers 400 only
		// when every rule failed. The reply used to read "Domain added" with
		// the failures only in prose, so a caller could take a partly failed
		// batch for a complete one.
		output := DomainsAddOutput{Requested: len(names), Added: []string{}, Failed: []DomainAddFailed{}}
		if p := result.Processed; p != nil {
			for _, ok := range p.Success {
				output.Added = append(output.Added, format.Untrusted(ok.Item))
			}
			for _, e := range p.Errors {
				output.Failed = append(output.Failed, DomainAddFailed{Domain: format.Untrusted(e.Item), Error: format.Untrusted(e.Error)})
			}
		} else {
			// An FTL that does not report per-rule results added them all,
			// or it would have answered with an error.
			output.Added = append(output.Added, names...)
		}

		var b strings.Builder
		if len(output.Failed) == 0 {
			fmt.Fprintf(&b, "**Added %d rule(s)** to the %s/%s list.\n", len(output.Added), t, k)
		} else {
			fmt.Fprintf(&b, "**Added %d of %d rules** to the %s/%s list. Pi-hole refused %d:\n",
				len(output.Added), output.Requested, t, k, len(output.Failed))
			for _, f := range output.Failed {
				fmt.Fprintf(&b, "- Failed: %s (%s)\n", format.Untrusted(f.Domain), format.Untrusted(f.Error))
			}
		}
		for _, a := range output.Added {
			fmt.Fprintf(&b, "- Added: %s\n", a)
		}

		return mcp.NewToolResultStructured(output, b.String()), nil
	}
}

func domainsUpdateHandler(r *pihole.Registry) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := getInstance(req, r)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		vals, err := requireStrings(req, "type", "kind", "domain")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		t, k, domain := vals[0], vals[1], vals[2]
		if err := checkDomainTypeKind(t, k); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		if err := validateDomainName(domain, k); err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Invalid domain: %v", err)), nil
		}
		// FTL stores an exact domain in lower case and lowercases the one a
		// write names (src/api/list.c), so "Example.com" updated the rule
		// for example.com, but the read before the write is not folded and
		// found nothing.
		if k == "exact" {
			domain = asciiLower(domain)
		}

		update, err := readEntryUpdate(req)
		if err != nil {
			return mcp.NewToolResultError("Invalid " + err.Error()), nil
		}

		path := fmt.Sprintf("/domains/%s/%s/%s", t, k, pihole.EscapePathSegment(domain))

		// The PUT replaces comment and enabled together, so whichever the
		// caller left out has to come from the entry as it stands.
		defer lockEntry(c, path)()
		var existing pihole.DomainsResponse
		if err := c.Get(ctx, path, &existing); err != nil {
			return toolError("read the domain before updating it", err), nil
		}
		if len(existing.Domains) == 0 {
			return missingEntry(fmt.Sprintf("%s/%s rule for %s", t, k, domain), "pihole_domains_add"), nil
		}
		current := entryFields{comment: existing.Domains[0].Comment, enabled: existing.Domains[0].Enabled}

		body := update.body(current)
		if res := applyGroups(ctx, c, req, body); res != nil {
			return res, nil
		}

		var result pihole.DomainsResponse
		if err := c.Put(ctx, path, body, &result); err != nil {
			return toolError("update domain", err), nil
		}

		return mcp.NewToolResultText(fmt.Sprintf("**Updated** %s on %s/%s list.", domain, t, k)), nil
	}
}

func domainsDeleteHandler(r *pihole.Registry) server.ToolHandlerFunc {
	return func(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		c, err := getInstance(req, r)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		vals, err := requireStrings(req, "type", "kind", "domain")
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		t, k, domain := vals[0], vals[1], vals[2]
		if err := checkDomainTypeKind(t, k); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}

		if err := validateDomainName(domain, k); err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("Invalid domain: %v", err)), nil
		}

		path := fmt.Sprintf("/domains/%s/%s/%s", t, k, pihole.EscapePathSegment(domain))
		if err := c.Delete(ctx, path); err != nil {
			return toolError("delete domain", err), nil
		}

		return mcp.NewToolResultText(fmt.Sprintf("**Deleted** %s from %s/%s list.", domain, t, k)), nil
	}
}

func domainsBatchDeleteHandler(r *pihole.Registry) server.ToolHandlerFunc {
	return batchDeleteHandler(r, "domains")
}

// splitDomains turns the domain parameter into the rules to create. Exact
// names are comma-separated for bulk add; a regex is never split, because a
// comma is significant inside a quantifier and splitting ^ads{1,3}\.example\.com
// would send two fragments, neither of which compiles.
func splitDomains(domain, kind string) []string {
	if kind == "regex" {
		if strings.TrimSpace(domain) == "" {
			return nil
		}
		return []string{domain}
	}
	var out []string
	for _, d := range strings.Split(domain, ",") {
		if d = strings.TrimSpace(d); d != "" {
			out = append(out, d)
		}
	}
	return out
}
