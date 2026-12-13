#!/usr/bin/env bash
# End-to-end test script for pihole-mcp.
# Sends tool calls sequentially (one at a time) to avoid overwhelming Pi-hole.
# Usage: PIHOLE_URL=http://localhost:8081 PIHOLE_PASSWORD=test ./scripts/e2e-test.sh
#
# Read cases assert only that the call succeeded. Write cases must not: FTL
# answers 200 for a body it silently ignored, so a write that applied nothing
# looks identical to one that worked. Every write below is therefore followed by
# a read that asserts the new value, via call_tool_expect.
set -euo pipefail

BINARY="${1:-./bin/pihole-mcp}"
PASS=0
FAIL=0
ERRORS=()

# is_transient reports whether a result is a transport-level failure (a dropped
# connection, an unparseable response, or an empty result) rather than a genuine
# tool outcome. Spawning one short-lived process per call hammers the local
# Pi-hole's API socket, so the occasional connection reset is expected under
# load and is retried rather than reported as a tool failure.
#
# A write that was sent but got no reply is the exception. The server reports
# it as "may already have made this change", and resending it can only fail
# with "already present" or delete something twice, which hides what happened.
# That outcome is reported as it stands. It used to be resent, which is how an
# FTL restart racing the next write surfaced in CI as a duplicate-item error.
# A gravity run whose stream broke off says it "may still be running", and is
# reported as it stands for the same reason: a second run would collide with it.
is_transient() {
    case "$1" in
        *"may already have made this change"*|*"may still be running"*)
            return 1 ;;
        ""|*"read tcp"*|*"connection refused"*|*"sending auth request"*|*"i/o timeout"*|*"connection reset"*|*"Parse error"*|*"EOF"*)
            return 0 ;;
        *) return 1 ;;
    esac
}

# The pressure this suite puts on FTL's session table does not clear in
# milliseconds, so retry with exponential backoff rather than a flat 0.3s.
# Six attempts spans 12.6s of sleep in the worst case, which is long enough for
# FTL to reclaim a seat; the previous 3 x 0.3s budget was not, and produced
# intermittent "sending auth request: EOF" failures in CI.
MAX_ATTEMPTS=6

backoff() {
    # backoff <attempt> — 0.2s, 0.4s, 0.8s, 1.6s, 3.2s, 6.4s
    sleep "$(awk "BEGIN{printf \"%.2f\", 0.2 * (2 ^ ($1 - 1))}")"
}

# run_tool <mode> <name> <args>
# Spawns one server, completes the initialize handshake, makes one tools/call,
# and leaves the outcome in RESULT_IS_ERROR ("True"/"False") and RESULT_TEXT.
# <mode> selects which credentials the child sees: "single" for PIHOLE_URL,
# "multi" for the PIHOLE_1_*/PIHOLE_2_* pair.
#
# The conversation itself is driven by scripts/e2e-call.py, which keeps stdin
# open until the tools/call response arrives. Piping both requests in and
# closing stdin at once, as this used to, races the server: from mcp-go 1.1.0
# end of input cancels requests still in flight.
#
# Every assertion helper goes through this one copy on purpose. The retry policy
# is subtle enough (transient classification, six attempts, exponential backoff)
# that a second copy would drift, and the copy that drifted would be the one
# quietly swallowing failures.
RESULT_IS_ERROR=""
RESULT_TEXT=""
E2E_CALL="$(cd "$(dirname "$0")" && pwd)/e2e-call.py"

run_tool() {
    local mode="$1"
    local name="$2"
    local args="$3"

    local result attempt=0
    while :; do
        if [ "$mode" = "multi" ]; then
            result=$(env -u PIHOLE_URL -u PIHOLE_PASSWORD \
                    PIHOLE_1_URL="${PIHOLE_1_URL}" PIHOLE_1_PASSWORD="${PIHOLE_1_PASSWORD}" PIHOLE_2_URL="${PIHOLE_2_URL}" PIHOLE_2_PASSWORD="${PIHOLE_2_PASSWORD}" \
                    python3 "$E2E_CALL" "$BINARY" "$name" "$args" 2>/dev/null)
        else
            result=$(env -u PIHOLE_1_URL -u PIHOLE_1_PASSWORD -u PIHOLE_2_URL -u PIHOLE_2_PASSWORD \
                    PIHOLE_URL="${PIHOLE_URL}" PIHOLE_PASSWORD="${PIHOLE_PASSWORD}" \
                    python3 "$E2E_CALL" "$BINARY" "$name" "$args" 2>/dev/null)
        fi
        if is_transient "$result" && [ "$attempt" -lt "$MAX_ATTEMPTS" ]; then
            attempt=$((attempt+1)); backoff "$attempt"; continue
        fi
        break
    done

    RESULT_IS_ERROR=$(printf '%s' "$result" | python3 -c "$PARSE_RESULT" flag 2>/dev/null)
    RESULT_TEXT=$(printf '%s' "$result" | python3 -c "$PARSE_RESULT" text 2>/dev/null)
    # If python itself failed, nothing above was decided: count it as an error.
    [ "$RESULT_IS_ERROR" = "True" ] || [ "$RESULT_IS_ERROR" = "False" ] || RESULT_IS_ERROR="True"
}

# PARSE_RESULT turns one JSON-RPC response into an outcome. Its argument picks
# what it prints: "flag" prints True or False for whether the call failed,
# "text" prints the text to assert on.
#
# Anything that is not a clean success counts as a failure, because each of
# these used to be scored as a pass:
#   - no response at all, once the retries are spent
#   - output that is not JSON
#   - a JSON-RPC error (an unknown tool, a tool hidden by read-only mode, bad
#     params), which carries no result
#   - a response with the right id but neither result nor error
#   - a multi-instance aggregate in which some instances failed: the server
#     leaves isError false when at least one instance succeeded and records the
#     failures in structuredContent.summary.failed
PARSE_RESULT='
import json, sys
mode = sys.argv[1]
raw = sys.stdin.read().strip()
failed, text = False, ""
try:
    d = json.loads(raw) if raw else None
except ValueError:
    d = None
if not raw:
    failed, text = True, "no response from the server"
elif not isinstance(d, dict):
    failed, text = True, "unparseable response: " + raw[:200]
elif "error" in d:
    e = d.get("error") or {}
    failed, text = True, str(e.get("message", "JSON-RPC error"))
