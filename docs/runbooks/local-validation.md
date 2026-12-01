# Local validation runbook

Validates a clean checkout end to end: prerequisites, structural checks, unit tests,
build, and an MCP `initialize` exchange against the built binary. This is the
procedure GLM-04 wires into `mise` tasks and CI. No GitLab credentials are needed.

## Prerequisites

- [`mise`](https://mise.jdx.dev) (the shared task runner) — `brew install mise` or
  the official installer.
- A system C compiler for the race-detector test run.
- No GitLab access, no private Engineering kit, no tokens.

## Procedure

| Step | Command | Expected result |
| --- | --- | --- |
| 1. Install pinned tools | `mise install` | Go toolchain and task tools match the versions pinned in `mise.toml` |
| 2. Structural checks | `mise run check` | Formatting, vet, docs links, diagram embeds and project skill paths pass |
| 3. Tests | `mise run test` | All Go tests pass, race detector on |
| 4. Build | `mise run build` | `bin/gitlab-mcp` exists for the local platform |
| 5. MCP handshake | `mise run smoke` | The binary answers an MCP `initialize` request on stdout; exit code 0 |
| 6. Dependency advisories | `mise run advisories` | The scan reports no known vulnerabilities in reachable Go code |

`mise run ci` runs steps 2–6 in order. The smoke task builds the binary before
the handshake. To place that build outside the checkout, set `GITLAB_MCP_BIN`
to an absolute output path for the build and smoke tasks.

Step 5 exercises the GLM-04 acceptance rule: the built binary completes an MCP
initialize exchange with stdout reserved for protocol traffic. The smoke script
(`scripts/mcp-smoke.sh`) pipes a JSON-RPC `initialize` request into the binary and
checks the response is a valid JSON-RPC result with the server's implementation info.

## Recovery

- **`mise install` fails on the pinned Go version.** Check the error for the missing
  tool; `mise` downloads toolchains automatically. On restricted networks, install
  the pinned Go version manually and re-run.
- **`check` fails on a docs link or diagram embed.** The script prints the offending
  file and link; fix the source `.mmd` file (not the arc42 embed) or the link target.
- **`smoke` fails with no response.** Confirm nothing else writes to stdout in the
  server path; the binary must log diagnostics to stderr only.

## Last verified

- 2026-12-01 · Go 1.27.4 · macOS 15 arm64 · clean checkout of
  `feature/m0-foundation` (verified during GLM-04; see the backlog entry for evidence)
