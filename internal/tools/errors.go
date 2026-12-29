package tools

import (
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"syscall"

	"github.com/hexamatic/pihole-mcp/internal/format"
	"github.com/hexamatic/pihole-mcp/internal/pihole"
	"github.com/mark3labs/mcp-go/mcp"
)

// toolError creates an actionable MCP tool error from a Pi-hole API error.
// It inspects the error type and adds contextual guidance for tool clients
// to understand what went wrong and how to fix it.
func toolError(action string, err error) *mcp.CallToolResult {
	return mcp.NewToolResultError(toolErrorText(action, err))
}

// toolErrorText is toolError's message, for a caller that has more to add.
// withAdvice appends a sentence of advice to an error text, ending the text
// with a full stop first if it has none.
func withAdvice(text, advice string) string {
	text = strings.TrimSpace(text)
	if !strings.HasSuffix(text, ".") {
		text += "."
	}
	return text + " " + advice
}

func toolErrorText(action string, err error) string {
	msg := fmt.Sprintf("Failed to %s", action)

	var authErr *pihole.AuthError
	var notFoundErr *pihole.NotFoundError
	var validationErr *pihole.ValidationError
	var rateLimitErr *pihole.RateLimitError
	var forbiddenErr *pihole.ForbiddenError
	var uncertainErr *pihole.UncertainError
	var apiErr *pihole.APIError

	switch {
	case errors.As(err, &uncertainErr):
		msg += fmt.Sprintf(": %v. The request was sent but no reply came back, so Pi-hole may already have made "+
			"this change. Check its current state with the matching list or get tool before trying again.", uncertainErr.Err)
	case errors.As(err, &authErr):
		msg += fmt.Sprintf(": %s. %s", authErr.Message, RefusalHint(err))
	case errors.As(err, &forbiddenErr) && forbiddenErr.NotFromPiHole:
		msg += fmt.Sprintf(": %s. %s", forbiddenErr.Message, RefusalHint(err))
	case errors.As(err, &forbiddenErr) && forbiddenErr.SessionsRestricted():
		msg += fmt.Sprintf(": %s. From FTL v6.9 Pi-hole lets only an admin password list or end API "+
			"sessions, or an application password while webserver.api.app_sudo is true; the password this "+
			"server uses for that Pi-hole (PIHOLE_PASSWORD, or PIHOLE_<n>_PASSWORD for a numbered instance) "+
			"is neither. To see or end sessions without changing anything, use the Pi-hole web interface "+
			"(Settings > Web Interface / API). Otherwise use the admin password (only if two-factor authentication "+
			"is off, since this server cannot send a TOTP code), or, if it is an application "+
			"password, turn on webserver.api.app_sudo (Settings > All Settings, or "+
			"`pihole-FTL --config webserver.api.app_sudo true` on the Pi-hole), which also lets it change "+
			"settings and export or import backups.",
			forbiddenErr.Message)
	case errors.As(err, &forbiddenErr) && forbiddenErr.AppSudoRequired():
		msg += fmt.Sprintf(": %s. This server logs in to that Pi-hole with an application password "+
			"(PIHOLE_PASSWORD, or PIHOLE_<n>_PASSWORD for a numbered instance), and Pi-hole lets an "+
			"application password read settings but not change them, export a backup or import one while "+
			"webserver.api.app_sudo is false. Turn on webserver.api.app_sudo in the Pi-hole web interface "+
			"(Settings > All Settings) or with `pihole-FTL --config webserver.api.app_sudo true` on the Pi-hole, "+
			"or use the admin password instead (only if two-factor authentication is off, since this server cannot "+
			"send a TOTP code). This server cannot change the setting itself while it is "+
			"logged in with the application password.",
			forbiddenErr.Message)
	case errors.As(err, &forbiddenErr):
		msg += fmt.Sprintf(": %s", forbiddenErr.Message)
		if forbiddenErr.Hint != "" {
			msg += " (" + forbiddenErr.Hint + ")"
		}
	case errors.As(err, &rateLimitErr):
		msg += fmt.Sprintf(": %s. Too many requests — try again shortly.", rateLimitErr.Message)
	case errors.As(err, &notFoundErr):
		msg += fmt.Sprintf(": %s. The requested resource does not exist.", notFoundErr.Message)
	case errors.As(err, &validationErr):
		msg += fmt.Sprintf(": %s", validationErr.Message)
		if validationErr.Hint != "" {
			msg += " (" + validationErr.Hint + ")"
		}
	case errors.As(err, &apiErr):
		msg += fmt.Sprintf(": %s", apiErr.Message)
		if apiErr.Hint != "" {
			msg += " (" + apiErr.Hint + ")"
		}
	default:
		msg += fmt.Sprintf(": %v", err)
		if hint := TransportHint(err); hint != "" {
			msg += " " + hint
		}
	}

	// Message and hint come from Pi-hole and can carry text from the
	// network; the rest of msg is this server's own and has no line breaks.
	return format.Untrusted(msg)
}

