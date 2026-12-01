# Coding standards

These project rules adapt Eu-Prosper Engineering's development workflow and
Go guidance, checked against kit revision
`4f4dc1c04a7196e89a9112f0fe3e3ab87916cd31-dirty-f707b8b105` on 2026-12-01.
For general Go conventions, follow the surrounding code and the
[Go code review comments](https://go.dev/wiki/CodeReviewComments).

## Development workflow

- Simplified Gitflow: short-lived `feature/<topic>` branches, rebased onto the
  integration branch `main`, merged via merge requests. No merge commits from
  feature work; linear history on `main`.
- Work in small behavior slices; each commit passes `mise run check && mise run
  test`. Commits are the change's checkpoints — keep them reviewable and
  revertible.
- Consequential, hard-to-reverse decisions get an ADR
  ([format](arc42/adr/0001-first-supported-profile.md)) and are indexed from
  arc42 §9. Existing ADRs are not edited after acceptance.

## Go rules

- **Configuration and bootstrap.** Bind environment/config inputs into typed
  structs, validate them once at startup, and pass resolved settings to
  constructors. No scattered `os.Getenv` or ad-hoc flag parsing outside the
  entry point; the process owns its wiring and lifecycle (context cancellation,
  graceful shutdown).
- **Boundaries.** Keep the MCP surface (tools/resources/prompts), the policy
  engine, the GitLab client and the Git worker as separate packages with
  explicit interfaces. Choose the smallest useful module change; trace real
  consumers before introducing a seam.
- **Interfaces and lifetime.** Define small interfaces near their consumers
  when there is a real substitution need. Pass the request context through MCP,
  HTTP, and Git calls. The owner of each goroutine or subprocess provides a
  deadline or cancellation path and accounts for cleanup on failure.
- **Input validation.** Validate at the real boundary (tool inputs, config
  files, GitLab responses): distinguish omitted from zero, bound sizes, and
  return structured errors instead of panics. Untrusted content (GitLab diffs,
  comments, template text, branch names) is length-bounded and never executed.
- **Fail closed.** Security checks (project allowlists, capabilities, approvals,
  egress) reject on unknown evidence. Never widen GitLab permissions.
- **Credential hygiene.** Load credentials separately from policy and use
  redacted diagnostics. Treat malformed credential configuration as sensitive.
  Name the field in errors and omit its submitted value. Keep credentials out
  of tool payloads, previews and fixtures.
- **Errors and retries.** Preserve causes with `%w` where callers classify them
  using `errors.Is` or `errors.As`. Return sanitized tool errors and send
  diagnostic output to stderr. Reconcile an uncertain write outcome before
  repeating an operation that can create a second effect.
- **Go version.** The toolchain is pinned in `mise.toml`; do not require a newer
  language version in package code without updating the pin.

## Testing rules

- Table-driven unit tests next to the package; test exported behavior, not
  internals. One strong owner proof per behavior; no duplicate near-copies.
- Network behavior is tested against `httptest` servers (transport, headers,
  paging, denial paths). No live GitLab in unit tests; live validation belongs
  to runbooks.
- Include the denial cases with the happy path: expired, stale, unauthorized,
  oversized. Security code without denial tests is unfinished.
- Prove behavior through the boundary the user crosses. For write readiness,
  check the running server's tool registration, the separate operator process,
  and the Git executable and permissions in the supported launch profile as
  applicable. Record fixture proof and deployment qualification independently.
- Race detector is on (`mise run test`); avoid goroutine leaks in tests —
  cancel contexts and close sessions.

## Documentation rules

- Follow the arc42 layout and diagram conventions in
  [docs/README.md](README.md#document-ownership-and-conventions); user-visible
  behavior changes update arc42, runbooks and backlog acceptance evidence in
  the same change.
- Docs links and diagram embeds are enforced by `mise run check`; Markdown is
  the record, Mermaid `.mmd` files the editable diagram sources.
- Examples and fixtures use synthetic placeholders (`gitlab-mcp-sandbox`,
  `release/18.6`), never real hostnames, tokens or organization policy.

## Where the rules are enforced

| Rule | Enforcement |
| --- | --- |
| Formatting, vet, docs links, diagram sync, shared skill paths | `mise run check` (CI) |
| Behavior + denial paths | `mise run test` (CI) |
| Advisories | `mise run advisories` + Dependabot (CI) |
| Judgment calls (boundaries, validation quality) | human + agent review per [AGENTS.md](../AGENTS.md) |
