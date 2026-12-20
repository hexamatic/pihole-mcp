#!/usr/bin/env sh
# Builds an MCP Bundle (.mcpb) for Claude Desktop from one release binary.
#
# Called by goreleaser as a post hook, once per binary:
#   - from the slim build's hook, for every target (all but windows_amd64 are
#     skipped here, so the hook needs no per-target condition in the config);
#   - from universal_binaries' hook, for the darwin universal binary.
#
# Usage: scripts/mcpb-pack.sh <goreleaser target> <binary path> <version> <out dir>
#
# Why a script and not an `archives:` entry: goreleaser writes archive names
# as name + "." + format and accepts no custom extension, and it has no MCPB
# support of its own. The bundle is a zip with manifest.json at its root.
#
# Why one bundle per OS and not per architecture: the MCPB manifest has a
# platform field but no CPU architecture field, so a client cannot choose
# between two darwin bundles. The darwin bundle carries a universal binary;
# Windows on Arm runs the amd64 binary under emulation.
#
# The output lands in <out dir>, where .goreleaser.yaml's checksum.extra_files
# adds it to SHA256SUMS (and so under the cosign signature) and
# release.extra_files uploads it.
set -eu

target=$1
binary=$2
version=$3
outdir=$4

case "$target" in
  darwin_all)
    platform=darwin
    suffix=darwin_universal
    name=pihole-mcp
    ;;
  windows_amd64*)
    platform=win32
    suffix=windows_amd64
    name=pihole-mcp.exe
    ;;
  *)
    exit 0
    ;;
esac

if ! command -v zip >/dev/null 2>&1; then
  echo "mcpb-pack: zip is required to build the $suffix bundle" >&2
  exit 1
fi

root=$(cd "$(dirname "$0")/.." && pwd)
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT

mkdir -p "$stage/server" "$outdir"
cp "$binary" "$stage/server/$name"
# The zip records Unix modes; without the execute bit a client that honours
# them cannot start the server.
chmod 0755 "$stage/server/$name"
cp "$root/assets/logo-256.png" "$stage/icon.png"
cp "$root/LICENSE" "$stage/LICENSE"

# The three placeholders are fixed strings and a semver version, so sed needs
# no escaping and the script needs nothing beyond POSIX tools and zip.
sed \
  -e "s|__VERSION__|$version|g" \
  -e "s|__PLATFORM__|$platform|g" \
  -e "s|__BINARY__|$name|g" \
  "$root/packaging/mcpb/manifest.json" > "$stage/manifest.json"

if grep -q '__[A-Z]*__' "$stage/manifest.json"; then
  echo "mcpb-pack: unfilled placeholder in manifest.json" >&2
  exit 1
fi

out="$(cd "$outdir" && pwd)/pihole-mcp_${version}_${suffix}.mcpb"
rm -f "$out"
(cd "$stage" && zip -q -X -9 -r "$out" manifest.json icon.png LICENSE server)
echo "mcpb-pack: wrote $out"
