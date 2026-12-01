#!/usr/bin/env bash
# Structural documentation checks (public equivalent of the Engineering checks).
# 1. Every relative Markdown link in the repository resolves to a file.
# 2. Every Mermaid block embedded in docs/arc42/README.md matches the editable
#    source in docs/arc42/diagrams/*.mmd (each source embedded exactly once,
#    compared modulo trailing whitespace and CR).
# 3. Codex and Claude Code resolve to the same project skill definitions.
# Run via `mise run check` or directly. No network, no third-party tools.
set -euo pipefail

root="$(git rev-parse --show-toplevel)"
cd "$root"
fail=0

echo "==> docs: checking relative markdown links"
while IFS=$'\t' read -r file target line; do
  [ -n "$target" ] || continue
  case "$target" in
    http://*|https://*|mailto:*|'#'*) continue ;;
  esac
  path="${target%%#*}"
  if [ -z "$path" ]; then
    echo "FAIL: $file:$line link '$target' has no path" >&2
    fail=1
    continue
  fi
  if [ ! -e "$(dirname "$file")/$path" ]; then
    echo "FAIL: $file:$line broken link '$target'" >&2
    fail=1
  fi
done < <(
  find . -name '*.md' -not -path './.git/*' -type f -print0 |
    while IFS= read -r -d '' md; do
      grep -nEo '\]\([^) ]+\)' "$md" 2>/dev/null |
        sed -e 's/^\([0-9]*\):](\(.*\))$/\1\t\2/' |
        awk -v f="$md" -F'\t' '{ print f "\t" $2 "\t" $1 }'
    done
)

echo "==> docs: checking project skill paths"
for skill in .agents/skills/*/SKILL.md; do
  [ -f "$skill" ] || continue
  name="$(basename "$(dirname "$skill")")"
  if [ ! "$skill" -ef ".claude/skills/$name/SKILL.md" ]; then
    echo "FAIL: .claude/skills/$name must point to .agents/skills/$name" >&2
    fail=1
  fi
done

echo "==> docs: checking mermaid embeds match editable sources"
arc="docs/arc42/README.md"
dgrdir="docs/arc42/diagrams"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

canon() {
  tr -d '\r' < "$1" | sed -e 's/[[:space:]]*$//' -e '/^$/d'
}

# dump each fenced mermaid block to tmp/embed.N
awk -v out="$tmp" '
  /^```mermaid[[:space:]]*$/ { f = 1; n++; file = out "/embed." n; next }
  /^```[[:space:]]*$/        { f = 0; next }
  f                          { print > file }
' "$arc"

: > "$tmp/embeds"
n_embeds=0
for f in "$tmp"/embed.*; do
  [ -e "$f" ] || continue
  n_embeds=$((n_embeds + 1))
  canon "$f" | shasum -a 256 | cut -d' ' -f1 >> "$tmp/embeds"
done
sort -o "$tmp/embeds" "$tmp/embeds"

: > "$tmp/sources"
n_sources=0
for src in "$dgrdir"/*.mmd; do
  [ -e "$src" ] || continue
  n_sources=$((n_sources + 1))
  canon "$src" | shasum -a 256 | cut -d' ' -f1 >> "$tmp/sources"
done
sort -o "$tmp/sources" "$tmp/sources"

if [ "$n_embeds" -ne "$n_sources" ]; then
  echo "FAIL: $arc embeds $n_embeds mermaid blocks but $dgrdir holds $n_sources sources" >&2
  fail=1
elif [ "$n_embeds" -gt 0 ] && ! diff -q "$tmp/embeds" "$tmp/sources" > /dev/null; then
  echo "FAIL: mermaid embeds in $arc differ from sources in $dgrdir (fix the .mmd source, then re-embed)" >&2
  fail=1
fi

if [ "$fail" -ne 0 ]; then
  echo "docs checks FAILED" >&2
  exit 1
fi
echo "docs checks OK ($n_embeds diagrams synced)"