elif not isinstance(d.get("result"), dict):
    failed, text = True, "response has neither result nor error: " + raw[:200]
else:
    r = d["result"]
    failed = bool(r.get("isError", False))
    text = "\n".join(c.get("text", "") for c in r.get("content", []) if isinstance(c, dict))
    sc = r.get("structuredContent")
    summary = sc.get("summary") if isinstance(sc, dict) else None
    if isinstance(summary, dict) and summary.get("failed", 0) > 0:
        failed = True
        text = "%s of %s instances failed\n%s" % (summary.get("failed"), summary.get("total"), text)
print(failed if mode == "flag" else text)
'

record_pass() {
    echo "  PASS: $1"
    PASS=$((PASS+1))
}

# record_fail <label> [detail]
# The detail is the first line of whatever came back. Without it a red line in
# CI tells you nothing you can act on. Omit it where there is nothing useful to
# quote.
record_fail() {
    local label="$1"
    local detail="${2:-}"
    echo "  FAIL: $label"
    FAIL=$((FAIL+1))
    if [ -n "$detail" ]; then
        detail=${detail%%$'\n'*}
        echo "        ${detail:0:120}"
        ERRORS+=("$label: ${detail:0:100}")
    else
        ERRORS+=("$label")
    fi
}

# call_tool <name> [args] [label] [expect_error]
# A non-empty 4th argument inverts the check: the call is expected to fail.
call_tool() {
    local name="$1"
    local args="${2:-}"
    [ -z "$args" ] && args='{}'
    local label="${3:-$name}"
    local expect_error="${4:-}"

    run_tool "single" "$name" "$args"

    local failed="$RESULT_IS_ERROR"
    if [ -n "$expect_error" ]; then
        # Invert: the call was supposed to fail, so success is the failure.
        [ "$RESULT_IS_ERROR" = "True" ] && failed="False" || failed="True"
    fi

    if [ "$failed" = "True" ]; then
        record_fail "$label" "$RESULT_TEXT"
    else
        record_pass "$label"
    fi
}

# call_tool_expect <name> <args> <label> <substring>
# Runs the tool exactly as call_tool does, then FAILS unless <substring> appears
# in the returned text.
#
# This is the difference between proving a write landed and proving only that
# the server answered. The config_set double-wrap no-op shipped past a fully
# green suite because every case here asked "did it error?" and none asked "did
# anything change?". Use this for the read-back after every write.
call_tool_expect() {
    local name="$1"
    local args="${2:-}"
    [ -z "$args" ] && args='{}'
    local label="${3:-$name}"
    local want="$4"

    run_tool "single" "$name" "$args"

    if [ "$RESULT_IS_ERROR" = "True" ]; then
        record_fail "$label" "$RESULT_TEXT"
        return 0
    fi

    case "$RESULT_TEXT" in
        *"$want"*) record_pass "$label" ;;
        *) record_fail "$label" "expected \"$want\" in: $RESULT_TEXT" ;;
    esac
}

# call_tool_expect_absent <name> <args> <label> <substring>
# The mirror of call_tool_expect: FAILS if <substring> is still there. A delete
# that deleted nothing returns the same 200 as one that worked, so the only
# honest check after a removal is that the value has stopped coming back.
call_tool_expect_absent() {
    local name="$1"
    local args="${2:-}"
    [ -z "$args" ] && args='{}'
    local label="${3:-$name}"
    local unwanted="$4"

    run_tool "single" "$name" "$args"

    if [ "$RESULT_IS_ERROR" = "True" ]; then
        record_fail "$label" "$RESULT_TEXT"
        return 0
    fi

    case "$RESULT_TEXT" in
        *"$unwanted"*) record_fail "$label" "expected \"$unwanted\" to be gone, found: $RESULT_TEXT" ;;
        *) record_pass "$label" ;;
    esac
}

# call_tool_expect_error <name> <args> <label> <substring>
# The call must FAIL, and its error text must contain <substring>. call_tool's
# expect_error only proves something went wrong; a rejected parameter has to say
# which parameter, or the caller cannot fix it.
call_tool_expect_error() {
    local name="$1"
    local args="${2:-}"
    [ -z "$args" ] && args='{}'
    local label="${3:-$name}"
    local want="$4"

    run_tool "single" "$name" "$args"

    if [ "$RESULT_IS_ERROR" != "True" ]; then
        record_fail "$label" "expected an error, got: $RESULT_TEXT"
        return 0
    fi

    case "$RESULT_TEXT" in
        *"$want"*) record_pass "$label" ;;
        *) record_fail "$label" "expected \"$want\" in error: $RESULT_TEXT" ;;
    esac
}

# call_multi runs a tool against a multi-instance server (PIHOLE_1_*, PIHOLE_2_*).
# A non-empty 4th argument inverts the result check (the call is expected to fail).
call_multi() {
    local name="$1"
    local args="${2:-}"
    [ -z "$args" ] && args='{}'
    local label="${3:-$name}"
    local expect_error="${4:-}"

    run_tool "multi" "$name" "$args"

    local ok="True"
    if [ -n "$expect_error" ]; then
        [ "$RESULT_IS_ERROR" = "True" ] && ok="True" || ok="False"
    else
        [ "$RESULT_IS_ERROR" = "True" ] && ok="False" || ok="True"
    fi

    if [ "$ok" = "True" ]; then
        record_pass "$label"
    else
        record_fail "$label" "$RESULT_TEXT"
    fi
}

echo "=== pihole-mcp E2E Test Suite ==="
echo "Binary: $BINARY"
echo "Pi-hole: ${PIHOLE_URL}"
echo ""

echo "--- Dashboard ---"
call_tool "pihole_padd"
call_tool "pihole_padd" '{"detail":"minimal"}' "padd (minimal)"
call_tool "pihole_padd" '{"detail":"full"}' "padd (full)"

