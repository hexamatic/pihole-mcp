# Changelog

All notable changes to `pihole-mcp` are documented in this file.

The format is based on [Keep a Changelog 1.1.0](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

The release body on GitHub for each tagged version is sourced from the matching section in this file. The `[Unreleased]` section accumulates user-visible changes between releases.

## [Unreleased]

## [v0.12.0] - 2026-12-29

### Highlights

v0.12.0 lets the server reach a Pi-hole that sits behind an authenticating proxy. A proxy that takes HTTP Basic, such as Authentik with an app password, already worked with the credentials in `PIHOLE_URL`. One that wants something else, such as a Cloudflare Access service token, can now be given its headers with `PIHOLE_CUSTOM_HEADERS`, which [@cuthulino](https://github.com/cuthulino) contributed in [#120](https://github.com/hexamatic/pihole-mcp/pull/120). The headers go with every request, the login and the logout included, are checked at startup so a mistake stops the server rather than being sent, and never appear in output or logs.

Two things also change for anyone already behind a proxy. A refusal from the proxy used to be reported as a wrong Pi-hole password, and it is now told apart, with advice on what the proxy needs. Each such refusal also left a Pi-hole session behind until it timed out, so a proxy that refused now and then could fill Pi-hole's API sessions and lock out the web interface; the server now logs the old session out first.

### Added

- **A Pi-hole behind an authenticating proxy that needs more than HTTP Basic can now be reached.** Cloudflare Access, for example, wants a service token's `CF-Access-Client-Id` and `CF-Access-Client-Secret` headers on every request, and the server had no way to send them. `PIHOLE_CUSTOM_HEADERS` (`PIHOLE_<n>_CUSTOM_HEADERS` for a numbered instance) adds `Name: value` headers, one per line or separated by `\n`, to every request to that Pi-hole, the login and the logout included, and `PIHOLE_CUSTOM_HEADERS_FILE` reads them from a file such as a mounted secret. They are checked at startup: a malformed line, a header given twice or left empty, a header the server manages itself, or an `Authorization` header beside credentials in `PIHOLE_URL` is refused, naming the variable and the line but never the value, and `-check` lists the header names it read. A proxy that takes HTTP Basic, such as Authentik with an app password, already works with the credentials in `PIHOLE_URL`, and the README now says so. Contributed by [@cuthulino](https://github.com/cuthulino) ([#120](https://github.com/hexamatic/pihole-mcp/pull/120)).

### Changed

- **A refusal from a proxy in front of Pi-hole is no longer reported as a wrong password.** A 401 or 403 without Pi-hole's reply format was answered by something in front of Pi-hole, usually an authenticating proxy, and the error used to say only to check `PIHOLE_PASSWORD`. It now says the reply was not Pi-hole's and how to give the server credentials the proxy accepts, and still names the password for a proxy that hides Pi-hole's own refusal behind an error page, in tool errors and in `-check`. `-check` also gives the password advice for Pi-hole's own refusal, which it used to leave out.
- **A redirect to another host or port now asks you to check it before pointing `PIHOLE_URL` there.** A redirect whose address still held Pi-hole's API path was answered with the address to set, wherever it pointed. Every login sends the Pi-hole password, and every request the custom headers, to `PIHOLE_URL`, so the error now says when the address is on another host or port and to check it is your Pi-hole first, and warns that a redirect from https to http would send them unencrypted.
- **A redirect to a sign-in page now says how to get past it.** When something in front of Pi-hole redirects the server to a sign-in page, the error used to say only to point `PIHOLE_URL` somewhere else. It now also says how to give the server credentials the proxy accepts: `user:password` in `PIHOLE_URL` for HTTP Basic, or `PIHOLE_CUSTOM_HEADERS` for anything else.

### Fixed

- **A change that a proxy answered for is no longer reported as done.** A sign-in page served with a 200 rather than a redirect, or a redirect status with no address, used to pass for Pi-hole's reply, so a deletion or a gravity rebuild that never reached Pi-hole was reported as done. Pi-hole's API never answers with a web page, so both are now errors that say what answered and how to get past it.
- **Text from a reply no longer carries the credentials the server sent.** A proxy that echoed a custom header value, the Pi-hole password, the session ID or the credentials in `PIHOLE_URL` in a reply shaped like Pi-hole's had it passed on to tool errors and `-check`. Every credential the server sends is now hidden in such text, and the reason for a refused login is only taken from a reply that is Pi-hole's.
- **A malformed redirect address no longer shows the credentials in it.** An address without the two slashes after the scheme, such as `http:user:secret@host`, was printed whole in the redirect error. Only a well-formed http or https address is shown now.
- **A proxy refusing a request no longer leaves a Pi-hole session behind.** On a 401 the server logs in again, and the old session was left to time out. When the 401 came from a proxy rather than Pi-hole, that session was still live and held one of Pi-hole's API seats (`webserver.api.max_sessions`, 16 by default) for 30 minutes, so a proxy that refused now and then could fill the pool and lock out the web interface. The old session is now logged out first. If Pi-hole does not confirm the logout, no more than five sessions are left behind in any 30 minutes, or until the server sees FTL restart; after that the server keeps its session and reports the refusal rather than logging in again.

## [v0.11.0] - 2026-12-21

### Highlights

v0.11.0 fixes a restore that could replace more than it was asked to, and everyone on v0.10.1 should upgrade. A true-or-false argument the server could not read used to take the flag's default, and every flag of `pihole_teleporter_import` defaults to true, so a restore limited to DHCP leases with `config` given as `"no"` replaced the Pi-hole's configuration as well. Every flag is now read strictly, and a value that is not true or false is refused before anything is sent.

With debug logging on, Pi-hole FTL v6.9 and earlier write session IDs and password hashes to their logs, and the log tools passed them on to the client; they are now hidden. A Pi-hole on FTL v6.9 or earlier is warned about the twelve advisories FTL v6.9.1 fixes, three of them rated high, and every change is now tested against FTL v6.9.1. Behind a reverse proxy on the same machine, the HTTP and SSE transports no longer refuse a host that `PIHOLE_ALLOWED_ORIGINS` allows.

The server can now be installed in Claude Desktop from a single file, with no Docker and no configuration file to edit, on macOS and on Windows x64. The MCP SDK moves to mcp-go 1.10.0. Some arguments that used to be accepted are now refused, so read **Upgrading from v0.10.1** before you update.

### Upgrading from v0.10.1

Most setups need no changes. These are the differences you might notice.

- **True-or-false arguments.** Each must be `true` or `false`, or the same as a string such as `"false"`. Anything else, including `"yes"`, `"no"` and a number such as `1`, is refused and nothing is changed, where it used to take the flag's default; `pihole_dns_set_blocking` read any number but 0 as true. A flag left out still takes its default, and `pihole_teleporter_import` also refuses a flag given as `null`.
- **HTTP.** A request that names no session gets 400 instead of 404.
- **SSE.** A tool call still running when its client disconnects is now stopped, as it already was over HTTP.
- **stdio.** A client with more than 105 tool calls outstanding at once gets an error for each one beyond that.
- **Logs.** A session ID, CSRF token or password hash in a log line is shown as `(hidden)`.
- **TLS.** With `PIHOLE_TLS_SKIP_VERIFY` on, the server logs a warning at every start.

### Security

- **With debug logging on, the log tools passed on session IDs and password hashes.** FTL v6.9 and earlier, with `debug.api` on, write the session ID of every authenticated request and the CSRF token behind a failed check to `FTL.log`, and at every login the stored password hash with its salt; the `sid` parameter of a request that carries one also appears in the web server log ([GHSA-6c3v-crx4-3m84](https://github.com/pi-hole/FTL/security/advisories/GHSA-6c3v-crx4-3m84), [GHSA-mr56-6wh4-727j](https://github.com/pi-hole/FTL/security/advisories/GHSA-mr56-6wh4-727j)). `pihole_logs_ftl`, `pihole_logs_webserver` and `pihole_logs_dns` returned those lines as they were, so the credentials reached the MCP client and anything it keeps. Each is now shown as `(hidden)`. FTL v6.9.1 no longer writes them. Present since v0.1.0.
- **A pull request from a fork could start the MCP Registry publish.** The publish workflow runs when a workflow called Release completes, and it checked only that name and that the branch looked like a version, so a pull request adding a workflow of that name, from a branch named like a version, would start it. The registry listing could then be published during a release, before the release had attested its images. It now runs only for a tag push of this repository's own release workflow. Present since v0.8.1.
- **A release whose Homebrew or Scoop update failed published its container images without build provenance.** goreleaser records the pushed images in `artifacts.json` only once every publisher has finished, and the tap and bucket updates run last, so when one of them failed, the image attestation steps found no images and were skipped. They now fall back to the digests goreleaser writes straight after pushing the images. Present since v0.9.0.

### Added

- **Claude Desktop can install the server from a single file, with no Docker.** Each release now includes an MCP Bundle (`.mcpb`) for macOS, carrying a universal binary for Apple silicon and Intel, and one for Windows. Opening a bundle installs the server and asks for the Pi-hole URL and password, with a switch for read-only mode, in place of editing a configuration file. Both bundles are listed in `SHA256SUMS` under its cosign signature, carry SLSA build provenance, and are published to the MCP Registry beside the container image, so a registry client no longer needs Docker to install from the listing.
- **The server now logs a warning at every start with `PIHOLE_TLS_SKIP_VERIFY` on.** The setting accepts any certificate, so anyone on the network path could pose as the Pi-hole and read its password, and the Claude Desktop extension offers it as a checkbox. The warning says so, and the checkbox is labelled as insecure.

### Fixed

- **A true-or-false argument that was neither took its default, which for `pihole_teleporter_import` widened a restore.** The tools read flags such as `config`, `restart` and `enabled` with a reader that turns any value it cannot read, such as `"no"`, into the flag's default, and most of those defaults are true. A restore limited to DHCP leases but given `config: "no"` replaced the configuration as well, `restart: "no"` restarted FTL, and `enabled: "no"` added a live rule. Every flag is now read strictly: `true` and `false`, or the same as strings, are accepted, and anything else, a number included, is refused before anything is sent. `pihole_teleporter_import`, whose flags all default to true, also refuses one given as `null`, as it already did for `mode`; a flag left out still means true. The same was true of `enabled` in the update tools, where `"false"` kept the entry enabled and the tool reported it updated, and of `blocking` in `pihole_dns_set_blocking`, which read any number but 0 as true. Present since v0.1.0.
- **A Pi-hole on FTL v6.9 or earlier got no warning about the twelve advisories FTL v6.9.1 fixes.** Pi-hole 2026.12.0, released on 20 December, ships FTL v6.9.1 with fixes for twelve published advisories, three of them rated high, among them application sessions taking over admin sessions through session IDs written to the debug log ([GHSA-6c3v-crx4-3m84](https://github.com/pi-hole/FTL/security/advisories/GHSA-6c3v-crx4-3m84)). `pihole-mcp -check`, `pihole_info_version` and `pihole_padd` now include them, so a v6.9 Pi-hole is told to update and older releases report the full count. The FTL v6.9 test job now runs against v6.9.1, where every tool passes end to end.
- **Behind a reverse proxy on the same machine, the HTTP and SSE transports refused requests that `PIHOLE_ALLOWED_ORIGINS` allowed.** A proxy such as Caddy connects over loopback and passes on the Host the client asked for. The MCP SDK refused any Host that was not loopback on a loopback connection, after the allowlist had already accepted it, so the proxy got 403 for a host the allowlist names, and even with enforcement switched off with `*`, the setting the README suggests behind a reverse proxy. The allowlist is now the only Host check, as documented, and it still applies to every connection. Present since v0.6.0.
- **`pihole_teleporter_import`'s plan could name the wrong gravity database when `files.gravity` is set by an environment variable.** From FTL v6.8, an import keeps a setting forced through `FTLCONF_files_gravity`, so the `files.gravity` in the archive's `pihole.toml` does not change which entry Pi-hole takes the lists, rules, groups and clients from. The plan followed the archive's setting anyway, and listed as imported an entry Pi-hole skips, and as skipped the one it imports. It now checks whether the setting is forced and, on FTL v6.8 or later, says that the archive's setting is ignored; when it cannot read the release, each entry whose fate depends on it says what each release does with it. Present since v0.10.0.

### Dependencies

- `github.com/mark3labs/mcp-go` 1.5.0 to 1.10.0. Over HTTP, a request that names no session is now refused with 400 instead of 404. Over SSE, a tool call still running when its client disconnects is now stopped, as it already was over HTTP, since its result can no longer be delivered. Over stdio, a client with more than 105 tool calls outstanding at once (five running and a queue of 100) now gets an error for each call beyond that, where it used to wait, and once 100 of those errors are waiting to be sent, the server stops reading its requests. The upgrade also clears [GO-2026-6911](https://pkg.go.dev/vuln/GO-2026-6911), which dependency scanners report against the module but which is in the SDK's client code, which this server does not use.
- cosign v3.1.2 to v3.1.7 for signing and checking releases, which closes several signature verification advisories, with `mcp-publisher` 1.8.7 to 1.8.41, the CodeQL action to v4.39.7, and commitlint, osv-scanner and the Go build image to their current releases

### Installation

**Claude Desktop (macOS and Windows x64):** download `pihole-mcp_0.11.0_darwin_universal.mcpb` or `pihole-mcp_0.11.0_windows_amd64.mcpb` from the release assets and open it. Claude Desktop asks for your Pi-hole's URL and password. [README.md](https://github.com/hexamatic/pihole-mcp#claude-desktop-extension) has the details.

**MCP Registry.** Add by name in any client that supports registry install:
```
io.github.hexamatic/pihole-mcp
```

**Homebrew (macOS and Linux):**
```
brew install hexamatic/tap/pihole-mcp
```

**Scoop (Windows):**
```
scoop bucket add hexamatic https://github.com/hexamatic/scoop-bucket
scoop install pihole-mcp
```

**Go install:**
```
go install github.com/hexamatic/pihole-mcp/cmd/pihole-mcp@v0.11.0
```

**Docker (multi-arch):**
```
docker pull ghcr.io/hexamatic/pihole-mcp:0.11.0
```

**Binary download:** grab the archive, `.deb` or `.rpm` for your platform from the release assets. Every archive and both Claude Desktop bundles are checksummed and cosign-signed; the archives ship with an SPDX SBOM, and the archives, bundles and container images carry SLSA build provenance. [SECURITY.md](https://github.com/hexamatic/pihole-mcp/blob/main/SECURITY.md#verifying-release-artefacts) has the command to verify each.

### Requirements

- Pi-hole v6.2 or later with the REST API enabled, verified against FTL v6.9.1 and v6.7.
  - Two tools need more: `pihole_config_properties` requires v6.6.1 and `pihole_action_flush_network` requires v6.3.
  - Every FTL release before v6.9.1 is affected by published security advisories, and the server says which.
- An admin password or [application password](https://docs.pi-hole.net/api/auth/). An application password can change settings and, on FTL v6.8, export backups, only with `webserver.api.app_sudo` turned on. From FTL v6.9 the same applies to listing or ending API sessions.
- macOS 13 Ventura or later for the macOS binaries and the macOS bundle.
- Docker, if installing the container image through the MCP Registry listing.

### Configuration

No new environment variables, and an existing configuration needs no changes. In the Claude Desktop bundle, the form's fields set `PIHOLE_URL`, `PIHOLE_PASSWORD`, `PIHOLE_READ_ONLY` and `PIHOLE_TLS_SKIP_VERIFY`.

## [v0.10.1] - 2026-12-13

### Highlights

v0.10.1 is a security and correctness release, and everyone on v0.10.0 should upgrade. The v0.10.0 binaries and images were built with go1.27.3, which carries seven Go standard library advisories that this server's code can reach, five of them in `net/http` and `net/http/httputil`; v0.10.1 is built with go1.27.5. A reverse-proxy password in `PIHOLE_URL` that contained `/`, `?` or `#` could be printed in full at startup, and is now hidden whatever it contains.

Several tools could do something other than what they reported. `pihole_teleporter_import` ran a live import when `mode` was mistyped, `pihole_dns_set_blocking` turned a negative timer into a permanent change, a fractional ID could delete a different device, a pruning `pihole_instance_sync` could quietly take clients out of a group, `pihole_config_set` sent changes it had not been able to check, and a backup that could not be opened was reported as saved and used as a rollback point. Each of these now refuses, or reports exactly what Pi-hole did.

Pi-hole FTL v6.9, released on 11 November, joins the versions tested on every change. The session tools now explain its new rule that an application password can list or end API sessions only with `webserver.api.app_sudo` on, and a Pi-hole still on FTL v6.8 gets a warning about the seven advisories v6.9 fixes. The verification commands in `SECURITY.md` now name the release workflow and tag exactly, where they used to accept a signature from any workflow in this repository.

### Security

- **The v0.10.0 binaries and images carry seven reachable Go standard library advisories.** They were built with go1.27.3, and GO-2026-6859 (`net/http`), GO-2026-7037, GO-2026-7038, GO-2026-7039, GO-2026-7049, GO-2026-7051 and GO-2026-7052 were disclosed after it shipped; all are fixed in go1.27.5, which this release is built with. `golang.org/x/net` moves to 0.65.0, because GO-2026-7051 and GO-2026-7052 are in its HTTP/2 and IDNA code as well, with `golang.org/x/sys` 0.51.0 and `golang.org/x/text` 0.45.0 alongside it. Every reachable advisory `govulncheck` reports against the previous build is cleared.
- **A reverse-proxy password containing `/`, `?` or `#` could be printed in full.** `PIHOLE_URL` may carry credentials for a proxy in front of Pi-hole, and the server hides them wherever it prints the address. A password with one of those characters unescaped either stops the URL parsing or makes part of it read as the host, and in both cases the redaction added in v0.10.0 returned the address unchanged: into the configuration error at startup (which reaches the MCP client's log or `docker logs`) and into the `-check` report. Everything before the last `@` is now hidden whatever it contains, and a scheme is kept only when it is `http://` or `https://` at the start, so a `://` inside a password on a URL missing its scheme no longer shows what precedes it. A URL that parses with an `@` after the host, such as a password of `123/ss` that turns `admin:123` into the host, is now refused at startup with advice to percent-encode the password, instead of being used to connect, where the connection error printed the whole URL.
- **The documented release verification accepted signatures from any workflow in this repository.** The `cosign` commands in `SECURITY.md` matched the signing identity with a pattern that only required it to start with the repository's address, and the `gh attestation verify` commands checked only the repository. The release rehearsal produces genuine signatures on every release-configuration pull request, so "Verified OK" proved less than the text claimed. The commands now name the release workflow and the release tag exactly; the v0.10.0 checksums, images and archives all verify with them.
- **A release could finish green with an image that had no build provenance.** When the release did not find exactly two images to attest, it printed an error and carried on, and the MCP Registry was then updated as for a complete release. The release now fails in that case, so someone looks before it is announced. `SECURITY.md` also no longer claims that backups are readable by their owner only on Windows, where a file takes the permissions of the folder it is written to.

### Fixed

- **A pruning `pihole_instance_sync` could take clients, rules and lists out of a group without showing it.** A group only the target had was planned as one deletion, but Pi-hole removes a group's memberships along with the group, so every client, rule and list on the target in that group silently left it, including entries in categories the sync was not comparing, and a rule or list whose only group it was was left in none. The sync now reads which of the target's clients, rules and lists belong to each group it would delete, and refuses the prune in plan and apply mode alike, naming the group, the entries that stay in it and how to proceed. Entries the same sync deletes do not count, unless their own deletion fails, in which case the group is kept and its step reported as failed. Membership is read again just before each group is deleted, so an entry that joins the group after the plan keeps it too. A sync that compares groups without pruning reads nothing beyond its own categories. Present since v0.5.0.
- **`pihole_instance_sync` copied `file://` lists to a Pi-hole that `pihole_lists_add` refuses them on.** v0.10.0 made `pihole_lists_add` refuse a local `file://` list on FTL before v6.5, where one can read any file Pi-hole can read (GHSA-667h-gpmh-7gxc), but a sync added the source's lists to the target directly, without that check. A sync that would add a `file://` list, or update one the target already has, which can enable it, is now refused in plan and apply mode alike when the target runs an affected release or its release cannot be read, and both tools share one check. Present since v0.10.0.
- **The structured results of `pihole_instance_diff` and `pihole_instance_sync` carried Pi-hole's text as it was.** v0.10.0 flattened text from the network onto one line in every reply, but the plan steps, step results and restart error in these two tools' structured output were missed, so a comment, group name or error message with a line break in it reached the client intact. They are now flattened as the text reply already was, and so is the restart error in the text reply. The sync still compares and writes the original values. Present since v0.5.0.
- **A confirm token for one pair of instances could confirm the same plan between another pair.** The token hashed the source and target names joined by `->`, which an instance name may contain, so a plan from `east` to `lab->west` gave the same token as an identical plan from `east->lab` to `west`. The names are now quoted. A token from a plan made before upgrading no longer matches; plan again. Present since v0.5.0.
- **A `pihole_instance_sync` that applied some steps and failed others reported success.** Only a sync in which every step failed was an error, so a client reading the result's error flag took a partly applied sync for a finished one, with the target left somewhere between its old state and the source's. Any failed step now makes the call an error, and so does a CNAME change saved without FTL coming back from the restart it needs. The reply still carries every step's result and the backup's path, says the target is only partly synced, and says how to see what is left or go back to the backup, naming the target instance for `pihole_teleporter_import`, which would otherwise import into the default instance. Present since v0.5.0.
- **`pihole_config_set` sent a change it had not been able to check, and reported it as made.** Before writing, the tool reads the current settings to refuse a key Pi-hole does not recognise and to learn whether the change makes FTL restart. When that read failed, the write went ahead anyway: Pi-hole skipped a misspelt key, the reply said "Config updated", and a change that restarts FTL was reported before FTL was back. The tool now sends nothing when the read fails, and says so and to try again. `pihole_config_add_value`, `pihole_config_remove_value` and the four local DNS write tools did the same when they could not read whether their change restarts FTL, and now also send nothing; `pihole_config_add_value` and `pihole_config_remove_value` name a setting Pi-hole does not have instead of sending the write. Present since v0.10.0.
- **A backup that could not be opened was reported as saved, and imports and syncs accepted one as their rollback point.** Only the first four bytes of an export were checked, so a transfer cut short, or a reply that merely began like a zip archive, was saved as "Backup saved". `pihole_teleporter_import` and `pihole_instance_sync` take the same export before they change anything, and went on to change the Pi-hole with a backup that could not restore it. Every backup is now read back as an archive once saved, every entry to its end so a damaged one is caught, and must hold Pi-hole's configuration, `etc/pihole/pihole.toml`, which every export carries. A backup that fails the check is removed, the export is an error, and an import or sync changes nothing. A rollback backup larger than the 50 MiB Pi-hole accepts for an import is now flagged, with how to restore it on the Pi-hole host instead. Present since v0.1.0 for exports, since v0.5.0 for sync and since v0.10.0 for import.
- **`pihole_action_flush_logs` replied that only the last 24 hours had gone, even when Pi-hole had deleted every stored query.** FTL before v6.8 deletes everything in the long-term database up to the moment of the call. v0.10.0 corrected the tool description but not the reply, which still said "Last 24 hours purged" on every version. The reply now says what the description says. Present since v0.1.0.
- **`pihole_teleporter_import` ran a live import for any `mode` other than exactly `plan`.** The tool checked only for `plan` and treated every other value as `apply`, and the list of modes in its schema is advice rather than a check, so a typo such as `pland`, a capital letter, or a value that was not text replaced the configuration, gravity tables and DHCP leases of a caller who only meant to see what the archive held. A mode other than `apply` or `plan`, including an explicit `null`, is now refused before anything is sent, saying nothing was imported; leaving `mode` out still means `apply`. Present since v0.10.0.
- **`pihole_dns_set_blocking` made a permanent change when given a timer of zero, a negative timer, or one that was not a number.** The tool dropped any such timer without a word and sent the change alone, so a pause meant to end by itself switched blocking off for the whole network until someone noticed, and was reported as done. FTL treats the same values as no timer, so passing them on would not have helped. A timer is now refused unless it is a number of seconds, 1 or more, and the refusal says nothing was changed. A timer sent as JSON `null` still means no timer. Present since v0.1.0.
- **`pihole_network_delete_device`, `pihole_auth_revoke_session` and `pihole_info_dismiss_message` acted on a different record when given an ID with a fraction.** The ID was rounded towards zero, so `12.9` deleted device 12 and `0.5` revoked session 0, which may be the web interface's. An ID must now be a whole number of 0 or more, and anything else is refused with the reason and where to find the right ID, rather than the old "id is required". Present since v0.2.0 for sessions, v0.3.0 for devices and v0.6.0 for messages.
- **`pihole_local_cname_add` stored a different TTL from the one it was given.** A TTL with a fraction was rounded towards zero, and a negative TTL, or one that was not a number, was dropped so the record took Pi-hole's default. A TTL that is not a whole number from 0 to 604800 is now refused, saying nothing was added. Present since v0.9.0.
- **The README's Docker example for keeping backups failed on Linux.** The image runs as an unprivileged user (UID 65532), which cannot write to a host directory owned by the person running it, so following the example gave "permission denied" on every export, and imports and syncs refused to run because the backup they take first failed. The README now says to add `--user` with your own UID and GID, or to hand the directory to UID 65532, and that Docker Desktop needs neither. Present since v0.10.0.
- **`pihole_auth_sessions` and `pihole_auth_revoke_session` gave the wrong reason when they failed with an application password on FTL v6.9.** FTL v6.9 stops an application password from listing or ending API sessions unless `webserver.api.app_sudo` is on ([GHSA-x6xh-vxcm-g8rm](https://github.com/pi-hole/FTL/security/advisories/GHSA-x6xh-vxcm-g8rm)). The refusal names `app_sudo`, so the tools explained that an application password could read settings but not change them, which says nothing about sessions. They now say that FTL v6.9 lets only the admin password, or an application password with `app_sudo` on, use the session tools; that the web interface can list and end sessions without changing anything; and that turning on `app_sudo` also lets the application password change settings and backups. Both tool descriptions mention it.
- **The advice for a full API session pool pointed at tools that cannot run.** When Pi-hole refuses the login because every session seat is taken, the error suggested freeing one with `pihole_auth_sessions` and `pihole_auth_revoke_session`, which need a seat of their own. It now says to raise `webserver.api.max_sessions` above its current value on the Pi-hole, end idle sessions from a web interface that is already logged in, or wait for them to expire. The README troubleshooting section says the same. Present since v0.6.0.
- **A Pi-hole on FTL v6.8 got no security warning, although FTL v6.9 fixes seven published advisories for it.** `pihole-mcp -check`, `pihole_info_version` and `pihole_padd` warn when a Pi-hole runs an FTL release with published security advisories, but the list they check was last updated for v6.8. It now includes the seven advisories FTL v6.9 fixes, the worst rated high ([GHSA-pj9m-9623-2g75](https://github.com/pi-hole/FTL/security/advisories/GHSA-pj9m-9623-2g75)), so a v6.8 Pi-hole is told to update and older releases report the full count.

### Dependencies

- Go toolchain go1.27.3 to go1.27.5 (see Security above), with `golang.org/x/net` 0.62.0 to 0.65.0, `golang.org/x/sys` 0.49.0 to 0.51.0 and `golang.org/x/text` 0.43.0 to 0.45.0
- OpenTelemetry (`go.opentelemetry.io/otel`, its SDK and the OTLP HTTP exporter) 1.47.0 to 1.48.0
- Ten GitHub Actions updates across CI and the release workflow, each still pinned to a commit; cosign itself stays pinned at v3.1.2

## [v0.10.0] - 2026-11-02

### Highlights

Upgrade from any earlier release. Every binary and container image up to v0.9.0 was built with a Go toolchain carrying twelve reachable standard-library advisories, all disclosed after v0.9.0 shipped. `pihole_teleporter_export` could overwrite any file the server could write, and read-only mode offered it. The configuration tools could change the settings behind several published FTL advisories, two of them remote code execution. Text from the network, such as a queried domain or a device's hostname, reached the model as if the server had written it. All of that is fixed, along with more than thirty other defects, many of them tools that misreported what Pi-hole had done:

- a failed export saved as a backup;
- a gravity rebuild reported as failed when it took longer than 30 seconds, and as complete when it failed;
- updates that created the entry they were meant to change;
- `pihole_info_system` reporting 0% CPU and a stopped resolver on every Pi-hole;
- the log tools showing the oldest lines instead of the newest;
- response times read a thousand times too large.

Writes that make FTL restart now wait for it, so the next change no longer loses its reply. Clients, domain rules and lists can be put in groups by name. The server warns when a Pi-hole runs an FTL release with published advisories, which today means every release before v6.8. `PIHOLE_BACKUP_DIR` keeps backups in one directory. Clients on MCP revision `2026-07-28` are served alongside those on `2025-11-25`. Every change is tested against Pi-hole FTL v6.8 as well as v6.7.

Some tools now refuse what they used to do quietly, and the macOS binaries need macOS 13. Read **Upgrading from v0.9.0** before you update.

### Upgrading from v0.9.0

Most setups need no changes. These are the differences you might notice.

- **macOS 13 Ventura or later.** Go 1.27 raised the minimum for the macOS binaries. v0.9.0 is the last release that runs on macOS 12.
- **Startup checks.**
  - These instance names now fail at startup: `all`, `clients`, `domains`, `lists`, `instances`, `status` and `summary`. Rename the instance.
  - A `PIHOLE_URL` that redirects is now an error rather than being followed. The error says what to set it to; for a proxy that switches to HTTPS, that is the `https://` address.
- **Backups.**
  - Read-only mode no longer offers `pihole_teleporter_export`.
  - An export is always a new `.zip` file: it never replaces an existing one, and it takes one Pi-hole at a time rather than `instance=all`.
  - `pihole_teleporter_import` takes a backup of the current configuration first; `snapshot=false` skips it.
- **Configuration.** `pihole_config_set`, `pihole_config_add_value` and `pihole_config_remove_value` refuse:
  - the settings that can run programs or read files, which their descriptions name;
  - values containing a line break;
  - for `pihole_config_set`, any request holding a key Pi-hole does not recognise.

  `pihole_config_set` replies with what changed rather than the whole configuration.
- **Other refusals.**
  - The update tools refuse an entry that does not exist, where they used to create it; use the add tools.
  - `pihole_dns_set_blocking` refuses `blocking=true` with a timer while blocking is already on, since FTL v6.8 would switch it off when the timer ends.
  - `pihole_lists_add` refuses `file://` lists on FTL before v6.5.
  - `pihole_instance_sync` refuses a prune that would empty a category on the target.
- **Waits.** Changes that make FTL restart, such as CNAME records, upstream servers or cache size, now return once FTL is back, about two seconds later.
- **Prompts with `PIHOLE_TOOLSETS`.** A prompt is offered when the tools it cannot do without are selected, and it names any step to skip.
- **Output.**
  - `pihole_info_system`'s structured output drops `disk_percent` and `dns_running`, which were always zero and false, and reports memory in KiB.
  - `pihole_stats_database_upstreams` no longer shows a response time, which FTL never records for that range.
  - The log tools show the newest lines.

### Security

- **Text from the network reached replies as it was, so it could pass for the server's own words.** Anyone who can make a device query a domain, name a device, or reach the web interface chooses some of what Pi-hole records: queried domains, DHCP hostnames, client user agents, log lines. A line break or backtick in one could start a heading, a list item or a code block in a reply. Every such value is now flattened onto its line, with line breaks and control characters turned to spaces and text direction controls dropped, in text, CSV, structured output and error replies alike, and values shown between backticks or in a fenced block get a fence no backtick in them can close. Nothing else changes, so a domain, regex rule, list address or group name read from a reply still works when given back to a write tool. The server instructions also say that this text is data, not instructions.
- **`pihole_teleporter_export` could overwrite any file the server could write, and read-only mode offered it.** It truncated whatever was at `output_path`, and it was marked read-only, so `PIHOLE_READ_ONLY=true` exposed it and `instance=all` wrote every Pi-hole's archive to one file. A backup is now always a new `.zip` file, and an existing file or symlink at the path is refused. The tool is a write tool, so read-only mode leaves it out: 48 read-only tools with one Pi-hole, 49 with several. The new `PIHOLE_BACKUP_DIR` confines every backup the server writes or imports to one directory. Present since v0.1.0.
- **The configuration tools could change settings that make Pi-hole run programs or read files.** `misc.dnsmasq_lines`, `misc.etc_dnsmasq_d`, `webserver.advancedOpts`, `webserver.serve_all`, `webserver.tls.cert`, `webserver.paths.*` and `files.*` were each the way in for a published FTL advisory, and a tool acting on text it has read, such as a queried domain or a log line, should not reach them. They are now refused, and the config tools' descriptions name them. They stay changeable in `pihole.toml`, and in the web interface for all but `misc.dnsmasq_lines`, `webserver.advancedOpts` and `webserver.paths.*`, which FTL v6.8 refuses through its API as well; the refusal says which. `pihole_config_set` still accepts one written back with its current value, so a section read and written back keeps working. A value containing a line break is refused too, since FTL before v6.6 wrote several settings into dnsmasq's configuration as they were.
- **`pihole_lists_add` accepted `file://` lists on FTL releases where one can read any file Pi-hole can read** (GHSA-667h-gpmh-7gxc, fixed in FTL v6.5). It now refuses them on those releases, and when the release cannot be read.
- **A redirect could carry the Pi-hole session, and a login's password, to another address.** The HTTP client followed redirects, and Go copies the session header to the new address even on another host, and resends a login's body on a 307 or 308. Pi-hole's API never redirects, so the client now stops and says what to set `PIHOLE_URL` to: the address it was sent to without its `/api` path, or, for a proxy's automatic switch to HTTPS, the `https://` address, adding that requests go out unencrypted until then. A redirect away from Pi-hole's API, such as to a sign-in page, is named as one.
- **The HTTP transport waited indefinitely for a request body sent slowly**, holding a connection before authentication could refuse it. Requests now have 30 seconds to arrive, and idle connections close after two minutes. Streaming responses are unaffected.
- **`type` and `kind` went into request paths unchecked**, so a value such as `deny/regex` addressed a different list from the one the tool named, and an approval prompt could show one entry while another changed. Both are now checked against the values Pi-hole defines, and the DHCP lease address and the resource template values are escaped before they reach a path.
- **A Pi-hole URL carrying credentials for a reverse proxy was printed in full** by `-check` and by configuration errors. The password is now hidden.

- **Every release up to v0.9.0 was built with a Go toolchain carrying twelve reachable standard-library advisories, all disclosed after v0.9.0 shipped.** Go published eleven of them on 8 October 2026 and the twelfth on 21 October, and scanning this module with the `go1.26.7` toolchain v0.9.0 pinned reports every one as reachable from this code: GO-2026-6599, GO-2026-6600, GO-2026-6603, GO-2026-6605, GO-2026-6607, GO-2026-6608, GO-2026-6610, GO-2026-6611, GO-2026-6612, GO-2026-6613, GO-2026-6617 and GO-2026-6809. Most are in the `net/http` server that the `http` and `sse` transports run: HTTP/1 connection desynchronisation, a memory limit bypass when parsing MIME headers, and HTTP/2 memory exhaustion, CPU exhaustion and a crash. The default stdio transport runs no server, so those matter to anyone exposing the HTTP transports. GO-2026-6809 makes `crypto/x509` distrust compromised intermediate certificates, which applies to every HTTPS connection to a Pi-hole. The toolchain is now `go1.27.3`, against which the same scan reports no vulnerabilities.
- **`golang.org/x/net` 0.58.0 to 0.62.0**, clearing the four HTTP/2 advisories above in the copy of that code `x/net` carries (GO-2026-6603, GO-2026-6611, GO-2026-6612, GO-2026-6617) and two in its HTML parser (GO-2026-6860, GO-2026-6866) that this server does not call. It arrives as an indirect dependency of the OpenTelemetry exporter.

### Added

- **Clients, domain rules and lists can be put in groups by name.** The add and update tools for each take `groups`, a comma-separated list of group names, which replaces the groups the entry is in; left out, membership is unchanged. Until now no tool could change group membership, though `pihole_clients_update` said the group tools did and the `audit_network` prompt recommended it. Names are looked up on each Pi-hole, an unknown one is refused with the groups that exist, and the client list, and the domain list at full detail, now show group names rather than IDs.
- **Warnings when a Pi-hole runs an FTL release with published security advisories.** FTL has 26, and every release before v6.8 is affected by some of them, several rated high. `-check`, `pihole_padd` and `pihole_info_version` say how many affect the release a Pi-hole runs, the worst of them, and the release that fixes them; `pihole_info_version` lists each.
- **`PIHOLE_BACKUP_DIR`** confines teleporter backups to one directory: exports are written only inside it, and imports read only from it. The server never removes anything there. Without it, the backups the server names in the system temp directory are removed after a day, as before, and the export now says so.
- **The server speaks MCP revision `2026-07-28` as well as `2025-11-25`.** A client on the newer revision sends no handshake, carries its protocol version, identity and capabilities in each request, and learns what the server offers from `server/discover`; it is now served that way, from the same binary and on every transport, alongside clients on the older revision. Read-only mode and `PIHOLE_TOOLSETS` hold for both: a hidden tool is neither listed nor callable whichever revision the request arrives on, and new tests drive both eras over the wire, including against a live Pi-hole, to keep it that way.
- **A read tool's result is capped at 512 KiB.** Nothing an ordinary call returns comes close, since a full configuration read is about 6 KiB, but a call such as `instance=all` across several large Pi-holes could produce megabytes, which a client may truncate without saying so or spend a whole context window on. A result over the cap is replaced by an error naming the tool and how to ask for less: `limit` and `offset`, `detail=minimal`, a narrower time range, or one instance. Write tools are never capped: by the time a result is measured the change has been made, and replacing the result would hide what changed, including the backup path a sync reports.

### Changed

- **The `investigate_domain` prompt checks local DNS and CNAME records**, the usual answer to why a domain resolves somewhere unexpected.
- **Instance names that cannot work are refused at startup.** `all` (which `instance=all` already means), the first segment of a resource template such as `clients`, control characters and names over 64 characters. Names are now escaped in resource URIs, so a name with a space keeps working.
- **Backups the server names itself start with `pihole-mcp-`, and only those are cleaned up after a day.** The old patterns also matched a backup someone had named, such as `pihole-backup-before-upgrade.zip`, in the temp directory.
- **`pihole_teleporter_import` backs up the current configuration before importing**, as `pihole_instance_sync` already does before changing a target, and says where the backup is, so an import can be rolled back. `snapshot=false` skips it. `mode=plan` lists what the archive holds and what an import would replace, without importing anything. Where the archive's own configuration keeps the gravity database somewhere else, the plan follows it, as Pi-hole does, and says so when it cannot read that setting.
- **Every change is now tested against Pi-hole FTL v6.8 as well as v6.7.** The integration tests and the end-to-end suite ran against Pi-holes pinned at FTL v6.7 (`pihole/pihole:2026.07.2`), and the Dependabot job meant to propose newer Pi-hole images had failed every week since 28 September, the first run after a newer image existed, so nothing exercised FTL v6.7.1 or v6.8. CI now runs both suites against a pair of Pi-holes on FTL v6.8 (`2026.10.1`) and another on FTL v6.7, and a change must pass on both. The development Pi-holes started by `just dev-up` move to `2026.10.1`.
- **For clients on MCP revision `2026-07-28`, the HTTP rate limit is the per-address ceiling alone.** That revision removes the `Mcp-Session-Id` header, so such a client has no session bucket and is charged only to its address's ceiling, four times `PIHOLE_RATE_LIMIT`, shared with any other such client behind the same address. Clients on earlier revisions are limited exactly as before. The README now says so.
- **`pihole_dns_set_blocking` is no longer marked idempotent.** Repeating a call with a timer restarts the countdown, so a client that replayed one after an unclear outcome could leave blocking off for longer than asked. The description now says so.
- **`pihole_teleporter_import` refuses a file larger than 50 MiB before reading it.** That is FTL's own limit for an upload. The previous 512 MiB allowance let a file Pi-hole was always going to reject be read into memory and sent first. A real export is a few MB.

### Fixed

- **With `PIHOLE_TOOLSETS` set, the server instructions and prompts named tools the deployment did not have.** A deployment narrowed to the DNS toolset was told in every conversation to start with `pihole_padd`, and offered nine prompts whose every step named a missing tool. Instructions now keep only the sentences whose tools are selected. A prompt is offered when the tools it cannot do without are, and ends by naming any step to skip because its tool is not selected. Present since v0.9.0.
- **The `weekly_trends` prompt ignored `weeks_back` and left the dates to be worked out.** Its steps always compared with last week, and the timestamps for each period were left to the reader, so a wrong guess compared the wrong weeks unnoticed. It now gives both periods as timestamps, for the week `weeks_back` asks for. Present since v0.2.0.
- **Every Homebrew install and upgrade printed a deprecation warning and asked the user to report it.** Homebrew has deprecated the cask `postflight` block in favour of declarative `postflight_steps`, and the cask published with each release still used the old form, so `brew install` and `brew upgrade` printed `Calling postflight is deprecated` followed by a request to report the problem to the tap. The cask now uses `postflight_steps`. The step it runs is unchanged: on macOS it removes the quarantine attribute from the unnotarised binary so Gatekeeper lets it start. Takes effect from the cask published with the next release. ([#83](https://github.com/hexamatic/pihole-mcp/pull/83))
- **`just setup` failed on a fresh clone with `lefthook: command not found`.** The justfile builds `PATH` from `mise bin-paths` when `just` starts, which lists only tools already installed, so on a first run nothing that the recipe's own `mise install` had just installed was on the path for the rest of it, and a system Go could be used in place of the pinned one. The steps after `mise install` now run through `mise exec`. Affects contributors setting up a development environment, not the released server. ([#84](https://github.com/hexamatic/pihole-mcp/pull/84))
- **A failed backup was reported as saved, and `pihole_instance_sync` could keep one as its rollback point and then change the target.** `pihole_teleporter_export` copied whatever Pi-hole sent into the file without looking at the HTTP status, so an expired session, a refusal or a reverse proxy's login page was saved and reported as "Backup saved", a file of a few dozen bytes holding an error message. `pihole_instance_sync` takes the same export of the target before it changes anything, kept that file as its rollback point and went on to apply the sync. The status is now checked, an expired session is renewed and the request sent once more, and the reply must begin with a zip header before anything is written. A sync whose backup fails now changes nothing and says so, naming `snapshot=false` as the way to proceed without one. Present since v0.1.0 for exports and since v0.5.0 for sync.
- **`pihole_teleporter_import` reported "Import complete" without saying what Pi-hole had imported, including when it had imported nothing.** FTL lists the imported files and tables under `files`, and the tool read `processed`, the key FTL's own API documentation names, so the list under the heading was always empty. The reply now lists every file and table Pi-hole reports, and an import from which Pi-hole reports importing nothing is an error. Present since v0.1.0.
- **`pihole_action_gravity_update` reported failure for any rebuild that took longer than 30 seconds, and success for one that failed.** The request timeout covered the whole streamed rebuild, so on a Pi-hole with several large lists the call was cut off and reported as failed while Pi-hole carried on and finished. A rebuild that did fail was reported as complete: FTL v6.8 ends the stream with a `Gravity failed` line, which the tool never looked for, and earlier versions send the failure after the stream has closed. The rebuild now has no fixed time limit, only a five-minute limit on silence. A failed run is an error, and lists that could not be downloaded are listed ahead of the full output. A stream that ends early says the rebuild may still be running rather than inviting another, and FTL v6.8's refusal to start a second rebuild is explained. The tool is no longer marked idempotent, so a client does not replay it after an unclear outcome. Present since v0.1.0.
- **A change that made Pi-hole restart was reported before the restart happened, so the next request could be applied and then lose its reply.** FTL restarts itself to apply some settings (upstream servers, CNAME records, the cache size and other resolver options) and after every backup import, but only after it has answered the request that caused it. The tool reported success at once, and a request sent in the next couple of seconds could be applied by FTL just before it exited and come back as a dropped connection; retrying it then failed with "already present". `pihole_config_set`, `pihole_config_add_value`, `pihole_config_remove_value`, `pihole_local_cname_add`, `pihole_local_cname_delete`, `pihole_teleporter_import`, `pihole_action_restart_dns` and `pihole_instance_sync` now wait until Pi-hole is answering again before they reply. They wait only when FTL's own flags for the setting say it restarts, so changes that never restart anything, such as local DNS host records, are not slowed down. A change request whose reply is lost, or that the client cancels after it was sent, is now reported as possibly applied, with advice to check before trying again. This was the cause of an intermittent failure in the FTL v6.8 test run.
- **`pihole_instance_sync` restarted the target Pi-hole once for every CNAME record it copied.** Each record was written with Pi-hole's default of restarting to apply it, so a sync of ten records restarted FTL ten times, each one interrupting DNS for the whole network and racing the sync's next write. A sync now makes all its CNAME changes in one write, which Pi-hole applies or refuses as a whole, restarts FTL once, waits for it to come back, and reports that it did. A sync that is cancelled during that write, or whose write loses its reply, still restarts FTL, so the records it saved take effect, and one whose changes are already in place, such as a second sync planned alongside the first, writes nothing.
- **A pruning `pihole_instance_sync` that pointed an alias somewhere new removed the alias from the target.** The sync added the new CNAME record before deleting the old one, and Pi-hole refuses a second record for an alias it already has, so the add failed and the delete then removed the only record left. The new record and the removal of the old one now go in the same write. Present since v0.5.0.
- **`pihole_config_set` reported "Config updated" for settings Pi-hole ignored, and answered every change with the entire configuration.** FTL skips any key it does not recognise and still answers 200, so a misspelt key looked like a successful change. The tool now reads the settings before writing and refuses a request holding a key Pi-hole does not recognise, naming the key, before any of it is written. A key written in dotted form, such as `{"dns.blocking.active": true}`, was skipped by Pi-hole the same way; it is now expanded into the nested form Pi-hole reads. Keys are matched ignoring case, as Pi-hole matches them. Its reply lists what changed, from what to what, and what was already set, in place of the full configuration. A change that ends every session, such as a new admin password, says so and reminds the caller to update `PIHOLE_PASSWORD`. Present since v0.1.0.
- **`pihole_action_restart_dns` reported "DNS restarted" before the restart had begun.** Pi-hole answers first and restarts a moment later. The tool now waits until Pi-hole is answering again, and reports an error if it has not come back within 30 seconds.
- **The update tools created an entry when the one they named did not exist.** `pihole_domains_update`, `pihole_lists_update`, `pihole_groups_update` and `pihole_clients_update` send a PUT, which FTL treats as create-or-update, so an update of a misspelt rule added a new rule and reported it as updated. Each now reads the entry first and stops without changing anything when it is not there. An exact domain is matched ignoring case, as Pi-hole stores it in lower case, and a client named in another case, such as a MAC address typed in lower case, is found under its stored spelling. Present since v0.1.0.
- **Two updates to the same entry at the same time could undo each other.** FTL replaces a rule's comment and enabled state together, so an update reads the entry to keep the field it was not given. Two concurrent updates, such as disabling a rule while editing its comment, could both read before either wrote, leaving the rule enabled again while both calls reported success. Updates to the same entry through this server, including those `pihole_instance_sync` makes, now run one at a time. A change made elsewhere at the same moment, such as in the web interface, can still race one; FTL has no conditional write that would prevent it.
- **Deleting a local DNS hostname deleted every other name stored on the same record.** FTL allows several names on one host record (`10.0.0.5 nas.home backup.home`), which is how records arrive from a Pi-hole v5 `custom.list`, and it deletes a record only as a whole. `pihole_local_dns_delete` now writes the setting back with that record reduced to its other names, in one request that Pi-hole applies or refuses as a whole, and `pihole_local_cname_delete` does the same for a record carrying several aliases. Changes to the local DNS settings through this server, whether by these tools, `pihole_config_set` or a sync, run one at a time for each Pi-hole, so two changes to the same record cannot undo each other. An IPv6 record stored in a longer spelling, such as `fd00:0::1`, is now matched as well. Present since v0.9.0.
- **`pihole_domains_add` reported "Domain added" when some of the rules had been refused.** FTL adds what it can and lists the rest, typically rules already on the list, in the same successful reply. The failures were in the text, but nothing set them apart. The reply now leads with the count, such as "Added 1 of 2 rules", names each refused rule with Pi-hole's reason, and returns the same as structured output. Present since v0.1.0.
- **The batch delete tools said "Batch delete completed" without knowing what had been deleted.** FTL reports success when it deleted at least one of the items and does not say which. The reply now says exactly that.
- **`pihole_auth_sessions` never marked the server's own session, and `pihole_auth_revoke_session` would revoke it despite its description saying it could not.** The marker was read from `this`, a field FTL does not send; FTL sends `current_session`. It is now read correctly, and revoking the server's own session is refused, as the description always said. Present since v0.2.0.
- **A pruning `pihole_instance_sync` could delete every entry in a category on the target.** If the source had none, or a reply from either Pi-hole lacked the list it should carry, the sync read the category as empty, and pruning deleted everything on the target to match. A reply without its list is now an error, and a prune that would empty a category is refused with an explanation. Present since v0.5.0.
- **`pihole_instance_sync` could apply values its plan never showed.** The confirm token covered which entries a plan touched but not what it wrote to them, so a setting changed on the source after planning was applied under the old token. The token now covers the values, and the plan shows each update's settings before and after. Present since v0.5.0.
- **`pihole_instance_sync` reported `in_sync: false` after a sync that applied every step, and a sync in which every step failed dropped its per-step results.** The flag kept its value from before the apply, and the failure was returned as text alone. Present since v0.5.0.
- **With an application password, every configuration change failed with a message that did not say why.** Pi-hole lets an application password read settings but refuses to change them, and from FTL v6.8 to export a backup, unless `webserver.api.app_sudo` is on. The README recommends application passwords, and the server's own guidance pointed at `pihole_config_properties`, which cannot explain a refusal of every write. A refusal of this kind now names the setting, where to turn it on, and the admin password as the alternative.
- **`pihole_info_system` reported 0% CPU, a load of zero, 0% disk use and a stopped DNS resolver on every Pi-hole, and never named the host.** It read field names FTL does not send, and the host details from the wrong level of the reply. Memory was printed as bytes when FTL counts kilobytes, so a Pi-hole with 4 GB in use showed about 4 MB. The tool now reports FTL's CPU, load, memory and swap figures, FTL's own CPU and memory use, and the CPU temperature, and no longer claims disk usage or resolver state, which FTL does not provide. Its structured result drops `disk_percent` and `dns_running`, which were always zero and false, and gives memory in KiB. Present since v0.1.0.
- **`pihole_info_sensors` showed each hardware monitor's name with a reading of 0.0 and no unit.** FTL groups temperature readings under each monitor and gives one unit for all of them; the tool read the monitors as if they were readings. It now lists every reading under its monitor, with its high and critical limits, in the unit Pi-hole is set to show. Present since v0.1.0.
- **The three log tools showed the oldest 50 lines and skipped the rest.** FTL returns up to the last 512 lines of each log, oldest first. The tools showed the first 50 and reported the cursor past the last line, so the newest lines, usually the reason to look, were never shown, and polling from that cursor skipped the others for good. They now show the newest lines, each with its time, and its date when not today, and say how many were left out. A new `lines` parameter shows up to all 512, and `pihole_logs_ftl` takes `level` to show only warnings or errors. Present since v0.1.0.
- **Response times were read as milliseconds when Pi-hole reports them in seconds.** `pihole_queries_search` at full detail printed a 95 ms reply as `0.1ms`, and `pihole_stats_upstreams` printed an average over one second as, for example, `1.2ms`. Both now convert from seconds, and their CSV columns hold bare millisecond figures. `pihole_stats_upstreams` also shows the uncertainty of each average, which its description promised. `pihole_stats_database_upstreams` no longer shows a response time: FTL fills that field with zero in its long-term figures, so the column reported every server as instant. Present since v0.1.0.
- **The client history tools failed, or reported no clients without saying why, when Pi-hole's privacy level hides clients.** At `misc.privacylevel` 2 or above FTL keeps no per-client data. FTL v6.7 then sends the client list as an empty array, which the tools could not read, so they failed with a JSON error; FTL v6.8 sends an empty object, which read as a network with no clients. Both now say the history is empty because of the privacy level. Present since v0.1.0.
- **`pihole_history_database_clients` reported every client with 0 queries against FTL v6.7.** That version names the clients in a range without a count for each, and keys its per-slot figures by database row. The tool now lists the clients without inventing a count and gives the total across all of them. Present since v0.3.0.
- **`pihole_history_clients` with `count=0` returned FTL's default number of clients rather than all of them.** The tool left the limit out of the request, which applies FTL's default; it now sends `N=0`, which FTL reads as every client. Present since v0.1.0.
- **`pihole_domains_list` ignored `kind` when no `type` was given, so `kind=regex` listed every rule.** Pi-hole's path puts the kind after the type, and the tool dropped a kind it could not place. It now filters by kind itself. Present since v0.1.0.
- **`pihole_network_info` reported "No network info available" when Pi-hole had refused both of its requests.** It discarded both errors. It now fails with the error, and names the half that failed when only one did. Present since v0.1.0.
- **The local DNS list tools' CSV output was malformed for CNAME records.** Each record went out raw under one `record` column, so a CNAME record's commas split it into columns that matched no header. The CSV now has `IP` and `Hostnames` columns for host records, and `Aliases`, `Target` and `TTL` for CNAME records. Present since v0.9.0.
- **`pihole_dns_set_blocking` could switch blocking off for the whole network when asked to turn it on.** A timer switches blocking to the opposite of the requested state when it expires. From FTL v6.8 that holds even when the requested state is already in effect, so enabling blocking with a timer while it was on turned it off when the timer ran out; FTL v6.7 left it on. The tool now refuses that call and explains why, and its description says what a timer does.
- **`pihole_action_flush_logs` promised to delete the last 24 hours of queries, and before FTL v6.8 deletes every stored query.** FTL v6.0 to v6.7 delete everything in the long-term database up to the moment of the call. The description now says so. Present since v0.1.0.
- **`pihole_info_ftl` printed FTL's uptime a thousand times too long, and never showed the dnsmasq counters it was meant for.** FTL reports its uptime in milliseconds and the tool printed it as seconds. At full detail it now lists dnsmasq's DNS and DHCP counters, which the server instructions point to this tool for. Present since v0.2.0.
- **A wrong password was reported as `authentication failed: HTTP 401`.** FTL refuses a login with its reason (`password incorrect`) in a different shape from its other errors, and the reason was dropped. It is now kept. Present since v0.6.0.
- **Each Pi-hole's own `status` and `summary` resources answered as the default ones.** In multi-instance mode, reading `pihole://<instance>/status` returned contents labelled `pihole://status`, so a client filing them by URI put every instance's figures under the default's. Each now carries the URI that was read and names its instance in the heading. Present since v0.6.0.

### Dependencies

- Go toolchain go1.26.7 to go1.27.3 (see Security above)
- `github.com/mark3labs/mcp-go` 0.58.0 to 1.5.0, which adds MCP revision `2026-07-28` (see Added above)
- OpenTelemetry (`go.opentelemetry.io/otel`, its SDK and the OTLP HTTP exporter) 1.46.0 to 1.47.0, `golang.org/x/time` 0.15.0 to 0.16.0, `golang.org/x/sys` 0.47.0 to 0.49.0, `golang.org/x/text` 0.41.0 to 0.43.0
- `golang:1.27-alpine` builder image for the root `Dockerfile`, and `gcr.io/distroless/static-debian13` base image digest `f2ea270` to `4488103`
- Development tooling: golangci-lint 2.12 to 2.15, which is the first line with Go 1.27 support, and GoReleaser 2.18.1 to 2.19.0

### Installation

**MCP Registry.** Add by name in any client that supports registry install:
```
io.github.hexamatic/pihole-mcp
```

**Homebrew (macOS and Linux):**
```
brew install hexamatic/tap/pihole-mcp
```

**Scoop (Windows):**
```
scoop bucket add hexamatic https://github.com/hexamatic/scoop-bucket
scoop install pihole-mcp
```

**Go install:**
```
go install github.com/hexamatic/pihole-mcp/cmd/pihole-mcp@v0.10.0
```

**Docker (multi-arch):**
```
docker pull ghcr.io/hexamatic/pihole-mcp:0.10.0
```

**Binary download:** grab the archive, `.deb` or `.rpm` for your platform from the release assets. Every archive is checksummed and cosign-signed, and ships with an SPDX SBOM and SLSA build provenance, as do the container images. [SECURITY.md](https://github.com/hexamatic/pihole-mcp/blob/main/SECURITY.md#verifying-release-artefacts) has the command to verify each.

### Requirements

- Pi-hole v6.2 or later with the REST API enabled, verified against FTL v6.8 and v6.7.
  - Two tools need more: `pihole_config_properties` requires v6.6.1 and `pihole_action_flush_network` requires v6.3.
  - Every FTL release before v6.8 is affected by published security advisories, and the server says which.
- An admin password or [application password](https://docs.pi-hole.net/api/auth/). An application password can change settings and, on FTL v6.8, export backups, only with `webserver.api.app_sudo` turned on.
- macOS 13 Ventura or later for the macOS binaries.
- Docker, if installing through the MCP Registry listing, which points at the container image.

### Configuration

One new environment variable, optional. An existing configuration needs no changes unless an instance carries one of the reserved names listed under **Upgrading from v0.9.0**.

| Variable | What it does |
|---|---|
| `PIHOLE_BACKUP_DIR` | An existing directory to keep teleporter backups in. Exports are written only inside it, imports read only from it, and the server never removes anything there. Unset, backups go to the system temp directory, where the server removes its own after a day. |

## [v0.9.0] - 2026-09-11

### Highlights

Upgrade from any earlier release. Every binary and container image from v0.6.0 to v0.8.1 was built with a Go toolchain carrying six reachable standard-library advisories, which the vulnerability scan missed because it was checking a different Go release; the HTTP and SSE transports accepted any request that reached them; and `pihole_config_get` handed the admin password's hash to the model. All three are fixed, along with more than thirty other defects, most of them tools that reported success while changing something else or nothing, or returned a count where they promised data. This release also lets you decide what the model can touch: `PIHOLE_READ_ONLY=true` exposes only the tools that change nothing, and `PIHOLE_TOOLSETS` narrows the server to the families you name, both enforced on every call rather than only hidden from the listing. Six new tools manage local DNS and CNAME records, bringing the total to 84, or 82 with a single Pi-hole. And the release itself is sturdier: signing and SBOM generation now run on pull requests before they run on a tag, and container images carry build provenance.

### Security

- **The published binaries were built with a Go toolchain carrying six reachable standard-library advisories.** `go.mod` pinned `toolchain go1.26.5`, and because `actions/setup-go` resolves the toolchain line rather than the `go` line, that pin is what compiled every downloadable artefact and container image. Scanning the module with that toolchain selected reports GO-2026-5026, GO-2026-5972, GO-2026-6089, GO-2026-6090, GO-2026-6091 and GO-2026-6218 as reachable from this code, all of them fixed upstream in go1.26.6. The pin has been raised to `go1.26.7`, against which the same scan reports no vulnerabilities. Present since v0.6.0 (12 July 2026) and shipped in every release from v0.6.0 through v0.8.1.
- **The govulncheck merge gate was scanning a different Go release from the one being shipped, and reported clean throughout.** `golang/govulncheck-action` declares a `go-version-input` with a hard default of `stable` and forwards it to `actions/setup-go` unconditionally. `setup-go` returns on the first non-empty `go-version`, so that default silently outranked the `go-version-file: go.mod` this workflow was passing, and the job analysed whatever Go release was newest at the time instead of the pinned toolchain. The advisories above were therefore invisible to the only check that existed to catch them. The input is now pinned to an explicit empty string so the file wins and the gate follows `go.mod`.
- **The HTTP and SSE transports accepted every request that reached them.** Neither had any authentication. The README presented Origin and Host validation as the security model, but that is DNS-rebinding protection for browsers: both headers are chosen by the caller, so any client that is not a browser sets them to whatever the allowlist accepts and is through. Anyone who could reach the port could disable blocking, rewrite blocklists and read the query history. An optional shared bearer token is now available through `PIHOLE_HTTP_AUTH_TOKEN`, or `PIHOLE_HTTP_AUTH_TOKEN_FILE` to keep it out of `ps`; requests without it are refused with 401 before the rate limiter or any tool runs, the token is compared in constant time, and rejected requests are charged to a failed-authentication budget kept separate from the request limit, so the token cannot be guessed at line rate and a flood of wrong tokens cannot lock out a client at the same address that holds it. Binding an address that is not loopback with no token now logs an error at startup and starts anyway, so a reverse proxy holding the authentication stays a valid deployment. The README section that implied otherwise has been rewritten. Present since v0.4.0 (23 May 2026), when the transports were first hardened.
- **The rate limiter could be switched off by any caller willing to vary one header.** Buckets were keyed on `Mcp-Session-Id` first, which is a header the client writes with no server-side proof, so a caller sending a fresh identifier on every request got a fresh full bucket every time and was never throttled. The same key was also unbounded, so those requests grew the bucket map for as long as they kept arriving. The fallback for requests carrying no session id was no better: it keyed on `RemoteAddr`, which includes the ephemeral port and therefore identifies a connection rather than a client. Requests are now charged first to a ceiling per client address, with the session as a secondary bucket beneath it, and the number of session buckets one address may create is capped. `PIHOLE_RATE_LIMIT` remains the per-session rate; one address may send four times it. Behind a reverse proxy, name the proxy networks in the new `PIHOLE_TRUSTED_PROXIES` and `X-Forwarded-For` is used to tell clients apart; nothing is trusted by default, because that header is client-supplied too. This also matters for what comes next: MCP revision `2026-07-28` removes `Mcp-Session-Id` from the transport altogether, and under the old keying every request would have fallen to the per-connection fallback and the limiter would have stopped limiting silently. Present since v0.4.0 (23 May 2026).
- **The container images shipped without build provenance, so there was no way to establish how a pulled image was built.** The release attested the downloadable archives but not the images, because `actions/attest-build-provenance` identifies an image by digest rather than by path and the digest was not being read out of goreleaser's artefact manifest. Both images are now attested and the attestation is pushed to the registry alongside the image, so `gh attestation verify oci://ghcr.io/hexamatic/pihole-mcp:X.Y.Z --repo hexamatic/pihole-mcp` resolves it with no download. This is a different guarantee from the cosign signature the images already carried, and worth running as well as rather than instead of it: the signature proves who signed the image, the attestation is a signed statement of how it was built. Absent since images were first published.
- **`mcp-publisher` and `gitleaks` were downloaded into CI and executed without their contents being checked.** Both were version-pinned, which fixes which release is fetched but says nothing about whether the bytes in that release are still the ones upstream built, and a GitHub release is mutable. The `mcp-publisher` download is the more serious of the two because that job holds an OIDC token granting the `io.github.hexamatic/*` registry namespace. It is now verified with `cosign verify-blob` against the Sigstore bundle the registry publishes, pinned to the exact workflow identity and tag that produced it. `gitleaks` is verified against a SHA-256 digest committed to this repository rather than the checksums file in its own release, which an attacker able to replace the tarball could replace as well. Present since each download was introduced, in v0.7.0 and v0.8.0 respectively.
- **Releases now carry a `pihole-mcp_X.Y.Z_SHA256SUMS.intoto.jsonl` asset.** This is the same build provenance already published to GitHub's attestation store, uploaded a second time under a name OpenSSF Scorecard's Signed-Releases probe recognises, since it suffix-matches that extension and nothing else. It is score mechanics rather than added assurance: the provenance that actually verifies is still the one `gh attestation verify` resolves, and nothing about the release is more trustworthy for the file existing.
- **`pihole_config_get` handed the admin password's hash to the model, and `pihole_config_set` handed it back after every write.** Pi-hole's configuration API masks the password and the TOTP secret but returns `webserver.api.pwhash` in full, and it answers a configuration write with the entire configuration, which `pihole_config_set` echoed. None of the configuration tools filtered it, so any request touching the `webserver` section, and every successful configuration write, passed the hash to whatever model the client was using. It is a memory-hard BALLOON-SHA256 hash rather than the password, but a weak password can be guessed against it offline. The configuration tools now withhold `webserver.api.pwhash` and `webserver.api.app_pwhash` from everything they return and say what they left out. They also refuse to write either, because Pi-hole accepts a write to both and whatever is written replaces the credential outright; to change the password, set `webserver.api.password` and Pi-hole hashes it. The hashes are omitted rather than masked, so a section read and written back unchanged leaves the stored hash alone. SECURITY.md has a new Data Handling section covering this alongside everything else the server returns about the people and devices on a network, and how to withhold each category with `PIHOLE_TOOLSETS`. Present in `pihole_config_get` since v0.1.0, and in `pihole_config_set`'s reply since v0.8.1, the first release in which its writes succeeded.

### Added

- **Read-only mode, so a Pi-hole can be inspected without granting the ability to change it.** The server has always offered its whole surface, and 33 of the 82 tools write, 27 of them destructively: someone who only wanted to ask questions about their Pi-hole had to hand over `pihole_teleporter_import`, four batch deletes and `pihole_action_flush_logs` to do it. Setting `PIHOLE_READ_ONLY=true` exposes only the 49 tools that cannot change anything. Write tools are absent from `tools/list` and rejected if called anyway, so a client working from a cached listing, or a model producing a tool name from memory, cannot reach one either. The instructions the server sends are rewritten to match, rather than continuing to recommend tools that are no longer there.
- **`PIHOLE_TOOLSETS` selects which families of tools exist.** Eighteen published names, listed with their contents in [docs/TOOLS.md](docs/TOOLS.md#toolsets), so `PIHOLE_TOOLSETS=dashboard,domains,lists` offers the 12 tools blocklist curation needs and nothing else. This is worth doing on its own: `tools/list` is a cost paid in every conversation, and that selection is roughly a fifth of the full payload. Unset, or the explicit `all`, keeps every tool, so an existing deployment needs no action. Read-only and toolsets intersect, and read-only always wins. An unknown name fails at startup with every valid name in the message, and `pihole-mcp -check` now reports what the scoping resolved to and how many tools survived it.
- **Six tools for local DNS and CNAME records**, the last thing this server could not do that a Pi-hole owner regularly wants. `pihole_local_dns_list`, `_add` and `_delete` manage the A and AAAA records in `dns.hosts`, and the matching `pihole_local_cname_*` trio manage `dns.cnameRecords`. Callers pass an IP address and a hostname, or an alias and a target, rather than assembling the space-separated and comma-separated strings Pi-hole stores; the record type follows from the address family. Deleting reads the current records and removes the exact stored entry rather than a reconstruction of it, so a host record carrying several names for one address is matched rather than missed. Doing this through `pihole_config_add_value` was possible before but required knowing the encoding, and the space in a host record is precisely the value the old path handling corrupted.
- **A `-check` flag that tells you whether the server can actually reach your Pi-hole.** It loads the configuration, contacts every configured instance once, and prints PASS or FAIL per instance with the resolved URL and the Pi-hole and FTL versions it found, exiting non-zero if any fails. Almost every report of an MCP server "not working" is a configuration or reachability problem, and the client that launched the server usually discards its output, so a wrong URL or password looks identical to a server that never started. The README now points at it from the installation section and from every client setup block.
- **Connection failures now come with the fix rather than the raw Go error.** An untrusted HTTPS certificate, a refused connection, a hostname that does not resolve and a URL missing its scheme each reached the caller as text such as `dial tcp 192.168.1.2:80: connect: connection refused`. The README documents what to do about all four, but the model calling the tool never reads the README, so its only option was to retry. Each now carries the same guidance the README gives, and `-check` reports it too so the two cannot drift apart.
- **The server now advertises its display name, description, website and icons over the protocol.** A client had only the bare package name `pihole-mcp` and its version to show a user, so the server appeared in client interfaces without a readable name or a logo. All four fields are sourced from the same values as the MCP Registry manifest, with a test asserting the two agree, so the listing someone installs from and the running server can no longer describe different things. The icon set now leads with PNG, since the specification tells clients to prefer PNG or JPEG and warns that an SVG may carry executable content.
- **Every tool now carries its display title in the field current clients read.** The titles have always been there, but only as an annotation, which is where the field lived before the 2025-11-25 revision moved it onto the tool itself. A client written against the current specification read the empty field and fell back to the raw name, so a tool picker showed `pihole_stats_summary` where it could have shown "Query Statistics". Both fields are now set.
- **A binary installed with `go install` reports its real version instead of `dev`.** The version is injected at build time by the release pipeline, so anyone installing straight from the module path got a binary that identified itself as `dev` in `-version` and in every handshake, which is exactly the group least able to say which build a bug report is about. The module version recorded in the build info is now used whenever the build flag is absent.
- **`pihole_queries_search` can now reach the long-term database.** A new `disk` parameter forwards Pi-hole's own flag, so a search over a historical range reads the on-disk query database rather than FTL's short in-memory window.
- **The four history tools accept `detail` and `format`.** At `detail=full` or `format=csv` they return one row per time slot instead of a summary of how many slots there were. A full day is roughly 145 rows, so it is opt-in rather than the default.
- **The five list tools accept `limit` and `offset`.** `pihole_domains_list`, `pihole_clients_list`, `pihole_lists_list`, `pihole_groups_list` and `pihole_dhcp_leases` can now be paged. Pi-hole returns these collections whole, and a gravity-backed denylist runs to thousands of entries, so previously the only available answer was all of them.
- **`pihole_info_database` reports how far back the stored queries reach**, both in the database as a whole and on disk. That figure decides whether a historical query search can succeed at all, so it is worth knowing before the search rather than after it comes back empty.
- **`pihole_config_set` accepts a `restart` parameter**, matching its two sibling configuration-array tools. Every write previously restarted FTL's DNS resolver immediately, so chaining several `config_set` calls to build up a configuration cost one DNS interruption per call rather than one at the end.
- **`pihole_teleporter_export` accepts an `output_path` parameter**, and its description now says plainly that the exported file persists on disk and is the caller's to move or delete. Under the documented Docker install the file was written inside a container that `--rm` deletes on exit with nothing in the tool's own output to warn of it; the README's Docker block now documents a volume mount to keep the backup on the host. A file created at `output_path` is readable by its owner only, the same as the temp-directory default, because the archive holds the admin password's hash, every DHCP lease and the long-term query database.

### Changed

- **`tools/list` is substantially smaller with more than one Pi-hole configured.** Two things were repeated into every tool. The optional `instance` parameter carried a prose description naming every configured instance, restated on all 76 tools that accept it, and the aggregate output schema was copied whole into each of the seven tools that declare one. The instance names are now an enum, which is what a client needs to offer a valid choice and a fraction of the size, and the readable enumeration lives once each in the server instructions and the `pihole://instances` resource. The aggregate schema branch is trimmed to the fields a client reads. Multi-instance mode now adds about 35% to the listing rather than about 56%.
- **The server instructions no longer claim every tool accepts `detail` and `format`.** 15 tools accept `detail` and 22 accept `format`, out of 84, and that sentence was injected into every conversation as an unqualified statement. It now says "some tools".
- **The `pihole_config_*` descriptions name `dns.hosts` and `dns.cnameRecords`** alongside `dns.upstreams`, and point at the dedicated local DNS tools as the better route to either.
- **Tool results are now validated against the output schemas they declare.** The schemas are generated from the Go types the handlers return, so a result that contradicts one is a genuine defect rather than an approximate schema, and it fails silently: the client deserialises into the declared shape and reads zero values. Such a result is now refused rather than returned. Input validation is deliberately not enabled alongside it, because the SDK currently accepts a numeric argument sent as a string, which is common from model clients, and rejecting those would break calls that work today.
- **`docs/TOOLS.md` now shows the numeric bounds each parameter declares.** The generated reference rendered enum options but not `minimum` or `maximum`, so a bound the schema enforces was visible only as prose in the description, indistinguishable from advice. Bounded parameters now read as `number (1 to 50)` beside the type.
- **`pihole_history_database` and `pihole_stats_database` now say what separates them.** Both read the long-term database over a date range, and their descriptions were close enough that the choice between them was arbitrary. One returns a time series with a bucket per slot, the other a single set of totals for the whole range, and each description now says so and points at the other.
- **`pihole_stats_recent_blocked` caps `count` at 50**, matching the other ranked statistics tools. It previously passed the value straight through.
- **Dependabot now watches the Pi-hole image pinned in the Compose files.** `docker-compose.dev.yml` and `.github/docker-compose.ci.yml` pin a `pihole/pihole` tag, but Dependabot's `docker` ecosystem reads Dockerfiles only and rejects YAML, so that pin drifted with nothing tracking it while local development and the integration job tested against a Pi-hole release nobody had chosen. A `docker-compose` ecosystem now covers both directories. Base-image updates are grouped so the distroless digest, which appears in both `Dockerfile` and `Dockerfile.goreleaser` and must match, can no longer land in one file and not the other. Action pins move from a weekly to a monthly cadence.
- **`pihole_domains_add`, `pihole_groups_add`, `pihole_clients_add`, `pihole_lists_add` and `pihole_config_add_value` no longer carry a destructive hint.** Each only ever creates a new row or appends a config value, and mcp-go's tool builder defaults `destructiveHint` to true unless a tool overrides it, so all five were flagged the same as the update and delete tools that overwrite or remove one. A client picking which write to confirm before running had no way to tell an addition from an overwrite.
- **`pihole_domains_update` and `pihole_lists_update` no longer promise a capability they do not have.** `pihole_domains_update` said it could "move" a domain between the allow and deny lists; changing `type` or `kind` creates a duplicate entry rather than moving the original, verified against a live Pi-hole. `pihole_lists_update` said it could change group assignments; it has no parameter for one. Both descriptions now say only what the tool does.

### Fixed

- **A panic in a resource handler killed the whole server.** Panic recovery was installed for the tool path only, so a panic while reading a resource escaped the message loop and took the process down with it. On stdio, which is the default transport and how nearly every user runs this, the client saw its connection drop with no error and nothing to explain it. Resource handlers are now recovered the same way tool handlers are, and answer with an internal error instead. Present since v0.1.0 (6 April 2026).
- **The advertised five second shutdown grace period was applied to nothing.** On SIGTERM the HTTP and SSE transports started a graceful shutdown in the background and then returned immediately, because the listener closes at the start of that shutdown rather than the end. The process exited around 25 milliseconds later, cutting off any client mid-message. Shutdown also never closed the transport's own sessions, and the long-lived request both MCP HTTP transports use to push messages to a client does not end on its own, so had anything waited it would have burned the entire grace period and then killed the connection anyway. Sessions are now closed first, re-swept on a ticker so one opened during the shutdown cannot hold it up, and the process waits for the drain to finish before exiting. Present since v0.4.0 (23 May 2026).
- **A `PIHOLE_URL` without a scheme started the server cleanly and failed every tool call afterwards.** `192.168.1.2` and `pihole.local` parse as valid URLs, so nothing rejected them, and the failure surfaced later as `unsupported protocol scheme ""` from deep inside the HTTP client, naming neither the variable at fault nor the fix. The URL is now checked when the configuration loads, and a scheme that is not http or https is refused with a message that names the variable and shows a correct value. Present since v0.1.0 (6 April 2026).
- **`pihole_queries_suggestions` never listed the domains or client names it advertises.** Its description leads with "known domains", and the handler printed the query types, statuses, replies, DNSSEC states, upstreams and client addresses while silently omitting the two lists a caller most needs before filtering. Pi-hole had sent both all along. Every category is now listed, and each is capped with the total named, because the domain and client lists grow with traffic and are unbounded on a busy Pi-hole. Present since v0.1.0 (6 April 2026).
- **`pihole_history_database_clients` could report clients that do not exist.** Pi-hole names the clients on this endpoint by address but keys its per-slot buckets by database row id, so reading the buckets as client identities produced entries called `1` and `2` alongside the real address. The declared clients are now authoritative, and any bucket Pi-hole did not attribute is reported as what it is rather than given a name.
- **`pihole_config_get` could not return a configuration value at the detail level callers get by default.** It counted the keys in each section and printed the counts, so a tool whose description promised the full configuration answered `**dns:** 29 settings` and no setting. Nested sections are now flattened into sorted `dns.cache.size: 10000` lines; `detail=minimal` lists the section names, and `detail=full` is still the raw JSON. Present since v0.1.0 (6 April 2026).
- **`pihole_info_metrics` never returned a metric.** Every figure FTL reports lives one or two levels down, and the renderer summarised each top-level group as `**dns:** 2 sub-keys`, so the tool could not emit a cache hit count, an eviction count or a lease statistic. Metrics are now flattened the same way. Present since v0.2.0 (2 May 2026).
- **The history tools discarded the time series they exist to return.** All four reported only how many data points there were and the totals across them, throwing away every per-slot figure Pi-hole had sent. The series is now reachable through `detail=full` or `format=csv`. Present since v0.1.0 (6 April 2026).
- **`pihole_history_clients` reported no clients on a Pi-hole that had a full day of activity.** FTL can return an empty client map while still bucketing every slot's traffic under a key in the series, and the renderer read only the map. It now derives the missing clients from the series, so the tool answers with the traffic rather than with zero. Present since v0.1.0 (6 April 2026).
- **`pihole_queries_search` silently returned nothing for any historical range.** Pi-hole reads its long-term database only when asked, and the tool never asked, so a search with `from` and `until` set beyond FTL's in-memory window came back empty with no error and no explanation, which is exactly what a Pi-hole with no traffic looks like. The new `disk` parameter reaches the database, and an empty result now says how far back the data goes and how to search further. Present since v0.1.0 (6 April 2026).
- **CSV output was not quoted, so a comment containing a comma silently added a column.** Rows were assembled by joining the fields with commas, which means a comment such as `blocked, permanently`, a quotation mark, or a newline changed the column count of that row alone with nothing in the output to signal it. Fields now go through RFC 4180 quoting, and the output parses back to the values that went in. Present since v0.1.0 (6 April 2026).
- **A negative `count` returned an empty list and reported success.** The value was passed to Pi-hole unchanged, came back with nothing, and rendered as an empty result with no error, which is indistinguishable from a Pi-hole that has no data. `count`, `length`, `limit` and `offset` are now rejected below their floor, naming the parameter and the value, and the bounds are declared on the tool schema. A count above the cap is still capped rather than refused, because asking for more than a tool will give is a request for everything, not a mistake. Present since v0.2.0 (2 May 2026).
- **Identical calls produced different output from one call to the next.** `pihole_config_get` and `pihole_history_clients` rendered straight from a Go map, whose iteration order is deliberately randomised, so the same unchanged Pi-hole answered with its sections and clients in a different order every time and a reader had no way to tell a reordering from a change. Configuration is now sorted by key and clients by query count, busiest first, with ties broken on the client address. Present since v0.1.0 (6 April 2026).
- **`detail=minimal` on `pihole_domains_list` returned as many bytes as `detail=normal`.** The text shrank to a single count while the structured content behind it still carried every entry, so on a gravity-backed list the response asking for less was megabytes either way. Minimal now sends the count with an empty entry list, which still matches the tool's declared output schema. Present since v0.2.0 (2 May 2026).
- **Editing the comment on a disabled domain, list or group silently switched it back on.** Pi-hole treats `PUT` as a full replacement of both the comment and the enabled state, so a request that named only the comment left FTL to default the rest, and its default is enabled. Pausing a blocklist and then annotating why undid the pause, the tool reported "Updated" either way, and nothing in the reply showed which. The update tools now read the entry first and send both fields, so changing one leaves the other as it was. Present since v0.1.0 (6 April 2026).
- **Changing only the enabled state of a domain, list or group erased its comment.** The same full-replacement rule in the other direction: a request carrying only `enabled` left the comment unset, and Pi-hole stored it as empty. Disabling a rule threw away the note explaining why it existed. Both fields are now always sent. Present since v0.1.0 (6 April 2026).
- **`pihole_config_add_value` and `pihole_config_remove_value` silently discarded everything after a `#` in the value.** The value was spliced into the request path unescaped, so Go read everything from the `#` onwards as a URL fragment and dropped it before the request left the process. `127.0.0.1#5335`, the standard Unbound upstream and the most common advanced Pi-hole setup there is, reached Pi-hole as `127.0.0.1`, and the `restart=false` flag was appended after the value so it was swallowed by the same fragment and never applied. Pi-hole answered 200 to the truncated request and the tool reported the full value as written. Present since v0.2.0 (2 May 2026).
- **A blocklist URL carrying a query string, a group whose name contains `#`, and a regex rule containing `+` could all be created and then never updated or removed.** Identifiers went into the request path unescaped. A `?` in a list address turned the rest of the URL into the request's own query string; a `#` in a group name truncated the path at the fragment; and a `+` in a regex rule, which Go's path escaping leaves alone because a plus is legal in a path, is read by Pi-hole as a space. Each reached a different row or none at all, while the reply still said "Updated" or "Deleted". Path segments are now percent-encoded, including the `+` case. Present since v0.1.0 (6 April 2026).
- **Looking up a single group, client or configuration section by name returned a different one, or nothing.** The same unescaped interpolation on the read side: `pihole_groups_list` with `name` set to `Kids #2` asked Pi-hole for the group `Kids `, and `pihole_clients_list` filtered on an identifier such as `eth0#lan` asked for `eth0`. The tool then reported whatever came back as the answer to the question asked. These filters are now encoded like every other path segment. Present since v0.1.0 (6 April 2026).
- **Filter values on `pihole_queries_search` and the other filtered reads were truncated, and could add parameters of their own.** Query strings were assembled by joining raw key and value pairs, so an upstream written `8.8.8.8#53` asked Pi-hole about `8.8.8.8` and took the remaining filters down with it, and a value containing `&` inserted parameters the caller never supplied. Values are now encoded, and the parameters come out in a stable order rather than a different one on every call. Present since v0.1.0 (6 April 2026).
- **Regex denylist rules containing `$` or `|` were rejected before they reached Pi-hole.** Every domain argument was validated as a DNS name, and that check refuses shell metacharacters, so an anchored suffix match such as `.*\.doubleclick\.net$` or an alternation such as `^(ads|track)\.example\.com$` could not be added at all. Validation now follows the `kind` argument: DNS-label rules for an exact entry, and a regular-expression parse for a regex entry, which also catches an unbalanced bracket before it becomes an API error. A pattern using a backreference is passed through to Pi-hole rather than parsed, because Pi-hole's regex engine supports them and Go's does not, and refusing one here would block a rule Pi-hole would have accepted. Present since v0.4.0 (23 May 2026).
- **`pihole_domains_add` rejected every bulk add.** The tool accepts comma-separated domains and validates each one, but sent them to Pi-hole as a single joined string, which Pi-hole answers with `400 Invalid domain`. The rules are now sent as an array. A regex is never split on commas, because a comma is significant inside a quantifier such as `^ads{1,3}\.example\.com`. Present since v0.1.0 (6 April 2026).
- **Updating a client without naming a comment erased the comment it already had.** A comment is the only field a client row has, and Pi-hole replaces it on every write, so calling `pihole_clients_update` to change anything else, or calling it to confirm a value, silently cleared it. The tool now reads the existing comment back and resends it when the caller did not supply one. Present since v0.1.0 (6 April 2026).
- **`pihole_config_set` still applied nothing when the payload arrived wrapped twice.** The guard added in v0.8.1 stripped one `config` envelope, so a payload someone had wrapped by hand on top of one that already carried it reduced to a single wrap and was then wrapped again on the way out. Pi-hole has no top-level `config` section, ignores what it does not recognise, and answers 200, so the write reported success and changed nothing. Every envelope is now stripped. Present since v0.8.1 (30 August 2026).
- **`pihole_clients_batch_delete` documented a payload Pi-hole rejects.** Its example gave a plain array of identifiers, which Pi-hole answers with `400 Batch delete requires an array of objects`, so anyone following the tool's own description failed every time. The three sibling batch-delete tools already documented the correct shape. `pihole_clients_update` also advertised group assignments, which it has no parameter to change; the description now says what the tool actually does.
- **`pihole_instance_sync` and `pihole_instance_diff` saw no local DNS or CNAME records at all.** Pi-hole nests a configuration section under its full path from the root, so a request for `dns.hosts` comes back wrapped rather than flat. The reconciler read the flat shape, found nothing, discarded the error, and reported both categories as already in sync no matter how far apart the two instances were. Present since multi-instance support shipped in v0.5.0 (26 June 2026).
- **`pihole_config_get_value` returned the object enclosing the value rather than the value.** The same nesting: asking for `dns.hosts` printed `{"hosts": [...]}` instead of the list itself. The reply is now unwrapped down to the element requested, and the element is echoed back in the dotted spelling the caller used rather than the slash-separated path form. Present since v0.2.0 (2 May 2026).
- **A missing required parameter on twelve domain, group, client and list write tools was silently sent to Pi-hole rather than rejected.** `type`, `kind`, `domain`, `name`, `client` and `address` were each read with `req.RequireString(key)` and the error discarded, so a caller who forgot one had it treated as an empty string and forwarded, which for the domain tools built a malformed request path. All twelve sites now report which parameter is missing before anything is sent. Present since v0.1.0 (6 April 2026).
- **`pihole_auth_revoke_session` and `pihole_network_delete_device` treated a supplied `id` of `0` as though the argument were missing.** Both read it with `req.GetFloat("id", 0)`, which cannot distinguish a caller-supplied 0 from an absent argument, and then required it to be strictly positive. Session and device IDs are FTL-assigned integers that can legitimately be 0, so neither tool could ever target it. Both now use `req.RequireInt` and reject only a negative value, matching the pattern already used by `pihole_info_dismiss_message`. Present since v0.1.0 (6 April 2026) for sessions, v0.3.0 (7 May 2026) for devices.
- **`max_devices`, `max_addresses` and `max_results` accepted a negative value and sent it straight to Pi-hole.** None of the three was validated, unlike every other capped count in the tool set. They are now routed through the same bounds-checking helper as `limit`, `offset` and `count`, and rejected with the parameter named rather than forwarded. Present since v0.1.0 (6 April 2026) for `max_results`, v0.3.0 (7 May 2026) for the network parameters.
- **`pihole_teleporter_import` opened whatever `file_path` it was given with no validation.** It is the only tool parameter passed straight to `os.Open`, and a relative path, a non-`.zip` file, a directory, or an arbitrarily large file all reached the open call and failed there, if they failed at all, with whatever error the filesystem happened to return. The path is now checked upfront: absolute, `.zip`, a regular file, and under a 512 MiB cap, before the multipart upload is even assembled. Present since v0.1.0 (6 April 2026).
- **Backup files from `pihole_teleporter_export` and `pihole_instance_sync`'s pre-sync snapshot accumulated in the system temp directory forever.** Neither tool ever cleaned up after itself, so a server left running for weeks could fill its temp filesystem with backups nobody asked to keep. Both now reap files older than 24 hours matching their own naming pattern before writing a new one.

### Dependencies

- Go toolchain go1.26.5 → go1.26.7 (see Security above).
- `google.golang.org/grpc` 1.82.1 → 1.83.2, clearing [GHSA-2v4p-qf9q-27wj](https://github.com/advisories/GHSA-2v4p-qf9q-27wj) (CVE-2026-84445), a crash in gRPC's xDS server when a request carries neither an `:authority` nor a `Host` header. The version v0.8.1 shipped was within the affected range. Not reachable in either release: this server runs no gRPC server of any kind, grpc is present only as an indirect dependency of the OpenTelemetry exporter, and the slim build does not contain it at all.
- `github.com/mark3labs/mcp-go` 0.56.0 → 0.58.0
- OpenTelemetry (`go.opentelemetry.io/otel`, its SDK and the OTLP HTTP exporter) 1.44.0 → 1.46.0, `github.com/santhosh-tekuri/jsonschema/v6` 6.0.2 → 6.0.3
- `golang.org/x/net` 0.56.0 → 0.58.0, `golang.org/x/sys` 0.46.0 → 0.47.0, `golang.org/x/text` 0.39.0 → 0.41.0
- `gcr.io/distroless/static-debian13` base image digest `9197324` → `f2ea270`
- GitHub Actions: `actions/checkout` 7.0.1, `github/codeql-action` 4.37.9, `docker/setup-buildx-action` 4.3.0, `docker/login-action` 4.6.0, `anchore/sbom-action/download-syft` 0.24.1, `actions/attest-build-provenance` 4.2.2, `ossf/scorecard-action` 2.4.4

### Installation

**MCP Registry.** Add by name in any client that supports registry install:
```
io.github.hexamatic/pihole-mcp
```

**Homebrew (macOS and Linux):**
```
brew install hexamatic/tap/pihole-mcp
```

**Scoop (Windows):**
```
scoop bucket add hexamatic https://github.com/hexamatic/scoop-bucket
scoop install pihole-mcp
```

**Go install:**
```
go install github.com/hexamatic/pihole-mcp/cmd/pihole-mcp@v0.9.0
```

**Docker (multi-arch):**
```
docker pull ghcr.io/hexamatic/pihole-mcp:0.9.0
```

**Binary download:** grab the archive, `.deb` or `.rpm` for your platform from the release assets. Every archive is checksummed and cosign-signed, and ships with an SPDX SBOM and SLSA build provenance; from this release the container images carry build provenance too. [SECURITY.md](https://github.com/hexamatic/pihole-mcp/blob/main/SECURITY.md#verifying-release-artefacts) has the command to verify each.

### Requirements

- Pi-hole v6.2 or later with the REST API enabled, verified against FTL v6.7. Two tools need more: `pihole_config_properties` requires v6.6.1 and `pihole_action_flush_network` requires v6.3. The six local DNS tools have so far been verified against v6.7 only.
- An admin password or [application password](https://docs.pi-hole.net/api/auth/)
- Docker, if installing through the MCP Registry listing, which points at the container image

### Configuration

Five new environment variables, all optional. An existing configuration needs no changes, but if you run the HTTP or SSE transport on anything other than a loopback address, set `PIHOLE_HTTP_AUTH_TOKEN`: until you do, anyone who can reach the port can use every tool.

| Variable | What it does |
|---|---|
| `PIHOLE_READ_ONLY` | `true` exposes only the tools that change nothing. Enforced on every call, not only hidden from the listing. |
| `PIHOLE_TOOLSETS` | A comma-separated selection of [toolsets](https://github.com/hexamatic/pihole-mcp/blob/main/docs/TOOLS.md#toolsets). Unset, empty or `all` keeps every tool. It intersects with read-only mode, and read-only wins. |
| `PIHOLE_HTTP_AUTH_TOKEN` | Bearer token for the HTTP and SSE transports, at least 16 characters. |
| `PIHOLE_HTTP_AUTH_TOKEN_FILE` | The same token read from a file, which keeps it out of `ps`. Set one or the other. |
| `PIHOLE_TRUSTED_PROXIES` | Addresses or CIDR ranges whose `X-Forwarded-For` the rate limiter believes. Nothing is trusted by default. |

A new `-check` flag loads the configuration, contacts every configured Pi-hole once, prints a pass or fail line for each and exits non-zero on any failure, so a first run can be diagnosed without an MCP client.

## [v0.8.1] - 2026-08-30

### Highlights

`pihole_config_set` has never applied a configuration change. From v0.1.0 through v0.8.0 the tool sent its payload as the bare `PATCH /api/config` body, and Pi-hole rejects that with `No "config" object in body data`, so every write failed on the wire. If you have been reading Pi-hole's configuration through this server but changing settings in the web UI, this is why. It is fixed, and the fix was found, diagnosed and contributed by [@st0aty](https://github.com/st0aty).

The rest of the release closes the ground around it. A payload that already carries the `config` envelope, which was the only workaround available while the bug was live, is now recognised rather than wrapped a second time. The doubled form is the dangerous one, because FTL answers 200 to keys it does not recognise and the write silently applies nothing. Input that is not a JSON object is now rejected against the documented parameter shape instead of travelling to the API to fail there. And `config_set`, previously the only configuration tool missing from the end-to-end suite, is now covered by it, which is precisely why this went unnoticed for eight releases.

### Fixed

- **`pihole_config_set` failed on every configuration write.** The handler sent the supplied object as the bare `PATCH /api/config` body, but Pi-hole requires it wrapped in a `config` key and rejects anything else with `No "config" object in body data`, so the tool has never applied a change. The payload is now wrapped before it is sent. Malformed JSON is also reported as a tool error up front rather than surfacing as an opaque API failure. Present since v0.1.0. Found and fixed by [@st0aty](https://github.com/st0aty) ([#48](https://github.com/hexamatic/pihole-mcp/pull/48)).
- **`pihole_config_set` accepts a payload that already carries the `config` envelope.** Anyone who worked around the bug above did so by passing `{"config": {...}}`, which was the one shape that reached Pi-hole intact. Wrapping that a second time produced `{"config": {"config": {...}}}`, and because FTL ignores keys it does not recognise and still answers 200, the write reported success while changing nothing. A lone `config` key is now treated as the envelope rather than a section, so both forms behave identically. Pi-hole has no top-level `config` section, so there is no ambiguity to resolve.
- **`pihole_config_set` rejects JSON that is not an object.** An array or a bare scalar previously travelled to the API and came back as `No "config" object in body data`, which described the transport rather than the mistake.

## [v0.8.0] - 2026-07-25

### Highlights

This release is about being findable and being verifiable. pihole-mcp is now listed in the **official [MCP Registry](https://registry.modelcontextprotocol.io/)** as `io.github.hexamatic/pihole-mcp` — the index MCP clients and directory aggregators read — so it can be installed by name, with every configuration variable described and the required ones flagged, rather than found by chance on GitHub. Ownership of the listing is proved cryptographically against the published container image on each release.

It is also the first release whose artefacts you can actually check. Keyless [cosign](https://docs.sigstore.dev/) signatures, SPDX SBOMs and SLSA build provenance have been wired up since v0.7.0 but never yet exercised by a tag; from v0.8.0 every checksum file, archive and container image ships with them, and [SECURITY.md](https://github.com/hexamatic/pihole-mcp/blob/main/SECURITY.md#verifying-release-artefacts) gives you the one-line command to verify each. Behind that, CodeQL now scans both the Go source and the CI workflows, container base images are pinned by digest so a rebuild cannot drift, and patch coverage has become a merge gate rather than a suggestion.

Homebrew users should notice nothing except a smoother first run: the tap now ships a cask instead of a deprecated formula, installs on macOS and Linux exactly as before, and clears the macOS quarantine attribute so the binary no longer trips Gatekeeper.

### Added

- **Listed in the official [MCP Registry](https://registry.modelcontextprotocol.io/) as `io.github.hexamatic/pihole-mcp`.** Clients that support registry install can add pihole-mcp by name and will prompt for `PIHOLE_URL` and `PIHOLE_PASSWORD`, with the optional settings (`TZ`, `PIHOLE_TLS_SKIP_VERIFY`, timeouts and retries) described alongside their defaults. The listing is published automatically on each tag and points at the `ghcr.io` image.
- **Signed, attested releases.** Release artefacts are now signed with keyless [cosign](https://docs.sigstore.dev/) (checksum file and Docker images), ship SPDX SBOMs for every archive, and carry SLSA build provenance verifiable with `gh attestation verify`. [SECURITY.md](https://github.com/hexamatic/pihole-mcp/blob/main/SECURITY.md#verifying-release-artefacts) documents every verification command. The checksum-file signature ships as a single Sigstore bundle, `pihole-mcp_0.8.0_SHA256SUMS.sigstore.json`, which carries the signature, the signing certificate and the transparency-log inclusion proof together — verify it with `cosign verify-blob --bundle` (cosign v3 or newer).
- **OpenSSF Scorecard** — a weekly supply-chain security analysis now runs against the repository, publishes its score to [scorecard.dev](https://scorecard.dev/viewer/?uri=github.com/hexamatic/pihole-mcp), and feeds the new README badge. All GitHub Actions across every workflow are now pinned by commit SHA (maintained automatically by Dependabot).

### Changed

- **Homebrew now installs a cask rather than a formula.** `brew install hexamatic/tap/pihole-mcp` is unchanged and still works on both macOS and Linux; existing installations migrate automatically on `brew upgrade`. On macOS the cask now clears the quarantine attribute during install, so the binary no longer trips Gatekeeper on first run. GoReleaser deprecated binary formulae in v2.10 — the cask is the supported form and covers both platforms.
- **README badge lineup refreshed.** The Go Report Card badge has been removed — the service was sunset on 1 July 2026 — and replaced with OpenSSF Scorecard and Go Reference (pkg.go.dev) badges. Its lint-quality role has long been covered by golangci-lint in CI.

### Security

- **Two dependency advisories resolved** — `golang.org/x/text` to v0.39.0 ([CVE-2026-56852](https://pkg.go.dev/vuln/GO-2026-5970), infinite loop on invalid input) and `golang.org/x/net` to v0.56.0 ([CVE-2026-46600](https://pkg.go.dev/vuln/GO-2026-5942), panic parsing a malformed SVCB or HTTPS DNS record). Neither was reachable from pihole-mcp's own code paths, so no released version was exploitable through this server; both are fixed regardless.
- **CodeQL static analysis** now runs on every push, every pull request, and weekly, over both the Go source and the GitHub Actions workflows. golangci-lint covers style and a good deal of correctness but is not a taint-tracking engine; CodeQL finds the dataflow issues a linter structurally cannot.
- **Container base images are pinned by digest** as well as by tag, so a rebuild cannot silently pick up a different `golang:1.26-alpine` or `distroless/static-debian13`. Dependabot maintains the digests.
- **Patch coverage is now an enforced gate** rather than advisory, and `govulncheck`, `gitleaks`, the fuzz smoke and the changelog check are required to pass before merge.

### Dependencies

- `golang.org/x/text` 0.37.0 → 0.39.0, `golang.org/x/net` 0.55.0 → 0.56.0, `golang.org/x/sys` 0.45.0 → 0.46.0 (see Security above)
- `google.golang.org/grpc` 1.81.1 → 1.82.1
- GitHub Actions: `actions/setup-go` v6 → v7, `codecov/codecov-action` v5 → v7, `actions/attest-build-provenance` v3 → v4

### Installation

**MCP Registry** — add by name in any client that supports registry install:
```
io.github.hexamatic/pihole-mcp
```

**Homebrew (macOS and Linux):**
```
brew install hexamatic/tap/pihole-mcp
```

**Go install:**
```
go install github.com/hexamatic/pihole-mcp/cmd/pihole-mcp@v0.8.0
```

**Docker (multi-arch):**
```
docker pull ghcr.io/hexamatic/pihole-mcp:0.8.0
```

**Binary download:** grab the archive for your platform from the release assets. Every archive is checksummed, cosign-signed, and ships an SPDX SBOM and SLSA provenance — see [SECURITY.md](https://github.com/hexamatic/pihole-mcp/blob/main/SECURITY.md#verifying-release-artefacts) to verify before you run it.

| Variant | Binary | Download | Docker image |
| ------- | ------ | -------- | ------------ |
| Default | 16.8 MB | 6.4 MB | 18.7 MB |
| Slim (no OpenTelemetry) | 9.6 MB | 3.8 MB | 11.5 MB |

### Requirements

- Pi-hole v6.6+ with the REST API enabled (verified against FTL v6.7)
- An admin password or [application password](https://docs.pi-hole.net/api/auth/)
- Docker, if installing via the MCP Registry listing — it points at the container image

No configuration changes in this release. See the [README](https://github.com/hexamatic/pihole-mcp#readme) for the full variable reference and client-specific setup guides.

## [v0.7.0] - 2026-07-19

### Highlights

This release makes every timestamp unambiguous. Tool output used to render times with no timezone marker, in whatever zone the server happened to be running in — which, in the published Docker image, silently meant UTC: the distroless base ships no timezone database, so even setting `TZ` on the container did nothing ([#23](https://github.com/hexamatic/pihole-mcp/discussions/23)). **Every timestamp now carries an explicit zone marker, and the IANA timezone database is embedded in the binary itself**, so `TZ=Australia/Adelaide` on the container — or on any of the native binaries, Windows included — renders query logs in your local time out of the box. Left unset, output is UTC and says so.

Alongside that: an explicit opt-in for Pi-holes serving self-signed HTTPS certificates (`PIHOLE_TLS_SKIP_VERIFY`), and a round of hardening that has been on the list since v0.4.0 — coverage reporting, fuzz testing of the input validators, full-history secret scanning with gitleaks, and a [generated tool reference](https://github.com/hexamatic/pihole-mcp/blob/main/docs/TOOLS.md) that CI keeps honest so the docs can never again drift from the code.

### Added

- **`TZ` timezone support for rendered timestamps** ([#23](https://github.com/hexamatic/pihole-mcp/discussions/23)). Set `TZ` to an IANA zone (e.g. `Australia/Adelaide`) and every timestamp in tool output renders in that zone. The IANA timezone database is embedded in the binary, so this works in the Docker image — and on Windows — with no extra packages or volume mounts. An unrecognised `TZ` logs a startup warning and falls back rather than refusing to start.
- **`PIHOLE_TLS_SKIP_VERIFY`** (default `false`) — opt-in for Pi-hole instances serving self-signed HTTPS certificates. Verification stays on by default; the README documents why a trusted certificate is the better fix.
- **Full generated tool reference** at [docs/TOOLS.md](https://github.com/hexamatic/pihole-mcp/blob/main/docs/TOOLS.md) — every tool with its parameters, produced from the registered tool definitions by `cmd/toolsdoc` and checked for drift in CI, so it cannot go stale.
- **Coverage reporting** via Codecov on every push and pull request.
- **Secret scanning** with gitleaks, both as a pre-commit hook and as a full-history CI scan.
- **Fuzz testing** for the tool-parameter validators, run continuously in CI alongside the existing table-driven tests.

### Changed

- **Every timestamp now carries an explicit zone marker** (e.g. `19 Jul 2026, 9:41 AM UTC` rather than `19 Jul 2026, 9:41 AM`). Previously the Docker image silently rendered timestamps in unlabelled UTC — ambiguous for both people and AI agents trying to convert times ([#23](https://github.com/hexamatic/pihole-mcp/discussions/23)).

## [v0.6.0] - 2026-07-12

### Highlights

This release is about the things that go wrong. Pi-hole's embedded web server drops connections under load, and until now pihole-mcp passed that straight through — a dropped connection became a failed tool call. **Requests are now retried with exponential backoff**, but deliberately not uniformly: measured against FTL v6.7, the 429 you are actually most likely to meet is `api_seats_exceeded`, and it is not a rate limit at all. Pi-hole allows only **16 concurrent API sessions by default**, every client that logs in takes one, and a seat is freed only when a session times out half an hour later. Retrying it is futile, so pihole-mcp doesn't — it tells you how to fix it, pointing you at the tools that list and revoke sessions. This is the most frequently reported Pi-hole v6 API problem and it used to surface as an opaque error.

Two bugs surfaced from running the server against a real Pi-hole rather than a mock. **`pihole_info_messages` had never shown the text of a diagnostic message** — FTL returns it under `plain`, we read a key that does not exist, and every warning rendered as a type and a timestamp with nothing between them. It hid for five releases because a healthy Pi-hole reports no messages at all, so no test ever covered a populated response. And **configuring a second Pi-hole silently stripped the output schema from every tool that had one** — the flagship multi-instance feature quietly degrading the structured-output support it should have showcased.

On security: `golang.org/x/net` was carrying **seven advisories**, and the Go toolchain a reachable one in `crypto/tls`. All are fixed here. None of it was visible, because there was no vulnerability scanning in CI and every automated dependency update had been failing its checks since the day those checks were added. Both problems are now fixed, and `govulncheck` runs on every push, every pull request, and weekly — because advisories get disclosed against code that hasn't changed.

Verified end to end against **Pi-hole FTL v6.7**.

### Added

- **`pihole_info_dismiss_message`** — dismiss an FTL diagnostic message once you have dealt with it. Previously you could see Pi-hole's warnings but not clear them, so the `daily_report` and `security_audit` prompts had to send you to the web interface. `pihole_info_messages` now prints each message's ID to pass to it.
- **Automatic retry with exponential backoff and jitter** for transient Pi-hole failures. `PIHOLE_MAX_RETRIES` (default `3`, `0` disables) and `PIHOLE_RETRY_MAX_DELAY` (default `8s`).
- **A distinct, actionable error when Pi-hole's API session pool is full**, explaining that the limit is `webserver.api.max_sessions` (default 16), that every client takes a seat, and that you can free one with `pihole_auth_sessions` and `pihole_auth_revoke_session`.
- **Per-instance resources.** With more than one Pi-hole configured, each is addressable at `pihole://<instance>/status` and `pihole://<instance>/summary`, with a `pihole://instances` index. The unprefixed URIs still read the first-declared instance.
- README sections for **Troubleshooting** (session exhaustion, auth failures, Docker networking, dropped connections) and **Resources**, which had never been documented despite being advertised.

### Changed

- Verified against **Pi-hole FTL v6.7**; the development and CI containers now run `2026.07.2`.
- The SSE transport is **documented as deprecated**, in line with the MCP specification superseding HTTP+SSE with Streamable HTTP. It still works and still receives fixes; new deployments should use `-transport http`.
- Retries are **method-aware**. A rate-limited request is safe to replay for any method, because Pi-hole rejected it before processing it. A connection that failed without a reply is only replayed for reads — when we cannot know whether Pi-hole applied a delete, a duplicated delete is worse than the error it would have papered over.
- `just refresh-fixtures` now **seeds the development Pi-hole first**. A newly created Pi-hole has no query history, so every statistics endpoint answers empty and fixtures captured from it assert nothing.
- Documented artefact sizes are now **measured rather than remembered**. The long-repeated "9 MB Docker image" was wrong — that was roughly the binary size. Default: 16.4 MB binary, 6.1 MB download, 18.2 MB image. Slim: 9.2 MB, 3.6 MB, 11.8 MB.

### Fixed

- **`pihole_info_messages` displayed no message text.** FTL returns the body under `plain`; the client decoded a `message` key the API does not send, so every diagnostic warning rendered as a bare type and timestamp. Present since the tool was introduced.
- **Configuring a second Pi-hole stripped structured output from every tool.** A multi-instance tool can return either a single-instance result or an `instance=all` aggregate, and rather than describe both, the output schema was discarded entirely — so nine tools advertised a schema on one Pi-hole and none did on two. Both shapes are now declared as a `oneOf`.
- **A 5xx during login reported itself as "authentication failed".** A server that cannot answer is not a bad password.
- `DoRaw` and `PostMultipart` bypassed the 401 re-authentication path that every other request had.
- **Automated dependency updates had been failing CI since the checks were introduced.** The changelog enforcer skipped on labels that did not exist in the repository, so no bot pull request ever carried one; and commitlint's 100-character body limit tripped on the single unwrappable line Dependabot writes to name every module in a grouped update. Ungrouped updates passed, which made the failure look intermittent rather than systematic.
- Intermittent `sending auth request: EOF` failures in CI. The end-to-end suite starts a process per tool call, each authenticating afresh, which exhausts FTL's session table faster than a flat 0.3-second retry could outlast.
- `README` claimed nine prompts while listing six. `security_audit`, `weekly_trends` and `upstream_health` shipped in v0.2.0 and had been invisible to users ever since.

### Security

- **`golang.org/x/net` 0.52.0 → 0.55.0**, fixing GO-2026-4918, GO-2026-5025, GO-2026-5026, GO-2026-5027, GO-2026-5028, GO-2026-5029 and GO-2026-5030. **`golang.org/x/sys`** likewise fixes GO-2026-5024.
- **Go toolchain pinned to 1.26.5**, fixing GO-2026-5856 — an Encrypted Client Hello privacy leak in `crypto/tls` that `govulncheck` reports as reachable from the HTTP transport and the Pi-hole client's TLS paths.
- **`govulncheck` added to CI**, on every push and pull request plus a weekly schedule. The schedule is the point: advisories are disclosed against code that has not changed, so scanning only on push leaves a quiet repository silently vulnerable.

### Dependencies

- `github.com/mark3labs/mcp-go` 0.54.1 → 0.56.0
- `go.opentelemetry.io/otel` and friends 1.43.0 → 1.44.0
- `github.com/grpc-ecosystem/grpc-gateway/v2` 2.28.0 → 2.29.0
- `actions/checkout` 6 → 7
- Go toolchain 1.26.4 → 1.26.5

## [v0.5.0] - 2026-06-26

### Highlights

This release makes pihole-mcp a first-class tool for households and homelabs that run more than one Pi-hole. **Multiple instances** can now be configured side by side (`PIHOLE_1_URL`, `PIHOLE_2_URL`, …); every tool takes an optional `instance` argument, results are labelled with their source instance, and read-only tools accept `instance=all` to query the whole fleet concurrently and return a single structured aggregate. Two new tools turn the server into a safe alternative to standalone sync utilities: **`pihole_instance_diff`** reports exactly how two Pi-holes differ (adlists, allow/deny rules, groups, clients, local DNS), and **`pihole_instance_sync`** reconciles a target towards a source as a dry-run plan you confirm before anything is written — one direction only, host-specific and secret settings never touched. A new **`pihole_padd` dashboard tool** collapses what used to be half a dozen calls — queries, blocking state, top domain/client, cache, versions, and host health — into one snapshot, making it the natural first call for any status check. Alignment with the latest MCP best practices deepens across the board: every tool now carries a human-readable **title** with consistent behaviour hints, long-running actions emit **progress notifications**, the server emits **structured log messages** (with credential redaction), and the `investigate_domain` prompt offers **argument completions** sourced from your live domain rules. Tracks the current Pi-hole release (FTL v6.6.2 / docker `2026.05.0`) and toolchain (mcp-go v0.54.1).

### Added

- **Multi-instance support** — configure several Pi-holes with `PIHOLE_1_URL`/`PIHOLE_1_PASSWORD` (optional `PIHOLE_1_NAME`), `PIHOLE_2_URL`, and so on. The single-instance `PIHOLE_URL`/`PIHOLE_PASSWORD` form is unchanged and is named `primary`. Every tool gains an optional `instance` argument (advertised on the schema only when more than one instance is configured) and labels its result with the source instance. Read-only tools also accept `instance=all`, which now queries every instance **concurrently** and returns a **structured aggregate** (`summary` counts plus a per-instance array, each entry labelled and carrying its own data or error) alongside the `### instance: <name>` text fallback; a failure on one instance no longer fails the whole call. State-changing tools reject `instance=all`. The first-declared instance is the default and backs all resources.
- **`pihole_instance_diff`** — compare configuration between two instances (groups, adlists/allowlists, allow/deny exact and regex rules, clients, local DNS A/AAAA records, and CNAME records) and report what is added, changed, or only on the target. Read-only; runs no writes. Only registered when more than one instance is configured.
- **`pihole_instance_sync`** — reconcile a target Pi-hole towards a source, one direction only. Runs as a dry-run **plan** by default and returns a `confirm_token`; re-run with `mode=apply` and that token to apply. The token is derived from the planned changes, so a configuration that drifts between planning and applying is rejected rather than silently overwritten. Adds and updates by default; deletions require `prune=true`. A teleporter backup of the target is taken before any change (disable with `snapshot=false`). Host-specific and identity/secret settings (DHCP, interface bindings, passwords, TLS, sessions, 2FA) are never synced; group-membership associations are not synced because Pi-hole group IDs are instance-local.
- **`pihole_padd`** — a single-call dashboard snapshot (queries incl. `query_frequency`, blocking state, top domain/blocked/client, recent blocked, cache counters, FTL CPU/memory, CPU temperature, component versions, and — at `detail=full` — the primary network interface and host model). Structured output schema included. Recommended as the first call for a status overview.
- **Tool titles** — all 77 tools now set a human-readable `title` annotation (e.g. "Dashboard Snapshot", "Top Domains") distinct from the programmatic name, which MCP clients can surface in their UI.
- **Progress notifications** — `pihole_action_gravity_update` streams `notifications/progress` as the gravity rebuild proceeds (when the client supplies a `progressToken`); the flush actions emit start/complete progress.
- **MCP logging** — the server now emits `notifications/message` log events for notable operations (gravity update lifecycle, DNS restart, log/network flush, configuration changes), tagged with the originating instance. Credential-bearing fields are redacted before delivery, and the SDK gates delivery by the client's configured log level.
- **Prompt argument completions** — `completion/complete` is now supported; the `investigate_domain` prompt completes its `domain` argument from the configured allow/deny rules on the default instance.
- **Structured output schemas** added to `pihole_info_system`, `pihole_stats_top_domains`, and `pihole_stats_top_clients` (structured content is emitted even when `format=csv`).
- Development tooling for multi-instance work: a second Pi-hole behind the Compose `multi` profile, plus `just dev-up-multi` / `just dev-down-multi` and a multi-instance section in the E2E suite (gated on `PIHOLE_2_URL`).
- A Docker-free, in-process Pi-hole emulator (`internal/pihole/piholefake`) that backs the unit tests for routing, aggregation, and sync, plus a `just sim` walkthrough that runs the full plan→apply→converge flow locally without containers. CI now starts a second Pi-hole and runs the multi-instance integration tests and E2E suite against both.

### Fixed

- E2E harness: a parameter-default expansion (`${2:-{}}`) appended a stray `}` to every supplied tool-argument payload, so multi-instance E2E calls sent malformed JSON. The harness now also retries transient transport failures (a dropped connection under rapid-fire load is not a tool failure) and isolates the single- and multi-instance environment forms, making the suite a reliable CI gate.

### Changed

- Server instructions now recommend `pihole_padd` as the entry point and document the Pi-hole FTL v6.6 / v6.5 configuration keys (`resolver.macNames`, `database.forceDisk`, `dns.cache.rrtype`) that are settable via `pihole_config_set`.
- Tool count is now **77** (was 74): added `pihole_padd`, `pihole_instance_diff`, and `pihole_instance_sync` (the latter two appear only in multi-instance setups).
- Behaviour annotations are now internally consistent: read-only tools are no longer also flagged destructive or open-world (mcp-go's `NewTool` defaults both to true), so MCP clients render accurate hints. A test locks this invariant in across every tool.

### Dependencies

- Bumped `github.com/mark3labs/mcp-go` v0.54.0 → v0.54.1.
- Development and CI Pi-hole image pinned to `pihole/pihole:2026.05.0` (FTL v6.6.2 / Core v6.4.2 / Web v6.5).
- CI golangci-lint pinned v2.11 → v2.12; release workflow Docker actions bumped to v4 (Node 24 runtime).

## [v0.4.0] - 2026-05-23

### Highlights

This release hardens the HTTP and SSE transports so that pihole-mcp can safely be exposed beyond stdio — a per-session token-bucket rate limiter and an Origin/Host validator now wrap every HTTP and SSE request, matching the DNS-rebinding protection that the MCP 2025-11-25 specification recommends and that the reference Go SDK has shipped since early 2026. Defaults protect loopback only, so existing setups stay safe; LAN exposure now needs an explicit `PIHOLE_ALLOWED_ORIGINS` extension. Alongside the security work, every mutating tool now validates user-supplied domains, URLs, and free-form strings before any Pi-hole API call. A new `pihole_config_properties` tool surfaces the read-only config keys introduced in Pi-hole FTL v6.6.1 (tool count 73 → 74), and a new `slim` build tag strips OpenTelemetry support to drop the binary ~45% (17 MB → 9 MB stripped) for users who don't run a tracing backend. Both default and slim builds are now shipped as first-class release artefacts — same six platforms, separate tarball and Docker tag families.

### Added

- **HTTP and SSE transport hardening** — two new middlewares wrap the `http` and `sse` handlers (stdio is unaffected):
  - **Rate limiting** — per-session token bucket keyed by `Mcp-Session-Id` (fallback to client IP), default 120 req/min with burst `max(perMinute/4, 30)`. Configure via `PIHOLE_RATE_LIMIT`; `0` disables. Throttled requests return HTTP 429 with `Retry-After: 1`.
  - **Origin and Host validation** — DNS-rebinding protection per the MCP 2025-11-25 spec recommendation. Configure via `PIHOLE_ALLOWED_ORIGINS` (comma-separated). Default `localhost,127.0.0.1,[::1]`; the literal `*` disables (documented as unsafe). Missing `Origin` is allowed for non-browser clients (LibreChat, custom Go clients). Mismatches return HTTP 403.
- **`pihole_config_properties`** — new tool that lists configuration keys locked as read-only by `pihole.toml` or environment variable, with reason and human-readable description. Useful after a `pihole_config_set` rejection to confirm whether a key is intentionally immutable. Requires Pi-hole FTL v6.6.1+; the handler surfaces a friendly fallback error against older releases. Tool count is now **74**.
- **Slim build variant** — `go build -tags slim` (or `just build-slim`) excludes OpenTelemetry support entirely. The slim Linux amd64 binary drops from ~17 MB to ~9 MB stripped (~45% smaller; ~3.5 MB compressed vs ~6 MB). Both default and slim artefacts are now published for every release: tarballs as `pihole-mcp-slim_X.Y.Z_*` and Docker images as `:X.Y.Z-slim` / `:latest-slim`.
- **Input validation** at handler entry for every mutating tool — `pihole_domains_*`, `pihole_lists_*`, `pihole_clients_*`, `pihole_groups_*`, and `pihole_config_*`. Domain names are checked for RFC 1035 compliance (length, labels, no shell metacharacters); list URLs must parse as `http`/`https`/`file` with a non-empty host or path; comments and free-form names are length-capped (1024 / 255 characters). Invalid inputs now return a friendly MCP error before any Pi-hole API call is made, instead of surfacing a raw 400 from the Pi-hole server.
- **`format=csv`** added to `pihole_stats_recent_blocked`, `pihole_stats_query_types`, `pihole_stats_upstreams`, `pihole_stats_database_upstreams`, and `pihole_dhcp_leases`. Total CSV-capable tool count is now 15, saving ~30-40% tokens on large tables.

### Changed

- The `http` and `sse` transports now run inside a `net/http.Server` constructed by `cmd/pihole-mcp/main.go` rather than mcp-go's built-in `.Start()` helper. This is what allows the middleware chain to wrap the MCP handler. Behaviourally identical for clients that respect the existing graceful-shutdown signal handling. A `ReadHeaderTimeout` of 10 seconds is now enforced (mitigates slowloris).
- `pihole_history_graph` / `_history_clients` / `_history_database` / `_history_database_clients` descriptions now lead with the data source ("in-memory" vs "database") and cross-reference each other — removes the cognitive overhead of working out which tool you want from name alone.
- `pihole_network_info` description clarified to point users to `pihole_network_routes` / `pihole_network_interfaces` for richer per-route or per-interface detail.
- `pihole_config_set` is now annotated `openWorldHint: true` — the tool can affect DNS resolution and other services system-wide, and the hint surfaces that to MCP clients that gate destructive operations.

### Fixed

- Hardened `pihole_network_devices` against invalid UTF-8 bytes in the upstream `macVendor` field (Pi-hole FTL upstream issue [#2868](https://github.com/pi-hole/FTL/issues/2868)). Go's `encoding/json` already silently replaces non-UTF-8 sequences with U+FFFD during decode, so this MCP server was unaffected — a regression-prevention test is now in place to lock that behaviour in.

### Quality

- Fixture suite expanded from 13 → 22 captured Pi-hole API responses. `scripts/refresh-fixtures.sh` now also captures the full stats family (`top_domains`, `top_clients`, `upstreams`, `query_types`, `recent_blocked`), the four `stats_database_*` endpoints, and `config_properties` (skipped on older Pi-hole versions that return an empty body for the endpoint).
- New `_RealFixture` shape-validation tests across the stats and auth surfaces. Each runs the handler against the captured response and confirms the handler doesn't crash and emits non-empty output. Hand-written value-assertion mocks remain in place for tests that pin specific numbers.

### Dependencies

- `github.com/mark3labs/mcp-go` bumped 0.47.0 → 0.54.0. Brings panic recovery to the SSE message handler, stdio worker, task goroutines, and session hook goroutines; adds a transport-agnostic `Handle` entry point; adds OpenTelemetry server-side tracing hooks; adds `WithStrictInputSchemaDefault`. No breaking changes for our usage — every `server.NewMCPServer`, `server.NewStreamableHTTPServer`, and `server.NewSSEServer` call site compiles and passes tests unchanged.
- `golang.org/x/time` v0.15.0 added as a direct dependency to back the rate-limit token bucket.

### Migration Notes

- **HTTP and SSE transports now enforce Origin and Host validation by default.** Requests are accepted only when the `Host` (and `Origin`, if present) header resolves to a host in `PIHOLE_ALLOWED_ORIGINS`. The default allowlist covers loopback (`localhost,127.0.0.1,[::1]`) only — if you're exposing pihole-mcp on a LAN or behind a reverse proxy, extend the list:
  ```sh
  export PIHOLE_ALLOWED_ORIGINS="localhost,127.0.0.1,[::1],pihole-mcp.lan"
  ```
  Set `PIHOLE_ALLOWED_ORIGINS=*` to disable the check entirely (only when behind a proxy doing its own access control). stdio is unaffected.
- **Per-session rate limiting is on by default** at 120 req/min with burst 30. If your client legitimately exceeds that during batch refreshes, raise `PIHOLE_RATE_LIMIT` (e.g. `600`) or set `PIHOLE_RATE_LIMIT=0` to disable.
- **Slim build variant is opt-in by archive or tag name** — defaults are unchanged. To pull the lean binary, grab `pihole-mcp-slim_0.4.0_*.tar.gz` from the release assets or the `ghcr.io/hexamatic/pihole-mcp:0.4.0-slim` Docker tag. `OTEL_EXPORTER_OTLP_ENDPOINT` is silently ignored in slim builds.

### Installation

**Go install:**
```
go install github.com/hexamatic/pihole-mcp/cmd/pihole-mcp@v0.4.0
```
For the slim variant (no OpenTelemetry): `go install -tags slim github.com/hexamatic/pihole-mcp/cmd/pihole-mcp@v0.4.0`

**Docker (multi-arch):**
```
docker pull ghcr.io/hexamatic/pihole-mcp:0.4.0           # default (includes OpenTelemetry)
docker pull ghcr.io/hexamatic/pihole-mcp:0.4.0-slim      # slim (~45% smaller, no OTel)
```

**Binary download:** grab the archive for your platform from the release assets — `pihole-mcp_0.4.0_{os}_{arch}.tar.gz` for the default build, `pihole-mcp-slim_0.4.0_{os}_{arch}.tar.gz` for the slim build.

### Requirements

- Pi-hole v6.6+ with the REST API enabled (v6.6.1+ for `pihole_config_properties`)
- An admin password or [application password](https://docs.pi-hole.net/api/auth/)

### Configuration

| Variable                      | Required | Default                       | Description                                                                |
| ----------------------------- | -------- | ----------------------------- | -------------------------------------------------------------------------- |
| `PIHOLE_URL`                  | Yes      | —                             | Pi-hole base URL                                                           |
| `PIHOLE_PASSWORD`             | Yes      | —                             | Admin or application password                                              |
| `PIHOLE_REQUEST_TIMEOUT`      | No       | `30s`                         | HTTP request timeout                                                       |
| `PIHOLE_RATE_LIMIT`           | No       | `120`                         | Per-session requests/min cap on HTTP/SSE transports; `0` disables          |
| `PIHOLE_ALLOWED_ORIGINS`      | No       | `localhost,127.0.0.1,[::1]`   | Origin/Host allowlist for HTTP/SSE transports; `*` disables (unsafe)       |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | No       | —                             | OpenTelemetry endpoint (enables tracing; ignored in slim builds)           |

See the [README](https://github.com/hexamatic/pihole-mcp#readme) for client-specific setup guides (Claude Desktop, Cursor, Windsurf, VS Code, Cline) and the [Security section](https://github.com/hexamatic/pihole-mcp#security-http-and-sse-transports) for the transport hardening details.

## [v0.3.0] - 2026-05-07

### Highlights

Five new tools complete the network-management and long-term-history surfaces, raising tool coverage to 73. A fixture-based test infrastructure was introduced and immediately surfaced three Pi-hole API shape bugs that had been silently masking incorrect data — all now corrected. Conventional Commits and `CHANGELOG.md` updates are now enforced both locally and in CI, and releases publish straight to GitHub Releases without a manual draft step.

### Added

- **`pihole_history_database`** — query the long-term FTL database for total query counts grouped by interval. `from`/`until` parameters scope the window and default to the last 7 days when omitted.
- **`pihole_history_database_clients`** — per-client breakdown of long-term query history over the same windowed interval.
- **`pihole_network_routes`** — list every routing-table entry observed by FTL with family, scope, and source attribution.
- **`pihole_network_interfaces`** — list network interfaces with link state, speed, addresses, and per-interface byte counters.
- **`pihole_network_delete_device`** — remove a stale device record from the FTL network table.
- Fixture-based testing harness under `testdata/fixtures/` (13 captured Pi-hole responses) plus a `loadFixture(t, name)` helper in `internal/tools/fixtures_test.go`. Fixture refresh is automated via `scripts/refresh-fixtures.sh` and the `just refresh-fixtures` recipe.
- `RELEASING.md` runbook documenting the tag-driven release procedure.

### Changed

- `pihole_history_graph` and `pihole_history_clients` now operate exclusively on in-memory FTL data. The overloaded `from`/`until` parameters that previously routed those tools through the long-term database have been removed — that path now lives in the dedicated `pihole_history_database*` tools above.
- `internal/pihole/types.go` — `DatabaseInfo`, `NetworkInterface`, and `NetworkInterfaceStats` were updated to match the actual Pi-hole v6 wire format observed in fixtures (see Fixed below).

### Fixed

- **`/api/info/database`** — the response is flat at the top level, not wrapped in a `database` key. The previous shape silently returned all-zeros for SQLite version, file size, and timestamp fields. `DatabaseInfo` is now flat and the affected handler renders correct values.
- **`info_database.earliest_timestamp`** — Pi-hole emits `float64` (sub-second precision), not `int64`. Type updated; previous decode path discarded fractional seconds and could fail on values that exceeded the int range.
- **`/api/network/interfaces[].speed`** — nullable for loopback and tunnel interfaces. Now `*int`; previous non-pointer field caused JSON decode errors against real Pi-hole instances.
- **`/api/network/interfaces[].addresses[].prefixlen`** — corrected from `prefix` to `prefixlen` to match the Pi-hole field name.
- **`/api/network/interfaces[].stats.rx_bytes` / `tx_bytes`** — wire format is `{unit, value}` envelopes, not raw integers. Type updated and `format.Bytes()` rendering applies.

### Release Pipeline

- `.goreleaser.yaml` now sets `release.draft: false` and `release.mode: keep-existing`. Tags publish straight to GitHub Releases with no manual draft step, and re-runs do not overwrite already-published bodies.
- Conventional Commits are enforced locally via a lefthook `commit-msg` hook (zero deps, pure shell regex) and on PRs via `wagoid/commitlint-github-action`.
- `CHANGELOG.md` updates are enforced on PRs via `dangoslen/changelog-enforcer`. The `Skip-Changelog` label exists for legitimately internal-only PRs (refactors, tests, CI, dev tooling, no-op dependency bumps).
- `scripts/release-notes.sh` extracts each release body from this file and feeds it to goreleaser via `--release-notes=NOTES.md`, replacing the auto-generated changelog block.
- `scripts/changelog-draft.sh` scaffolds the next `[Unreleased]` section from `git log` when prepping a release.

### Migration Notes

- **`pihole_history_graph` and `pihole_history_clients`** no longer accept `from` / `until` parameters. Long-term database queries that previously routed through these tools are now served by the dedicated `pihole_history_database` and `pihole_history_database_clients` tools, both of which default to a 7-day window when `from` / `until` are omitted.

### Installation

**Go install:**
```
go install github.com/hexamatic/pihole-mcp/cmd/pihole-mcp@v0.3.0
```

**Docker (multi-arch):**
```
docker pull ghcr.io/hexamatic/pihole-mcp:0.3.0
```

**Binary download:** grab the archive for your platform from the release assets.

### Requirements

- Pi-hole v6.6+ with the REST API enabled
- An admin password or [application password](https://docs.pi-hole.net/api/auth/)

### Configuration

| Variable                  | Required | Default | Description                       |
| ------------------------- | -------- | ------- | --------------------------------- |
| `PIHOLE_URL`              | Yes      | —       | Pi-hole base URL                  |
| `PIHOLE_PASSWORD`         | Yes      | —       | Admin or application password     |
| `PIHOLE_REQUEST_TIMEOUT`  | No       | `30s`   | HTTP request timeout              |

See the [README](https://github.com/hexamatic/pihole-mcp#readme) for client-specific setup guides (Claude Desktop, Cursor, Windsurf, VS Code, Cline) and the [OpenTelemetry section](https://github.com/hexamatic/pihole-mcp#opentelemetry) for opt-in tracing configuration.

## [v0.2.0] - 2026-05-02

### Highlights

The repository moved from `lloydmcl/pihole-mcp` to `hexamatic/pihole-mcp` — existing GitHub URLs redirect, stars, watchers, issues, and forks remain in place; new container images publish to `ghcr.io/hexamatic/pihole-mcp`. This release also lands the v0.2.0 feature set: twelve new tools (68 total, ~95% Pi-hole v6 REST API coverage), three new MCP prompts (nine total), structured output schemas on key tools per the MCP 2025-11-25 specification, and sixteen new unit-test files raising coverage across all 17 tool categories.

### Added

- **Long-term database statistics** — four new tools surface historical analysis over the FTL database with mandatory `from`/`until` windows:
  - `pihole_stats_database_top_domains`
  - `pihole_stats_database_top_clients`
  - `pihole_stats_database_upstreams`
  - `pihole_stats_database_query_types`
- **Granular configuration** — three new tools support dotted-path access into Pi-hole's hierarchical config and deferred FTL restart for batch operations:
  - `pihole_config_get_value`
  - `pihole_config_add_value`
  - `pihole_config_remove_value`
- **System info** — three new tools expose FTL engine internals, live DNS/DHCP metrics, and hardware temperature sensors (`pihole_info_ftl`, `pihole_info_metrics`, `pihole_info_sensors`).
- **Session management** — two new tools for security auditing: `pihole_auth_sessions` (list active sessions) and `pihole_auth_revoke_session` (terminate a session by ID).
- **MCP prompts** — three new prompts:
  - `security_audit` — reviews active sessions, authentication configuration, and diagnostic messages for unauthorised access patterns.
  - `weekly_trends` — week-over-week DNS statistics comparison via the new long-term database tools.
  - `upstream_health` — DNS resolver performance, cache efficiency, and DNSSEC validation analysis.
- **Structured output schemas** — `pihole_dns_get_blocking`, `pihole_stats_summary`, and `pihole_domains_list` now return structured output per MCP 2025-11-25, allowing downstream agents to parse results programmatically without LLM interpretation of formatted text.

### Changed

- **Repository transferred** from `lloydmcl/pihole-mcp` to `hexamatic/pihole-mcp`. Existing GitHub URLs redirect; the Go module path, container image references, badge URLs, and goreleaser configuration are rewritten to the new namespace across `README.md`, `CONTRIBUTING.md`, `SECURITY.md`, the issue templates, and every Go source file.
- **Container images** now publish to `ghcr.io/hexamatic/pihole-mcp` (multi-arch: linux/amd64, linux/arm64).
- **Project branding** — replaced the Pi-hole Vortex logo with custom branding to avoid trademark conflicts.
- **Shared helpers** extracted across tool handlers (`toolError`, `getCountCapped`) centralise error formatting and count clamping that were previously duplicated.

### Fixed

- **`justfile` PATH composition** — `mise bin-paths` emits one path per line; the previous concatenation truncated `PATH` at the first entry, leaving `goreleaser` and other mise-managed tools unreachable from `just release-dry`. Now collapses newlines into the colon separator before prepending.

### Quality

- Sixteen new unit-test files raise tool-handler coverage across all 17 tool categories, including error paths and parameter validation.
- The E2E suite is extended to cover the twelve new tools and a config add/remove round-trip against a live Pi-hole.

### Migration Notes

- **Container image path** — pull from `ghcr.io/hexamatic/pihole-mcp:0.2.0` (or `:latest`). The previous `ghcr.io/lloydmcl/pihole-mcp` path is no longer published; existing images at the old path remain accessible but receive no updates.
- **Go module path** — `go install github.com/hexamatic/pihole-mcp/cmd/pihole-mcp@v0.2.0`. Existing imports of `github.com/lloydmcl/pihole-mcp` should be updated; the GitHub redirect handles the source pull, but Go's module proxy may cache under the new path.

### Installation

**Go install:**
```
go install github.com/hexamatic/pihole-mcp/cmd/pihole-mcp@v0.2.0
```

**Docker (multi-arch):**
```
docker pull ghcr.io/hexamatic/pihole-mcp:0.2.0
```

**Binary download:** grab the archive for your platform from the release assets.

### Requirements

- Pi-hole v6.6+ with the REST API enabled
- An admin password or [application password](https://docs.pi-hole.net/api/auth/)

### Configuration

| Variable                  | Required | Default | Description                       |
| ------------------------- | -------- | ------- | --------------------------------- |
| `PIHOLE_URL`              | Yes      | —       | Pi-hole base URL                  |
| `PIHOLE_PASSWORD`         | Yes      | —       | Admin or application password     |
| `PIHOLE_REQUEST_TIMEOUT`  | No       | `30s`   | HTTP request timeout              |

See the [README](https://github.com/hexamatic/pihole-mcp#readme) for client-specific setup guides (Claude Desktop, Cursor, Windsurf, VS Code, Cline) and the [OpenTelemetry section](https://github.com/hexamatic/pihole-mcp#opentelemetry) for opt-in tracing configuration.

## [v0.1.0] - 2026-04-06

### Highlights

A production-grade MCP server for Pi-hole v6, providing complete API coverage through 55 tools, 6 prompts, and 5 resources — all in a single Go binary.

### Added

- **55 tools** across 16 categories: DNS blocking, statistics, queries, domains, groups, clients, lists, config, actions, network, DHCP, logs, and more.
- **6 MCP prompts** for guided workflows: DNS diagnosis, domain investigation, blocked domain review, network audit, blocklist optimisation, and daily reporting.
- **5 MCP resources** for quick status checks (`pihole://status`, `pihole://summary`, plus three URI templates for client/domain/list detail).
- **Response controls** — `detail` (`minimal`/`normal`/`full`) and `format` (`text`/`csv`) parameters on applicable tools, letting callers trade verbosity for token economy.
- **Session lifecycle management** — lazy login on first call, automatic re-authentication on 401 with compare-and-swap to avoid thundering herd, and session cleanup on shutdown to prevent FTL session-slot exhaustion.
- **Optional OpenTelemetry tracing** — opt-in via `OTEL_EXPORTER_OTLP_ENDPOINT` for end-to-end observability.
- **Transports** — stdio (default), HTTP (Streamable HTTP), and SSE.

### Installation

**Go install:**
```
go install github.com/hexamatic/pihole-mcp/cmd/pihole-mcp@v0.1.0
```

**Docker (multi-arch):**
```
docker pull ghcr.io/hexamatic/pihole-mcp:0.1.0
```

> **Note:** v0.1.0 was released under `lloydmcl/pihole-mcp` and `ghcr.io/lloydmcl/pihole-mcp`. Both URLs still resolve via GitHub redirects; the `hexamatic` paths above point at the same artefacts going forward. See v0.2.0 migration notes.

**Binary download:** grab the archive for your platform from the release assets.

### Requirements

- Pi-hole v6.6+ with the REST API enabled
- An admin password or [application password](https://docs.pi-hole.net/api/auth/)

### Configuration

| Variable                  | Required | Default | Description                       |
| ------------------------- | -------- | ------- | --------------------------------- |
| `PIHOLE_URL`              | Yes      | —       | Pi-hole base URL                  |
| `PIHOLE_PASSWORD`         | Yes      | —       | Admin or application password     |
| `PIHOLE_REQUEST_TIMEOUT`  | No       | `30s`   | HTTP request timeout              |

See the [README](https://github.com/hexamatic/pihole-mcp#readme) for client-specific setup guides (Claude Desktop, Cursor, Windsurf, VS Code, Cline).

[Unreleased]: https://github.com/hexamatic/pihole-mcp/compare/v0.12.0...HEAD
[v0.12.0]: https://github.com/hexamatic/pihole-mcp/compare/v0.11.0...v0.12.0
[v0.11.0]: https://github.com/hexamatic/pihole-mcp/compare/v0.10.1...v0.11.0
[v0.10.1]: https://github.com/hexamatic/pihole-mcp/compare/v0.10.0...v0.10.1
[v0.10.0]: https://github.com/hexamatic/pihole-mcp/compare/v0.9.0...v0.10.0
[v0.9.0]: https://github.com/hexamatic/pihole-mcp/compare/v0.8.1...v0.9.0
[v0.8.1]: https://github.com/hexamatic/pihole-mcp/compare/v0.8.0...v0.8.1
[v0.8.0]: https://github.com/hexamatic/pihole-mcp/compare/v0.7.0...v0.8.0
[v0.7.0]: https://github.com/hexamatic/pihole-mcp/compare/v0.6.0...v0.7.0
[v0.6.0]: https://github.com/hexamatic/pihole-mcp/compare/v0.5.0...v0.6.0
[v0.5.0]: https://github.com/hexamatic/pihole-mcp/compare/v0.4.0...v0.5.0
[v0.4.0]: https://github.com/hexamatic/pihole-mcp/compare/v0.3.0...v0.4.0
[v0.3.0]: https://github.com/hexamatic/pihole-mcp/compare/v0.2.0...v0.3.0
[v0.2.0]: https://github.com/hexamatic/pihole-mcp/compare/v0.1.0...v0.2.0
[v0.1.0]: https://github.com/hexamatic/pihole-mcp/releases/tag/v0.1.0
