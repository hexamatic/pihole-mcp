#!/usr/bin/env sh
# Drive a known set of DNS queries through the local development Pi-hole so that
# statistics, history and top-list endpoints have something to report.
#
# Without this, a freshly created Pi-hole answers every stats endpoint with an
# empty result, and fixtures captured from it assert nothing. Queries are issued
# with the container's own dig, so the only host requirement is Docker — the same
# one `just dev-up` already imposes.
#
# Usage: scripts/seed-dev.sh [container]   (default: pihole-dev)
set -eu

CONTAINER="${1:-pihole-dev}"
PIHOLE_URL="${PIHOLE_URL:-http://localhost:8081}"
PIHOLE_PASSWORD="${PIHOLE_PASSWORD:-test}"

# Port 1 on the loopback interface: nothing listens there, on any platform.
UNREACHABLE_LIST="http://127.0.0.1:1/nonexistent-blocklist.txt"

# A stopped container passes `docker inspect`, and every `docker exec` below
# then fails quietly, so check that it is running, not just that it exists.
if [ "$(docker inspect -f '{{.State.Running}}' "$CONTAINER" 2>/dev/null)" != "true" ]; then
    echo "error: container '$CONTAINER' is not running — start it with 'just dev-up'" >&2
    exit 1
fi

# Resolved normally. Repeated with differing frequency so top-domain rankings
# have a stable, non-tied order to assert on.
ALLOWED="github.com github.com github.com github.com
cloudflare.com cloudflare.com cloudflare.com
google.com google.com
wikipedia.org wikipedia.org
debian.org
archlinux.org"

# In every mainstream blocklist, so these reliably count as blocked. Verified
# against the gravity list the dev Pi-hole downloads on first boot.
BLOCKED="doubleclick.net doubleclick.net doubleclick.net
google-analytics.com google-analytics.com
googleadservices.com
ads.yahoo.com
adservice.google.com"

# query sends one lookup and counts it as answered when dig gets a reply. A
# blocked domain's 0.0.0.0 and an NXDOMAIN are replies, so they count; dig
# fails only when nothing answered, which is also when FTL logged nothing.
answered=0
query() {
    if docker exec "$CONTAINER" dig +tries=1 +time=2 +short @127.0.0.1 "$1" "${2:-A}" >/dev/null 2>&1; then
        answered=$((answered + 1))
    fi
}

printf 'Seeding %s with DNS queries...\n' "$CONTAINER"

count=0
for domain in $ALLOWED $BLOCKED; do
    query "$domain"
    count=$((count + 1))
done

# A couple of AAAA and a deliberate NXDOMAIN, so query_types and the reply
# breakdown are not uniformly A/IP.
query github.com AAAA
query cloudflare.com AAAA
query this-domain-does-not-exist.invalid
count=$((count + 3))

# One unanswered lookup is an upstream hiccup. None answered means FTL is not
# serving DNS in this container, and the fixtures and tests that read the
# query history would then pass over an empty one.
if [ "$answered" -eq 0 ]; then
    echo "error: none of the $count DNS queries got an answer from '$CONTAINER'; check that FTL is running in it ('docker logs $CONTAINER')" >&2
    exit 1
fi

# FTL batches writes to its in-memory stats; give it a moment to settle before
# anything reads them back.
sleep 2

printf 'Seeded %d queries (%d answered).\n' "$count" "$answered"

# A Pi-hole in good health reports no diagnostic messages, so /info/messages
# comes back empty and neither pihole_info_messages nor
# pihole_info_dismiss_message gets any real coverage. (An empty response is
# exactly why the messages payload shape went unnoticed for five releases.)
# Registering an unreachable blocklist and rebuilding gravity produces a genuine
# LIST warning — the same one a user gets when a blocklist goes offline.
#
# Set SEED_SKIP_MESSAGES=1 to skip; the gravity rebuild takes about a minute.
if [ "${SEED_SKIP_MESSAGES:-0}" != "1" ]; then
    printf 'Generating an FTL diagnostic message (gravity rebuild, ~1 min)...\n'

    SID=$(curl -fsS -X POST "$PIHOLE_URL/api/auth" \
        -H 'Content-Type: application/json' \
        -d "{\"password\":\"$PIHOLE_PASSWORD\"}" | sed -n 's/.*"sid":"\([^"]*\)".*/\1/p')

    if [ -z "$SID" ]; then
        echo "warning: could not authenticate to $PIHOLE_URL — skipping message seeding" >&2
    else
        # 409 on a repeat run just means it is already registered.
        curl -fsS -o /dev/null -X POST "$PIHOLE_URL/api/lists?type=block" \
            -H "X-FTL-SID: $SID" -H 'Content-Type: application/json' \
            -d "{\"address\":\"$UNREACHABLE_LIST\",\"comment\":\"unreachable by design — seeds an FTL diagnostic message\"}" \
            2>/dev/null || true

        # Log out now rather than leave the session holding one of Pi-hole's
        # API seats until it times out half an hour later.
        curl -fsS -o /dev/null -X DELETE "$PIHOLE_URL/api/auth" -H "X-FTL-SID: $SID" 2>/dev/null || true

        docker exec "$CONTAINER" pihole -g >/dev/null 2>&1 || true
        sleep 2
        printf 'Diagnostic message seeded.\n'
    fi
fi