echo ""
echo "--- DNS Control ---"
call_tool "pihole_dns_get_blocking"
# The timer is 10s rather than 3s because the verify below now reads the value
# back instead of merely running: the window has to outlive a process spawn plus
# a possible transient retry, or the case fails on timing rather than on
# behaviour. FTL would revert on its own, but the explicit re-enable afterwards
# means the rest of the suite does not run against a half-disabled instance.
call_tool "pihole_dns_set_blocking" '{"blocking":false,"timer":10}' "dns_set_blocking (disable 10s)"
sleep 1
# dns.go:58 emits fmt.Sprintf("**Blocking:** %s", status.Blocking), where
# status.Blocking is FTL's own state string ("enabled"/"disabled").
call_tool_expect "pihole_dns_get_blocking" '{}' "dns_get_blocking (verify disabled)" "**Blocking:** disabled"
call_tool "pihole_dns_set_blocking" '{"blocking":true}' "dns_set_blocking (re-enable)"
call_tool_expect "pihole_dns_get_blocking" '{}' "dns_get_blocking (verify re-enabled)" "**Blocking:** enabled"
# FTL takes a negative timer as no timer at all, so this used to switch
# blocking off for good. It must be refused before anything is sent, which the
# read-back proves: blocking is still on.
call_tool "pihole_dns_set_blocking" '{"blocking":false,"timer":-60}' "dns_set_blocking (negative timer, should fail)" expect_error
call_tool_expect "pihole_dns_get_blocking" '{}' "dns_get_blocking (still enabled after the refused timer)" "**Blocking:** enabled"

echo ""
echo "--- Statistics ---"
call_tool "pihole_stats_summary"
call_tool "pihole_stats_summary" '{"detail":"minimal"}' "stats_summary (minimal)"
call_tool "pihole_stats_summary" '{"detail":"full"}' "stats_summary (full)"
call_tool "pihole_stats_top_domains" '{"count":3}'
call_tool "pihole_stats_top_domains" '{"count":3,"format":"csv"}' "stats_top_domains (csv)"
call_tool "pihole_stats_top_clients" '{"count":3}'
call_tool "pihole_stats_upstreams"
call_tool "pihole_stats_query_types"
call_tool "pihole_stats_recent_blocked" '{"count":3}'
call_tool "pihole_stats_database"
call_tool "pihole_stats_database" '{"from":1712300000,"until":1712400000}' "stats_database (with range)"
call_tool "pihole_stats_database_top_domains" '{"from":1712300000,"until":1712400000,"count":3}'
call_tool "pihole_stats_database_top_clients" '{"from":1712300000,"until":1712400000,"count":3}'
call_tool "pihole_stats_database_upstreams" '{"from":1712300000,"until":1712400000}'
call_tool "pihole_stats_database_query_types" '{"from":1712300000,"until":1712400000}'

echo ""
echo "--- System Info ---"
call_tool "pihole_info_system"
call_tool "pihole_info_system" '{"detail":"minimal"}' "info_system (minimal)"
call_tool "pihole_info_version"
call_tool "pihole_info_database"
call_tool "pihole_info_messages"
# A healthy Pi-hole carries no diagnostic messages, so there is nothing to
# dismiss for real here; dismissing an ID that cannot exist still exercises the
# route, the auth path and the error surfacing, and must fail cleanly rather
# than report success.
call_tool "pihole_info_dismiss_message" '{"id":999999}' "info_dismiss_message (unknown id, should fail)" expect_error
# A fractional id used to be truncated and dismiss a different message.
call_tool "pihole_info_dismiss_message" '{"id":1.5}' "info_dismiss_message (fractional id, should fail)" expect_error
call_tool "pihole_info_client"
call_tool "pihole_info_ftl"
call_tool "pihole_info_metrics"
# Every metric FTL reports is nested, so the old rendering counted sub-keys and
# returned no metric. A cache number has to reach the caller.
call_tool_expect "pihole_info_metrics" '{}' "info_metrics (returns a cache number)" "dns.cache."
call_tool_expect "pihole_info_metrics" '{"detail":"minimal"}' "info_metrics (minimal names groups)" "Metric groups:"
call_tool "pihole_info_sensors"

echo ""
echo "--- Query Log ---"
call_tool "pihole_queries_search" '{"length":3}'
call_tool "pihole_queries_search" '{"length":3,"detail":"minimal"}' "queries_search (minimal)"
call_tool "pihole_queries_search" '{"length":3,"format":"csv"}' "queries_search (csv)"
# An upstream is routinely written host#port. Spliced into the query string raw,
# the '#' ended the request at the fragment: FTL was asked about 8.8.8.8 and the
# length parameter never arrived at all. Nothing in the reply says which
# question was answered, so this asserts only that the call succeeds; the wire
# itself is pinned by TestQueriesSearch_EscapesFilterValues.
call_tool "pihole_queries_search" '{"upstream":"8.8.8.8#53","length":3}' "queries_search (host#port upstream filter)"
call_tool "pihole_queries_search" '{"length":3,"disk":true}' "queries_search (long-term database)"
# A range before the database starts used to return a bare zero, which reads
# exactly like a Pi-hole with no traffic.
call_tool_expect "pihole_queries_search" '{"from":100000,"until":200000}' "queries_search (empty range explains itself)" "No queries matched"
call_tool_expect_error "pihole_queries_search" '{"length":-5}' "queries_search (negative length names the parameter)" "'length'"
call_tool "pihole_queries_suggestions"
# The description leads with "known domains", and the handler used to list
# every category except domains and client names.
call_tool_expect "pihole_queries_suggestions" '{}' "queries_suggestions (lists domains)" "**Domains:**"
call_tool_expect "pihole_queries_suggestions" '{}' "queries_suggestions (lists client names)" "**Client names:**"
call_tool_expect_error "pihole_stats_top_domains" '{"count":-5}' "stats_top_domains (count=-5 names the parameter)" "'count'"

echo ""
echo "--- History ---"
call_tool "pihole_history_graph"
# The graph tools exist to return a time series and used to report only how
# many slots there were.
call_tool_expect "pihole_history_graph" '{"format":"csv"}' "history_graph (per-slot rows)" "Time,Total,Cached,Blocked,Forwarded"
call_tool "pihole_history_graph" '{"detail":"full"}' "history_graph (full)"
call_tool "pihole_history_clients" '{"count":3}'
call_tool "pihole_history_clients" '{"count":3,"format":"csv"}' "history_clients (csv)"
call_tool_expect_error "pihole_history_clients" '{"count":-5}' "history_clients (count=-5 names the parameter)" "'count'"
call_tool "pihole_history_database" '{"from":1712300000,"until":1712400000}' "history_database (range)"
call_tool "pihole_history_database" '{}' "history_database (default 7d)"
call_tool "pihole_history_database_clients" '{"from":1712300000,"until":1712400000}' "history_database_clients (range)"

echo ""
echo "--- Domain Search ---"
call_tool "pihole_search_domains" '{"domain":"google.com"}'

