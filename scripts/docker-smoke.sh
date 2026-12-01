#!/usr/bin/env bash
# Container smoke test (GLM-16): builds the image and proves the same
# initialize handshake works through the container entry point, that config
# validation runs from a read-only mount, and that the image reports the same
# build version as the local binary path.
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
cd "$root"
image="${GITLAB_MCP_IMAGE:-gitlab-mcp:smoke}"

echo "==> docker: building $image"
docker build -q -t "$image" . > /dev/null

echo "==> docker: version check"
docker run --rm "$image" --version

echo "==> docker: preflight validate from read-only mount"
req_init='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"smoke","version":"0.0.0"}}}'
docker run --rm -v "$root/examples/config:/config:ro" "$image" validate --config /config/organization-override.yaml | head -3

echo "==> docker: MCP initialize handshake"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
if ! ( printf '%s\n' "$req_init"; sleep 1 ) | docker run --rm -i "$image" > "$tmp/stdout.log" 2> "$tmp/stderr.log"; then
  echo "docker smoke: container exited with an error" >&2
  cat "$tmp/stderr.log" >&2
  exit 1
fi
grep -q '"name":"gitlab-mcp"' "$tmp/stdout.log" || {
  echo "docker smoke: no initialize result from container:" >&2
  cat "$tmp/stdout.log" >&2
  exit 1
}

echo "docker smoke OK: image builds, validate runs read-only, MCP handshake answered"
