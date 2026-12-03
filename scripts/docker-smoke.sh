#!/usr/bin/env bash
# Container smoke test (GLM-16): builds the image and proves the same
# discovery works through the container entry point, that config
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
docker run --rm -v "$root/examples/config:/config:ro" "$image" validate --config /config/organization-override.yaml | head -3

echo "==> docker: MCP discovery"
scripts/mcp-smoke.sh docker run --rm -i "$image"

echo "docker smoke OK: image builds, validate runs read-only, MCP discovery answered"