echo ""
echo "--- Domain CRUD ---"
call_tool "pihole_domains_add" '{"type":"deny","kind":"exact","domain":"e2e-test.example.com","comment":"e2e test"}' "domains_add"
# domains.go:128 emits fmt.Fprintf(&b, "- %s (%s/%s, %s)", d.Domain, d.Type,
# d.Kind, status) for every row, so an entry that really landed comes back
# verbatim in the list body. "**Domain added.**" from the add call proves only
# that FTL accepted the request.
call_tool_expect "pihole_domains_list" '{"type":"deny","kind":"exact"}' "domains_list (added domain present)" "e2e-test.example.com"
call_tool "pihole_domains_list" '{"type":"deny","kind":"exact","detail":"minimal"}' "domains_list (minimal)"
# domains.go:116 builds the CSV rows from that same slice, so the domain has to
# survive the formatter as well as the API.
call_tool_expect "pihole_domains_list" '{"type":"deny","kind":"exact","format":"csv"}' "domains_list (csv)" "e2e-test.example.com"
# An update edits the comment only. The comment is what domains.go:130 appends
# after the status when detail is normal, so a comment that did not reach FTL is
# invisible in the "**Updated**" reply but plain in the list body.
call_tool "pihole_domains_update" '{"type":"deny","kind":"exact","domain":"e2e-test.example.com","comment":"e2e amended"}' "domains_update"
call_tool_expect "pihole_domains_list" '{"type":"deny","kind":"exact"}' "domains_list (update reached FTL)" "e2e amended"
call_tool "pihole_domains_delete" '{"type":"deny","kind":"exact","domain":"e2e-test.example.com"}' "domains_delete"
# An empty list renders as "No domains found." (domains.go:87), which satisfies
# the absence check just as a populated list without this entry would.
call_tool_expect_absent "pihole_domains_list" '{"type":"deny","kind":"exact"}' "domains_list (deleted domain gone)" "e2e-test.example.com"

# A regex rule containing '+' is the case that proves path escaping. url.PathEscape
# leaves a plus alone because it is a legal sub-delimiter, but FTL reads it as a
# space and looks up a different row: this DELETE answered 404 spelled with a
# literal '+' and 204 spelled with %2B. Unescaped, the rule could be created and
# then never removed. The regex also proves the kind-aware validator, which used
# to reject '$' and '|' as shell metacharacters.
call_tool "pihole_domains_add" '{"type":"deny","kind":"regex","domain":"^ads[0-9]+\\.example\\.com","comment":"e2e regex"}' "domains_add (regex with a plus)"
call_tool_expect "pihole_domains_list" '{"type":"deny","kind":"regex"}' "domains_list (regex rule present)" "^ads[0-9]+\\.example\\.com"
call_tool "pihole_domains_delete" '{"type":"deny","kind":"regex","domain":"^ads[0-9]+\\.example\\.com"}' "domains_delete (regex with a plus)"
call_tool_expect_absent "pihole_domains_list" '{"type":"deny","kind":"regex"}' "domains_list (regex rule gone)" "^ads[0-9]+"

# An anchored suffix match is the most ordinary blocklist rule there is, and
# '$' was on the exact rules' shell-metacharacter list, so it could not be added
# at all.
call_tool "pihole_domains_add" '{"type":"deny","kind":"regex","domain":"(^|\\.)doubleclick\\.net$","comment":"e2e anchored"}' "domains_add (anchored alternation)"
call_tool_expect "pihole_domains_list" '{"type":"deny","kind":"regex"}' "domains_list (anchored rule present)" "doubleclick"
call_tool "pihole_domains_delete" '{"type":"deny","kind":"regex","domain":"(^|\\.)doubleclick\\.net$"}' "domains_delete (anchored alternation)"

# FTL replaces comment and enabled together on every PUT, so an update that
# named only the comment used to re-enable the rule. The reply says "Updated"
# either way; only the read-back shows whether the rule is still paused. This is
# the sequence a user runs when they pause a rule and then annotate why.
call_tool "pihole_domains_add" '{"type":"deny","kind":"exact","domain":"e2e-paused.example.com","comment":"paused","enabled":false}' "domains_add (disabled)"
call_tool_expect "pihole_domains_list" '{"type":"deny","kind":"exact"}' "domains_list (added rule is disabled)" "e2e-paused.example.com (deny/exact, disabled)"
call_tool "pihole_domains_update" '{"type":"deny","kind":"exact","domain":"e2e-paused.example.com","comment":"paused pending review"}' "domains_update (comment only)"
call_tool_expect "pihole_domains_list" '{"type":"deny","kind":"exact"}' "domains_list (comment-only update left it disabled)" "e2e-paused.example.com (deny/exact, disabled)"
call_tool_expect "pihole_domains_list" '{"type":"deny","kind":"exact"}' "domains_list (comment-only update reached FTL)" "paused pending review"
# The mirror: disabling a rule must not erase the comment that says why it exists.
call_tool "pihole_domains_update" '{"type":"deny","kind":"exact","domain":"e2e-paused.example.com","enabled":true}' "domains_update (enabled only)"
call_tool_expect "pihole_domains_list" '{"type":"deny","kind":"exact"}' "domains_list (enabled-only update kept the comment)" "paused pending review"
call_tool "pihole_domains_delete" '{"type":"deny","kind":"exact","domain":"e2e-paused.example.com"}' "domains_delete (paused rule)"

# The batch-delete tools pass the caller's JSON array straight through, and FTL
# requires an array of objects ([{"item":"..."}]), which is the shape every tool
# description documents. A bare array of identifiers is rejected with 400
# "Batch delete requires an array of objects", so the shape is the caller's to
# get right and the tool's job is to relay it unchanged.
call_tool "pihole_domains_add" '{"type":"deny","kind":"exact","domain":"e2e-batch1.example.com, e2e-batch2.example.com"}' "domains_add (bulk, comma-separated)"
call_tool_expect "pihole_domains_list" '{"type":"deny","kind":"exact"}' "domains_list (first bulk rule present)" "e2e-batch1.example.com"
call_tool_expect "pihole_domains_list" '{"type":"deny","kind":"exact"}' "domains_list (second bulk rule present)" "e2e-batch2.example.com"
call_tool "pihole_domains_batch_delete" '{"items":"[{\"item\":\"e2e-batch1.example.com\",\"type\":\"deny\",\"kind\":\"exact\"},{\"item\":\"e2e-batch2.example.com\",\"type\":\"deny\",\"kind\":\"exact\"}]"}' "domains_batch_delete"
call_tool_expect_absent "pihole_domains_list" '{"type":"deny","kind":"exact"}' "domains_list (batch-deleted rules gone)" "e2e-batch"