// TransportHint returns the fix for a connection-level failure, or "" when the
// error is not one this recognises.
//
// These four never reach the Pi-hole API at all, so none of them arrives as a
// typed API error and all four used to render as a bare Go error such as
// "dial tcp 192.168.1.2:80: connect: connection refused". The README explains
// each one, but the model calling the tool does not read the README: it sees
// only this string, and without the fix in it the best it can do is retry.
//
// Exported because -check reports the same failures to a human, and the two
// surfaces giving different advice for the same error is how they drift.
func TransportHint(err error) string {
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var certInvalid x509.CertificateInvalidError

	switch {
	case errors.As(err, &unknownAuthority), errors.As(err, &hostname), errors.As(err, &certInvalid):
		return "The Pi-hole is serving HTTPS with a certificate this machine does not trust. " +
			"Install a trusted certificate on the Pi-hole, or set PIHOLE_TLS_SKIP_VERIFY=true to accept it unverified " +
			"(still encrypted, but the server's identity is no longer checked, so only on a network you control)."

	case errors.Is(err, syscall.ECONNREFUSED):
		return "Nothing is listening on that address and port. Check PIHOLE_URL, including the port, " +
			"and that the Pi-hole web interface is running. Inside a container, localhost is the container: " +
			"use the host's LAN address, host.docker.internal on Docker Desktop, or the Pi-hole container's name on a shared network."

	case isDNSError(err):
		return "The hostname in PIHOLE_URL did not resolve. Check the spelling, or use the Pi-hole's IP address instead."

	case isMissingScheme(err):
		return "PIHOLE_URL is missing its scheme. It must start with http:// or https://, for example http://192.168.1.2."
	}
	return ""
}

// RefusalHint returns the fix for a request refused for want of credentials,
// by Pi-hole or by something in front of it, or "" for any other error.
//
// The two need different advice. Pi-hole's own 401 means its password is
// wrong. A 401 or 403 without Pi-hole's reply format was answered by
// something in front of it: usually an authenticating proxy refusing this
// server, which only credentials the proxy accepts get past, but sometimes a
// proxy that puts its own page in place of every error, Pi-hole's refusal of
// the password included. Exported for -check, as TransportHint is, so both
// surfaces give the same advice.
func RefusalHint(err error) string {
	var authErr *pihole.AuthError
	var forbiddenErr *pihole.ForbiddenError
	switch {
	case errors.As(err, &authErr) && authErr.NotFromPiHole,
		errors.As(err, &forbiddenErr) && forbiddenErr.NotFromPiHole:
		return "The reply was not in Pi-hole's API format, so something in front of Pi-hole answered for it. " +
			"Usually that is an authenticating proxy refusing this server: give it credentials the proxy accepts, " +
			"user:password in PIHOLE_URL for HTTP Basic or PIHOLE_CUSTOM_HEADERS for anything else, such as a " +
			"Cloudflare Access service token (PIHOLE_<n>_URL or PIHOLE_<n>_CUSTOM_HEADERS for a numbered instance), " +
			"and if they are already set, check the proxy still accepts them, since a service token or app password " +
			"can expire or be revoked. A proxy that replaces error pages with its own hides Pi-hole's refusal the " +
			"same way, so if the proxy is not the cause, check PIHOLE_PASSWORD (PIHOLE_<n>_PASSWORD for a numbered " +
			"instance) too."
	case errors.As(err, &authErr):
		return "Check PIHOLE_PASSWORD (PIHOLE_<n>_PASSWORD for a numbered instance), or use an application password."
	}
	return ""
}

func isDNSError(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr)
}

// isMissingScheme reports whether err is net/http refusing a URL with no
// scheme. The transport builds that error with errors.New, so there is no type
// to match on and the message is the only handle available.
func isMissingScheme(err error) bool {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return false
	}
	return strings.Contains(urlErr.Error(), `unsupported protocol scheme ""`)
}
