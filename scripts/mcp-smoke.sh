#!/usr/bin/env bash
# Verify the built server answers MCP discovery and reserves stdout for
# protocol traffic. An optional command runs the server in a container.
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
cd "$root"
if [ "$#" -eq 0 ]; then
  bin="${GITLAB_MCP_BIN:-bin/gitlab-mcp}"
  if [ ! -x "$bin" ]; then
    echo "smoke: $bin is missing or not executable — run 'mise run build' first" >&2
    exit 1
  fi
  set -- "$bin"
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

request='{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}'

# hold stdin open briefly: closing it immediately races the response flush
( printf '%s\n' "$request"; sleep 1 ) | "$@" > "$tmp/stdout.log" 2> "$tmp/stderr.log"

if [ ! -s "$tmp/stdout.log" ]; then
  echo "smoke: no response on stdout" >&2
  echo "--- stderr ---" >&2
  cat "$tmp/stderr.log" >&2
  exit 1
fi

# stdout must be protocol traffic only: a single JSON-RPC line
lines=$(wc -l < "$tmp/stdout.log" | tr -d ' ')
if [ "$lines" -gt 1 ]; then
  echo "smoke: stdout carried more than one protocol frame ($lines lines)" >&2
  cat "$tmp/stdout.log" >&2
  exit 1
fi

frame=$(head -n 1 "$tmp/stdout.log")
case "$frame" in
  *'"id":1'*'"result"'*) ;;
  *) echo "smoke: unexpected frame: $frame" >&2; exit 1 ;;
esac
case "$frame" in
  *'"name":"gitlab-mcp"'*) ;;
  *) echo "smoke: discovery result did not announce gitlab-mcp: $frame" >&2; exit 1 ;;
esac
case "$frame" in
  *'"supportedVersions":["2026-07-28"]'*) ;;
  *) echo "smoke: expected MCP 2026-07-28 as the sole supported version: $frame" >&2; exit 1 ;;
esac

if grep -qi 'panic\|fatal' "$tmp/stderr.log"; then
  echo "smoke: diagnostics on stderr report a failure:" >&2
  cat "$tmp/stderr.log" >&2
  exit 1
fi

echo "smoke OK: gitlab-mcp answered MCP 2026-07-28 discovery on stdout"