echo ""
echo "--- Group CRUD ---"
call_tool "pihole_groups_add" '{"name":"e2e-test-group","comment":"e2e test"}' "groups_add"
# groups.go:84 emits fmt.Fprintf(&b, "- %s (id=%d, %s)", g.Name, g.ID, status).
call_tool_expect "pihole_groups_list" '{}' "groups_list (added group present)" "e2e-test-group"
call_tool "pihole_groups_update" '{"name":"e2e-test-group","comment":"e2e amended"}' "groups_update"
call_tool_expect "pihole_groups_list" '{}' "groups_list (update reached FTL)" "e2e amended"
call_tool "pihole_groups_delete" '{"name":"e2e-test-group"}' "groups_delete"
call_tool_expect_absent "pihole_groups_list" '{}' "groups_list (deleted group gone)" "e2e-test-group"

# A group name is free-form text. A '#' ends the path at the fragment, so the
# write reached a different group or none while the reply still said "Updated",
# and the group could never be deleted afterwards.
call_tool "pihole_groups_add" '{"name":"Kids #2","comment":"e2e test"}' "groups_add (name with a hash)"
call_tool_expect "pihole_groups_list" '{}' "groups_list (hashed group present)" "Kids #2"
call_tool "pihole_groups_update" '{"name":"Kids #2","comment":"e2e amended"}' "groups_update (name with a hash)"
call_tool_expect "pihole_groups_list" '{}' "groups_list (hashed group update reached FTL)" "e2e amended"
call_tool "pihole_groups_delete" '{"name":"Kids #2"}' "groups_delete (name with a hash)"
call_tool_expect_absent "pihole_groups_list" '{}' "groups_list (hashed group gone)" "Kids #2"

call_tool "pihole_groups_add" '{"name":"e2e-batch-group","comment":"e2e batch"}' "groups_add (for batch delete)"
call_tool "pihole_groups_batch_delete" '{"items":"[{\"item\":\"e2e-batch-group\"}]"}' "groups_batch_delete"
call_tool_expect_absent "pihole_groups_list" '{}' "groups_list (batch-deleted group gone)" "e2e-batch-group"

echo ""
echo "--- Clients ---"
call_tool "pihole_clients_list"
call_tool "pihole_clients_list" '{"format":"csv"}' "clients_list (csv)"
call_tool "pihole_clients_suggestions"
# Full CRUD against a documentation-range address (RFC 5737 TEST-NET-3), so the
# row can never collide with a real device on the machine running this.
call_tool "pihole_clients_add" '{"client":"203.0.113.7","comment":"e2e test"}' "clients_add"
# clients.go:96 emits fmt.Fprintf(&b, "- %s", c.Client) and appends the comment
# after an em-space separator, so both fields come back in the list body.
call_tool_expect "pihole_clients_list" '{}' "clients_list (added client present)" "203.0.113.7"
call_tool "pihole_clients_update" '{"client":"203.0.113.7","comment":"e2e amended"}' "clients_update"
call_tool_expect "pihole_clients_list" '{}' "clients_list (update reached FTL)" "e2e amended"
call_tool "pihole_clients_delete" '{"client":"203.0.113.7"}' "clients_delete"
call_tool_expect_absent "pihole_clients_list" '{}' "clients_list (deleted client gone)" "203.0.113.7"

call_tool "pihole_clients_add" '{"client":"203.0.113.8","comment":"e2e batch"}' "clients_add (for batch delete)"
call_tool "pihole_clients_batch_delete" '{"items":"[{\"item\":\"203.0.113.8\"}]"}' "clients_batch_delete"
call_tool_expect_absent "pihole_clients_list" '{}' "clients_list (batch-deleted client gone)" "203.0.113.8"

echo ""
echo "--- Lists ---"
call_tool "pihole_lists_list"
call_tool "pihole_lists_list" '{"detail":"minimal"}' "lists_list (minimal)"
call_tool "pihole_lists_list" '{"detail":"full"}' "lists_list (full)"
call_tool "pihole_lists_list" '{"format":"csv"}' "lists_list (csv)"
call_tool "pihole_lists_list" '{"limit":1}' "lists_list (limit)"
call_tool "pihole_clients_list" '{"limit":1,"offset":0}' "clients_list (limit/offset)"
call_tool "pihole_groups_list" '{"limit":1,"format":"csv"}' "groups_list (limit + csv)"
call_tool "pihole_dhcp_leases" '{"limit":1}' "dhcp_leases (limit)"
call_tool_expect_error "pihole_domains_list" '{"limit":-5}' "domains_list (limit=-5 names the parameter)" "'limit'"
# Full CRUD against an example.com address, which is reserved by RFC 2606 and
# will never resolve, so gravity never fetches anything from it. The address
# carries slashes on purpose: FTL takes the whole remainder after /api/lists as
# one item, so a handler that split the path would address the wrong row.
call_tool "pihole_lists_add" '{"address":"https://e2e.example.com/blocklist.txt","type":"block","comment":"e2e test"}' "lists_add"
# lists.go:105 emits fmt.Fprintf(&b, "- %s (%s, %d domains, %s)", ...) followed
# by the comment, so the address and the comment both appear in the list body.
call_tool_expect "pihole_lists_list" '{}' "lists_list (added list present)" "https://e2e.example.com/blocklist.txt"
call_tool "pihole_lists_update" '{"address":"https://e2e.example.com/blocklist.txt","type":"block","comment":"e2e amended"}' "lists_update"
call_tool_expect "pihole_lists_list" '{}' "lists_list (update reached FTL)" "e2e amended"
call_tool "pihole_lists_delete" '{"address":"https://e2e.example.com/blocklist.txt","type":"block"}' "lists_delete"
call_tool_expect_absent "pihole_lists_list" '{}' "lists_list (deleted list gone)" "e2e.example.com/blocklist.txt"

