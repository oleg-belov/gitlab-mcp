# ADR-0001 · First supported profile

- **Task:** GLM-01 · Decide the first supported profile
- **Status:** Accepted (decisions below are *proposed targets* until the matching qualification evidence is recorded in the *Verified* column)
- **Decided:** 2026-12-01 · **Owner:** Project maintainer

## Decision

We build the first supported profile around the following concrete choices. Every
entry marked **unqualified** must gain its qualification evidence (client version,
environment, observed outcome) in the task named in the row before the profile is
declared supported. Nothing in this record depends on privileged information; all
fixtures and examples use synthetic names.

| Area | Decision | Verified |
| --- | --- | --- |
| Public source host | GitHub, repository `gitlab-mcp/gitlab-mcp` (organization name provisional — confirm with the repository owner before publishing, see ADR-0003) | — |
| Go module path | `github.com/gitlab-mcp/gitlab-mcp` (renaming later requires a coordinated update of `go.mod`, imports, docs and CI) | — |
| MCP client (qualification) | Claude Code CLI, current stable 2.x line; record the exact patch version at qualification time (GLM-10, GLM-14) | — |
| MCP client (secondary) | Claude Desktop — **unqualified**, treated as read-only until GLM-10 qualifies its confirmation surface | — |
| Self-managed GitLab | GitLab CE 18.x (proposed: latest 18.6 patch), disposable project `gitlab-mcp-sandbox` recreated per qualification run | — |
| Standalone binary runtime | macOS 15+ arm64 (development host) and linux/amd64; **read-only only** | — |
| Docker runtime (write qualification) | Docker Engine 29.x on linux/amd64 and linux/arm64; the qualified launch profile from GLM-09 is the only path that may enable writes | — |
| MCP transport | stdio only for the first release | — |
| Approval channel | Client tool-call consent is **not** evidence of a confirmed write. Until GLM-10 qualifies a channel, every client stays read-only. Fallback channel to qualify: operator-only CLI command (`gitlab-mcp approve`) run outside the agent's tools and execution context | GLM-10 |
| Branch handoff (M2) | Remote-only. The operator pushes a branch with their own Git tooling; the server only fetches. Local-commit import is GLM-17 (follow-on), not part of the first release | — |

## Minimum credential and project model

One dedicated GitLab identity per enabled profile, never a human's personal account.
Tokens are profile-scoped: the read profile's token must not carry write scope, so a
regressed client cannot write even with a bypassed capability check.

| Capability | GitLab role (minimum) | Token scopes | Used by |
| --- | --- | --- | --- |
| Review reads | Guest | `read_api`, `read_repository` | GLM-08 tools |
| MR discussions/comments | Reporter | `api` | GLM-11 |
| Contributor writes (branch, rebase, MR) | Developer | `api`, `write_repository` | GLM-11, GLM-12 |

Token introspection via `GET /api/v4/personal_access_tokens/self` is assumed available
on GitLab 18.x for personal access tokens. When introspection is unavailable or fails,
reads stay available through the allowlisted endpoints (successful GitLab
authentication/authorization is still required) and writes are disabled — GLM-07 owns
that rule and its enforcement.

## Workflow contract (remote-only handoff)

1. **Feature work.** The operator creates a short-lived feature branch with their own
   Git tooling and pushes it to GitLab. Only then does the MCP server fetch it. The MR,
   compare and rebase target the integration branch `main` (configurable default).
2. **Release stabilization / hotfix.** For a versioned fix, the operator pushes a fix
   branch and the server targets the active `release/<semver>` branch, selected in the
   organization policy or per request when project policy permits.
3. **Same target everywhere.** The selected target is reused unchanged for MR creation,
   diff/compare and rebase.
4. **Boundary with GitLab protections.** Organization rules may be *stricter* than
   GitLab (fewer allowed operations, more approvals) but never bypass GitLab protected
   branches, role checks or token scopes. A server-side allowance can never widen a
   GitLab-side restriction; a GitLab denial is surfaced as a denial.

## Client confirmation evidence — what GLM-10 must qualify

The qualification client must prove, on its exact recorded version:

1. **Preview fidelity.** The client displays a server-generated preview of the staged
   write (operation, project, source/target, payload digest, policy revision) verbatim
   before any request is sent.
2. **Binding.** The confirmation event can be bound to that preview (a confirmation
   cannot be replayed for a different payload, policy revision or state) and to the
   operator session.
3. **Context separation.** The confirmation is issued by the human through a surface
   the agent's tools cannot reach; generic tool-call consent alone is not sufficient
   and leaves the client read-only.
4. **Races and expiry.** Two valid confirmations for one staged change cause exactly
   one write; expired or stale confirmations cause zero writes; a lost response is
   reconcilable via the runbook check (GLM-14 documents the GitLab-side lookup).

If the client cannot demonstrate 1–3, the independent operator-only CLI channel
becomes the qualification path and that client is recorded read-only.

## Organization override fixture

The first organization override fixture (delivered with GLM-15 under
`examples/config/`) changes exactly two things against the base example:

- **Target change:** the sandbox project's MR/compare/rebase target moves from the
  integration branch `main` to the active release branch `release/18.6`.
- **Template change:** the MR template reference moves from the repository default
  `.gitlab/merge_request_templates/Default.md` to the organization-provided
  `templates/security-review.md`.

The fixture proves precedence: project override > organization policy > defaults, for
both target resolution and template selection.

## Consequences

- GLM-04 pins the module path above; renaming later is a coordinated, breaking change.
- GLM-10 gates every write capability; until it closes, packaging (GLM-16) must keep
  the standalone binary read-only even when write-scope credentials are present.
- CI (GLM-04) needs no GitLab secrets and no private Engineering access, matching the
  public GitHub host choice.
- Exact versions recorded in *Verified* are environment evidence, not source-control
  inputs; they are re-recorded per qualification run in the runbooks (GLM-14).