# A subscription URL carrying a token is ordinary. Spliced into the path raw,
# everything from the '?' became the request's own query string: the write
# landed on a different row or none, and the list could never be updated or
# unsubscribed from afterwards.
call_tool "pihole_lists_add" '{"address":"https://e2e.example.com/private.txt?token=abc123","type":"block","comment":"e2e token"}' "lists_add (address with a query string)"
call_tool_expect "pihole_lists_list" '{}' "lists_list (tokenised list present)" "https://e2e.example.com/private.txt?token=abc123"
call_tool "pihole_lists_update" '{"address":"https://e2e.example.com/private.txt?token=abc123","type":"block","comment":"e2e token amended"}' "lists_update (address with a query string)"
call_tool_expect "pihole_lists_list" '{}' "lists_list (tokenised list update reached FTL)" "e2e token amended"
call_tool "pihole_lists_delete" '{"address":"https://e2e.example.com/private.txt?token=abc123","type":"block"}' "lists_delete (address with a query string)"
call_tool_expect_absent "pihole_lists_list" '{}' "lists_list (tokenised list gone)" "private.txt?token=abc123"

call_tool "pihole_lists_add" '{"address":"https://e2e.example.com/batch.txt","type":"block","comment":"e2e batch"}' "lists_add (for batch delete)"
call_tool "pihole_lists_batch_delete" '{"items":"[{\"item\":\"https://e2e.example.com/batch.txt\",\"type\":\"block\"}]"}' "lists_batch_delete"
call_tool_expect_absent "pihole_lists_list" '{}' "lists_list (batch-deleted list gone)" "e2e.example.com/batch.txt"

echo ""
echo "--- Configuration ---"
call_tool "pihole_config_get" '{"section":"dns"}' "config_get (dns)"
# A tool that promises the full config has to be able to emit a configuration
# value at the detail level callers get by default. It used to answer
# "**dns:** 29 settings" and no value at all.
call_tool_expect "pihole_config_get" '{"section":"dns"}' "config_get (dns returns an upstream)" "dns.upstreams:"
call_tool_expect "pihole_config_get" '{"section":"dns"}' "config_get (dns returns the cache size)" "dns.cache.size:"
call_tool "pihole_config_get" '{"detail":"minimal"}' "config_get (minimal)"
call_tool_expect "pihole_config_get" '{"detail":"minimal"}' "config_get (minimal names sections sorted)" "Config sections: database, debug, dhcp, dns,"
call_tool "pihole_config_get_value" '{"element":"dns.upstreams"}' "config_get_value (dns.upstreams)"
# Password hashes. FTL masks webserver.api.password and totp_secret itself but
# returns webserver.api.pwhash in full, and accepts a PATCH to it. Every read
# path must withhold it, the rest of the section must survive, and a write must
# be refused before it reaches FTL. Pi-hole's hashes all begin $BALLOON-SHA256,
# so that prefix appearing anywhere in a reply is the leak.
call_tool_expect_absent "pihole_config_get" '{"section":"webserver"}' "config_get (webserver withholds the password hash)" '$BALLOON-SHA256'
call_tool_expect_absent "pihole_config_get" '{"section":"webserver","detail":"full"}' "config_get (full JSON withholds the password hash)" '$BALLOON-SHA256'
call_tool_expect "pihole_config_get" '{"section":"webserver"}' "config_get (webserver keeps its other settings)" "webserver.api.max_sessions:"
call_tool_expect "pihole_config_get" '{"section":"webserver"}' "config_get (webserver says what it withheld)" "withheld: \`webserver.api.pwhash\`"
call_tool_expect "pihole_config_get_value" '{"element":"webserver.api.pwhash"}' "config_get_value (pwhash is withheld)" "withheld"
call_tool_expect_absent "pihole_config_get_value" '{"element":"webserver.api"}' "config_get_value (webserver.api withholds the hash)" '$BALLOON-SHA256'
call_tool_expect_error "pihole_config_set" '{"config":"{\"webserver\":{\"api\":{\"pwhash\":\"x\"}}}"}' "config_set (refuses a password hash write)" "Refusing to write webserver.api.pwhash"
call_tool_expect_absent "pihole_config_set" '{"config":"{\"dns\":{\"cache\":{\"size\":10001}}}"}' "config_set (reply withholds the password hash)" '$BALLOON-SHA256'
# A plain probe value first, so the round trip is proven independently of the
# escaping. 127.0.0.99 is in the loopback range and reaches nothing.
call_tool "pihole_config_add_value" '{"element":"dns.upstreams","value":"127.0.0.99","restart":false}' "config_add_value (round-trip add)"
# config.go:219 emits fmt.Sprintf("**%s:** %s", element, formatted). Whether
# `formatted` is the bare array or the enclosing object depends on how FTL
# frames a reply for a path element, so anchor on the value itself rather than
# on prose that could legitimately change shape.
call_tool_expect "pihole_config_get_value" '{"element":"dns.upstreams"}' "config_get_value (upstream present after add)" "127.0.0.99"
call_tool "pihole_config_remove_value" '{"element":"dns.upstreams","value":"127.0.0.99","restart":false}' "config_remove_value (round-trip remove)"
call_tool_expect_absent "pihole_config_get_value" '{"element":"dns.upstreams"}' "config_get_value (upstream gone after remove)" "127.0.0.99"

# 127.0.0.1#5335 is the canonical Unbound upstream and the single most common
# advanced Pi-hole setup. The '#' used to end the path at the fragment, so FTL
# was sent 127.0.0.1, the appended restart=false went into the discarded
# fragment with it, and the tool reported the full value as added. The read-back
# is anchored on the port, which only appears if the whole value landed.
call_tool "pihole_config_add_value" '{"element":"dns.upstreams","value":"127.0.0.1#5335","restart":false}' "config_add_value (host#port upstream)"
call_tool_expect "pihole_config_get_value" '{"element":"dns.upstreams"}' "config_get_value (host#port upstream present)" "127.0.0.1#5335"
call_tool "pihole_config_remove_value" '{"element":"dns.upstreams","value":"127.0.0.1#5335","restart":false}' "config_remove_value (host#port upstream)"
call_tool_expect_absent "pihole_config_get_value" '{"element":"dns.upstreams"}' "config_get_value (host#port upstream gone)" "127.0.0.1#5335"
call_tool "pihole_config_set" '{"config":"{\"dns\":{\"cache\":{\"size\":10001}}}"}' "config_set (round-trip write)"
# The echo in the config_set reply (config.go:172) comes from FTL's own
# response, and FTL answers 200 for a body whose keys it ignored, so the echo is
# not evidence. Asserting the value on a separate read is. 10001 and 10000 are
# not substrings of one another, so each assertion below can only pass on its
# own write.
call_tool_expect "pihole_config_get_value" '{"element":"dns.cache.size"}' "config_get_value (cache size now 10001)" "10001"
call_tool "pihole_config_set" '{"config":"{\"config\":{\"dns\":{\"cache\":{\"size\":10000}}}}"}' "config_set (already-wrapped payload, restores default)"
# This is the case the double-wrap bug hid behind. config.go:156 unwraps a lone
# "config" key before sending; if that unwrap regresses, FTL is handed
# {"config":{"config":{...}}}, discards it, keeps 10001 and still returns 200.
# Without this read-back the silent no-op passes.
call_tool_expect "pihole_config_get_value" '{"element":"dns.cache.size"}' "config_get_value (cache size restored to 10000)" "10000"
# restart=false chains a write onto the current FTL process without paying for
# a restart, matching config_add_value/config_remove_value above. 10002 shares
# no substring with 10000, 10001 or 10003, so each read-back below can only
# pass on its own write.
call_tool "pihole_config_set" '{"config":"{\"dns\":{\"cache\":{\"size\":10002}}}","restart":false}' "config_set (restart=false, deferred)"
call_tool_expect "pihole_config_get_value" '{"element":"dns.cache.size"}' "config_get_value (cache size 10002 with FTL restart deferred)" "10002"
call_tool "pihole_action_restart_dns" '{}' "action_restart_dns (applies the deferred change)"
call_tool_expect "pihole_config_get_value" '{"element":"dns.cache.size"}' "config_get_value (cache size still 10002 after explicit restart)" "10002"
call_tool "pihole_config_set" '{"config":"{\"dns\":{\"cache\":{\"size\":10000}}}"}' "config_set (restore default)"
call_tool_expect "pihole_config_get_value" '{"element":"dns.cache.size"}' "config_get_value (cache size restored to 10000, take two)" "10000"
call_tool "pihole_config_set" '{"config":"{not json"}' "config_set (rejects malformed JSON)" "expect_error"
call_tool "pihole_config_set" '{"config":"[1,2,3]"}' "config_set (rejects non-object)" "expect_error"
call_tool "pihole_config_properties" '{}' "config_properties (FTL v6.6.1+)"

echo ""
echo "--- Local DNS records ---"
# A host record is "<ip> <hostname>", so the value carries a space and goes into
# the URL path. This is the shape the old path concatenation mishandled, and
# nothing exercised it end to end until now. 192.168.198.0/24 is reserved for
# benchmarking and reaches nothing on a normal network.
call_tool "pihole_local_dns_list" '{}' "local_dns_list (before)"
call_tool "pihole_local_dns_add" '{"ip":"192.168.198.50","hostname":"nas.home","restart":false}' "local_dns_add (A record with a space in the stored value)"
call_tool_expect "pihole_local_dns_list" '{}' "local_dns_list (record present after add)" "192.168.198.50 nas.home"
call_tool "pihole_local_dns_add" '{"ip":"fd00:198::50","hostname":"nas6.home","restart":false}' "local_dns_add (AAAA record)"
call_tool_expect "pihole_local_dns_list" '{}' "local_dns_list (AAAA record present)" "fd00:198::50 nas6.home"
call_tool "pihole_local_dns_add" '{"ip":"not-an-ip","hostname":"nas.home"}' "local_dns_add (rejects a bad address)" "expect_error"
call_tool "pihole_local_dns_delete" '{"ip":"192.168.198.99","hostname":"absent.home"}' "local_dns_delete (reports a record that is not there)" "expect_error"

call_tool "pihole_local_cname_list" '{}' "local_cname_list (before)"
call_tool "pihole_local_cname_add" '{"alias":"files.home","target":"nas.home","ttl":300,"restart":false}' "local_cname_add (with ttl)"
call_tool_expect "pihole_local_cname_list" '{}' "local_cname_list (record present after add)" "files.home,nas.home,300"
# The delete knows only the alias, so this also proves the handler resolves the
# stored value rather than reconstructing one it never saw.
call_tool "pihole_local_cname_delete" '{"alias":"files.home","restart":false}' "local_cname_delete (by alias alone)"
call_tool_expect_absent "pihole_local_cname_list" '{}' "local_cname_list (record gone after delete)" "files.home"

call_tool "pihole_local_dns_delete" '{"ip":"192.168.198.50","hostname":"nas.home","restart":false}' "local_dns_delete (A record)"
call_tool_expect_absent "pihole_local_dns_list" '{}' "local_dns_list (A record gone after delete)" "192.168.198.50"
call_tool "pihole_local_dns_delete" '{"ip":"fd00:198::50","hostname":"nas6.home"}' "local_dns_delete (AAAA record)"
call_tool_expect_absent "pihole_local_dns_list" '{}' "local_dns_list (AAAA record gone after delete)" "fd00:198::50"

echo ""
echo "--- Network ---"
call_tool "pihole_network_devices" '{"max_devices":3}'
call_tool "pihole_network_devices" '{"max_devices":3,"detail":"minimal"}' "network_devices (minimal)"
call_tool "pihole_network_devices" '{"max_devices":3,"format":"csv"}' "network_devices (csv)"
call_tool "pihole_network_gateway"
call_tool "pihole_network_info"
call_tool "pihole_network_routes"
call_tool "pihole_network_interfaces"
# pihole_network_delete_device intentionally not exercised against the live
# instance — deleting an actual device record changes state for subsequent
# runs. The handler is covered by unit tests in network_test.go.

echo ""
echo "--- DHCP ---"
call_tool "pihole_dhcp_leases"
# The dev Pi-hole runs with DHCP disabled, so there is no real lease to remove
# and removing one would change state later runs depend on. Deleting an address
# that cannot hold a lease still exercises the route, the auth path and the
# error surfacing, and must fail cleanly rather than report success. Verified
# against Pi-hole v6 2026.07.2: "Failed to delete DHCP lease (DHCP is not
# enabled)".
call_tool "pihole_dhcp_delete_lease" '{"ip":"203.0.113.250"}' "dhcp_delete_lease (no such lease, should fail)" expect_error

echo ""
echo "--- Logs ---"
call_tool "pihole_logs_dns"
call_tool "pihole_logs_ftl"
call_tool "pihole_logs_webserver"

echo ""
echo "--- Sessions ---"
call_tool "pihole_auth_sessions"

echo ""
echo "--- Teleporter ---"
call_tool "pihole_teleporter_export"
# call_tool leaves the reply in RESULT_TEXT, and teleporter.go:61 renders the
# path as "File: <path> (<size> bytes, <when>)", so the archive this run just
# wrote can be fed straight back in. Importing an instance's own backup is a
# round trip rather than a state change, and gravity-only keeps it away from the
# config the Configuration section above asserts on.
EXPORTED_BACKUP=$(printf '%s' "$RESULT_TEXT" | grep -oE '/[^ ]+\.zip' | head -1)
if [ -n "$EXPORTED_BACKUP" ]; then
    # Anything but exactly "plan" used to run a live import.
    call_tool "pihole_teleporter_import" "{\"file_path\":\"${EXPORTED_BACKUP}\",\"mode\":\"Plan\"}" "teleporter_import (unknown mode, should fail)" expect_error
    call_tool_expect "pihole_teleporter_import" "{\"file_path\":\"${EXPORTED_BACKUP}\",\"config\":false,\"gravity\":true,\"dhcp_leases\":false}" "teleporter_import (round trip of this run's export)" "Import complete"
    # The import backs the instance up first and names the file; remove it,
    # since it holds the password hash and the query database.
    SNAPSHOT=$(printf '%s' "$RESULT_TEXT" | grep -oE 'backed up at /[^;]+' | sed 's/^backed up at //')
    if [ -n "$SNAPSHOT" ]; then
        rm -f "$SNAPSHOT"
    else
        record_fail "teleporter_import (backup first)" "the import reply named no backup"
    fi
    rm -f "$EXPORTED_BACKUP"
else
    record_fail "teleporter_import (round trip)" "could not read the archive path out of the export reply"
fi

# output_path steers the export to a caller-chosen location instead of a
# system temp file, which is what the README's Docker -v mount depends on: a
# temp file written inside a --rm container is gone at exit; a file under an
# explicit output_path can be a mounted volume.
OUTPUT_BACKUP="$(mktemp -u /tmp/pihole-e2e-export-XXXXXX.zip)"
call_tool_expect "pihole_teleporter_export" "{\"output_path\":\"${OUTPUT_BACKUP}\"}" "teleporter_export (output_path)" "$OUTPUT_BACKUP"
if [ -f "$OUTPUT_BACKUP" ]; then
    # A backup never replaces a file, so a second export to the same path
    # must be refused and leave the first in place.
    call_tool_expect_error "pihole_teleporter_export" "{\"output_path\":\"${OUTPUT_BACKUP}\"}" "teleporter_export (refuses an existing file)" "already exists"
    rm -f "$OUTPUT_BACKUP"
else
    record_fail "teleporter_export (output_path)" "no file was written to $OUTPUT_BACKUP"
fi

echo ""
echo "--- Protocol 2026-07-28 ---"
# A client on revision 2026-07-28 sends no initialize handshake and carries the
# protocol version, client identity and capabilities in _meta on each request.
# These cases drive the same binary that way: a read, a write that is read
# back, and a write tool refused by read-only mode with no session behind it.
export E2E_PROTOCOL=2026-07-28
call_tool_expect "pihole_dns_get_blocking" '{}' "modern: dns_get_blocking" "**Blocking:**"
call_tool "pihole_domains_add" '{"domain":"e2e-modern.example.com","type":"deny","kind":"exact"}' "modern: domains_add"
call_tool_expect "pihole_domains_list" '{"type":"deny","kind":"exact"}' "modern: domains_list (write reached FTL)" "e2e-modern.example.com"
call_tool "pihole_domains_delete" '{"type":"deny","kind":"exact","domain":"e2e-modern.example.com"}' "modern: domains_delete"
call_tool_expect_absent "pihole_domains_list" '{"type":"deny","kind":"exact"}' "modern: domains_list (delete reached FTL)" "e2e-modern.example.com"
export PIHOLE_READ_ONLY=true
call_tool_expect_error "pihole_domains_add" '{"domain":"e2e-readonly.example.com","type":"deny","kind":"exact"}' "modern: read-only refuses a write tool" "not found"
call_tool_expect "pihole_dns_get_blocking" '{}' "modern: read-only still serves a read tool" "**Blocking:**"
call_tool_expect_error "pihole_teleporter_export" '{}' "modern: read-only refuses the backup export, which writes a file" "not found"
unset PIHOLE_READ_ONLY E2E_PROTOCOL
# The harness itself: a JSON-RPC error carries no result, and used to be
# scored as a pass because only result.isError was read.
call_tool_expect_error "pihole_no_such_tool" '{}' "harness: an unknown tool counts as an error" "not found"

echo "--- Actions ---"
call_tool "pihole_action_restart_dns"

# Multi-instance checks run only when a second instance is provided via
# PIHOLE_2_URL (e.g. after `just dev-up-multi`). Instance 1's default name is
# "instance-1" and instance 2's is "instance-2" unless PIHOLE_N_NAME is set.
if [ -n "${PIHOLE_2_URL:-}" ]; then
    echo ""
    echo "--- Multi-instance ---"
    call_multi "pihole_stats_summary" '{}' "stats_summary (default = instance 1)"
    call_multi "pihole_stats_summary" '{"instance":"instance-2"}' "stats_summary (instance 2)"
    call_multi "pihole_stats_summary" '{"instance":"all"}' "stats_summary (all, aggregated)"
    call_multi "pihole_padd" '{"instance":"all"}' "padd (all, aggregated)"
    call_multi "pihole_stats_summary" '{"instance":"ghost"}' "stats_summary (unknown instance, should fail)" expect_error
    call_multi "pihole_dns_set_blocking" '{"blocking":false,"instance":"all"}' "set_blocking instance=all (should fail)" expect_error
    call_multi "pihole_instance_diff" '{"source":"instance-1","target":"instance-2"}' "instance_diff (1 vs 2)"
    call_multi "pihole_instance_sync" '{"source":"instance-1","target":"instance-2","mode":"plan","snapshot":false}' "instance_sync plan (1 -> 2)"
    call_multi "pihole_instance_sync" '{"target":"instance-1"}' "instance_sync self-target (should fail)" expect_error
fi

echo ""
echo "=============================="
echo "Results: $PASS passed, $FAIL failed"
if [ ${#ERRORS[@]} -gt 0 ]; then
    echo ""
    echo "Failures:"
    for err in "${ERRORS[@]}"; do
        echo "  - $err"
    done
    exit 1
fi
echo "All tests passed."
