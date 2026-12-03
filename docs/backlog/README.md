# GitLab MCP backlog

Build a public, Apache-2.0-licensed Go MCP server for self-managed GitLab. Its default workflow is a simplified, version-oriented Gitflow with rebasing. Organizations can deploy the same server as a standalone Go binary or a Docker image and supply their own project rules and workflow templates.

The workspace started empty. All tasks are open and role owners are proposed. Start with GLM-01 to identify the first client, GitLab release and runtime. The first product milestone is read-only review over local stdio. The first write-capable profile is a qualified Docker deployment working from branches already pushed to GitLab.

## Proposed workflow and operator setup

- **Default Gitflow.** Use one protected integration branch such as `main` or `master` and short-lived feature branches. Work normally targets the integration branch. For release stabilization or a hotfix, the operator can select a version and target its active `release/<version>` branch when project policy permits it. Use the same selected target for the MR, diff and rebase. Treat semantic version naming and release branch conventions as configurable defaults.
- **Organization rules.** An operator provides a schema-versioned configuration file at startup. It selects permitted projects, branch patterns, target and version rules, available operations, approval requirements that can be stricter than the server baseline, and references to MR and review templates. Project overrides have explicit precedence. The server enforces structured rules at execution. Organization-provided workflow steps guide the client through supported operations via MCP resources or prompts. GitLab permissions and server approval checks apply to each action.
- **Deployment.** A supported MCP client starts the binary directly or starts that same binary inside Docker over stdio. Both use the same configuration, secret inputs and read tools. An operator can validate the configuration before connecting to GitLab and check what policy a project will use. The standalone profile launches in read-only mode. Docker is the first candidate for writes, with network enforcement and human approval verified separately on the actual deployment.

## Delivery gates

| Milestone | Tasks | Evidence to close |
| --- | --- | --- |
| [M0 · Public project foundation](#m0--public-project-foundation) | GLM-01–05 | An outside contributor can build and run the checks from a clean checkout. The repository explains how to contribute, where project knowledge lives, and which Engineering workflows maintainers use. |
| [M1 · Read-only review](#m1--read-only-review) | GLM-06–09, GLM-15–16 | A named MCP client uses the binary and Docker launch paths with the same organization config and a dedicated read identity. Both can read branches, diffs, MR threads and a template from a disposable GitLab project. Authorized reads work when token introspection is unavailable. Verify the GitLab egress boundary on the Docker profile. |
| [M2 · Approved contributor workflow](#m2--approved-contributor-workflow) | GLM-10–14 | A maintainer uses the qualified Docker profile to fetch, rebase and publish an updated branch already on GitLab, then exercises approved MR and discussion writes. A second organization profile changes the workflow using configuration alone. Denied, expired and stale writes leave GitLab unchanged. |
| [Follow-on · Publish local commits](#follow-on--publish-local-commits) | GLM-17 | An operator hands off a specific local commit through a qualified, scoped import and approves its first push to an allowed feature branch. |
| [Follow-on · Shared HTTPS review](#follow-on--shared-https-review) | GLM-18 | A qualified organization gateway exposes read tools using a server token or authenticated user delegation. |
| [Follow-on · Local Keychain approval](#follow-on--local-keychain-approval) | GLM-19 | A local MCP client reviews one GitLab project after native Keychain confirmation. |
| [Follow-on · Config-first policy](#follow-on--config-first-policy) | CFG-01–07 | A v2 config drives a review launch path with identical resolved behavior in YAML and JSON (CFG-03), `init`/`validate`/`doctor` report schema, profile, credential source and provenance (CFG-04), the shared read-only pilot is qualified with rollback evidence (CFG-06); CFG-05 is superseded by the single-format decision. |

## M0 · Public project foundation

### GLM-01 · Decide the first supported profile

**Owner:** Project maintainer. **Depends on:** None.

- **Work.** Name the public source host and module path, MCP client and version, self-managed GitLab version and test project, and OS and Docker runtime for write qualification. Record the minimum credential and project model. Verify early whether the client supports confirmation of a server-generated preview that can be bound to the staged action and policy revision. If the client cannot provide that evidence, choose an independent operator channel for qualification or record the client as read-only. Confirm remote-only branch handoff for M2, target selection for feature and release work, and the boundary between organization rules and GitLab protections.
- **Acceptance.** The profile matrix names concrete versions, supported or unqualified approval paths, and minimum credentials for reads, comments and contributor writes. Record how the selected client proves confirmation, or exactly what GLM-10 must qualify. The workflow shows how an operator pushes a branch with their own Git tooling before the MCP server fetches it, how a feature targets the integration branch, and how a fix targets an active release. An organization override fixture changes at least one target and template.
- **Evidence (2026-12-01, `feature/m0-foundation`).** [ADR-0001](../arc42/adr/0001-first-supported-profile.md) records the matrix: GitHub + `github.com/gitlab-mcp/gitlab-mcp` (org name provisional pending owner confirmation), Claude Code CLI as qualification client, GitLab CE 18.x, Docker Engine 29.x for write qualification, remote-only handoff, credential model per capability, and the four-part confirmation contract GLM-10 must qualify. All *Verified* columns are still open — qualification evidence is due from GLM-09/10/14. The override fixture target/template pair is specified; the fixture file itself ships with GLM-15.

### GLM-02 · Establish the documentation map and architecture

**Owner:** Architecture maintainer. **Depends on:** GLM-01.

- **Work.** Add `docs/README.md` as the map, `docs/arc42/README.md` with all 12 numbered areas, and `docs/runbooks/README.md` linking the initial local validation procedure. Link this backlog as the work-selection index. Keep consequential ADRs under `docs/arc42/adr/` and index them from section 9. Put editable Mermaid C4 context and container views under `docs/arc42/diagrams/`. Add a sequence for approval and rebase, a deployment view for the binary and Docker launch paths, and links to the maintained organization configuration reference as those mechanisms land.
- **Acceptance.** The map reaches the canonical records. The C4 views identify the operator, MCP host, Go process, GitLab, and relevant trust boundaries. The architecture distinguishes proposed and verified behavior. Installable Engineering structural checks, documentation links and the intended Mermaid renderer pass for the records delivered.
- **Evidence (2026-12-01, `feature/m0-foundation`).** `docs/README.md` (map), `docs/arc42/README.md` (12 areas, Proposed-vs-Verified vocabulary), 4 editable Mermaid views (context, container, approval/rebase sequence, deployment), `docs/runbooks/` with the local-validation procedure, ADR index in §9. Public structural checks live in `scripts/check-docs.sh` (`mise run check`): all relative links resolve and each diagram embed matches its `.mmd` source (negative-tested). Gap: the intended renderer (mermaid-cli) has not rendered the views yet — structural sync only; renderer evidence is optional M1 follow-up.
- **Documentation follow-up (2026-12-01).** The [arc42 record](../arc42/README.md) now maps components to source and describes the shared HTTPS, staged-write and rebase interactions. The five embedded diagrams rendered in Mermaid CLI and were visually checked. Deployment qualification evidence stays with the respective runtime tasks.

### GLM-03 · Add public licensing and contribution policies

**Owner:** Repository maintainer. **Depends on:** None for drafting. GLM-01 for host-specific routes.

- **Work.** Add the Apache 2.0 `LICENSE` and appropriate copyright and third-party notices, with `NOTICE` where required. Draft the root `README.md`, `CONTRIBUTING.md`, project code of conduct and `SECURITY.md`. Cover setup, issue and change submission, review expectations, validation evidence and a maintained private vulnerability-reporting route. Confirm the copyright holder and reporting contact with the repository owner before publication. [Apache License 2.0](https://www.apache.org/licenses/LICENSE-2.0)
- **Acceptance.** The source and distribution licensing are consistent. An outside contributor can find the setup, checks, contribution process and reporting routes. Examples and fixtures use placeholders or synthetic data, and reused materials have documented permission and attribution.
- **Evidence (2026-12-01, `feature/m0-foundation`).** Apache-2.0 `LICENSE`, `NOTICE` (third-party: MCP Go SDK), root `README.md`, `CONTRIBUTING.md` (setup, issue/branch/rebase process, review expectations, evidence), Contributor Covenant 2.1 `CODE_OF_CONDUCT.md`, `SECURITY.md` with private reporting route, scope and design invariants. Gap: copyright holder and security contact are provisional pending repository-owner confirmation before publication (flagged in NOTICE, SECURITY, ADR-0001). All examples/fixtures use synthetic names.

### GLM-04 · Bootstrap Go, mise and CI

**Owner:** Go maintainer. **Depends on:** GLM-01.

- **Work.** Create the Go module and minimal `gitlab-mcp` stdio entry point. Pin a supported Go toolchain and required tool versions in `mise.toml`, and pin the official MCP Go SDK through `go.mod` and `go.sum`. Use `mise` as the shared command entry point for formatting, checks, tests and build. Wire the chosen host's CI to the same tasks and add dependency and advisory checks. Keep the initial fixture path free of live credentials. [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) · [mise tasks](https://mise.jdx.dev/tasks/)
- **Acceptance.** An outside contributor can run `mise install`, `mise run check`, `mise run test` and `mise run build` from a clean checkout. CI runs the same checks without private Engineering access or GitLab secrets, and a failing check fails CI. The built binary answers MCP discovery on stdout and advertises `2026-07-28` as its sole supported version.
- **Evidence (2026-12-01, `feature/m0-foundation`).** Module `github.com/gitlab-mcp/gitlab-mcp`, Go `1.27.4` + MCP Go SDK `v1.8.0` pinned via `go.mod`/`go.sum`; tasks in `mise.toml` (`check`, `test`, `build`, `smoke`, `advisories`). Executed on macOS 15 arm64, mise 2026.11.16: `mise install && mise run check && mise run test && mise run build && mise run smoke && mise run advisories` — all green; initialize exchange proven over in-memory transports (Go test) and against the real binary over stdio (`scripts/mcp-smoke.sh`; stdout carries exactly one protocol frame, diagnostics on stderr). CI: GitHub Actions runs the same mise tasks; Dependabot covers gomod + actions. Advisories: 0 called vulnerabilities; 1 uncalled module-level finding GO-2026-5024 (`x/sys/windows`, transitive via the SDK) — no action. Failing-check-fails-CI holds by construction (tasks exit non-zero); not yet observed on a real hosted run.

### GLM-05 · Adopt shared Engineering guidelines and skills

**Owner:** Engineering integration maintainer. **Depends on:** GLM-01. Coordinate task names with GLM-04.

- **Work.** Add a concise root `AGENTS.md` and public coding guidance covering project commands, documentation owners and review expectations. Derive project rules from Eu-Prosper Engineering's development workflow, coding standards, Go topics and documentation standard. Use the installed skills for wiki upkeep, writing, review and testing where applicable. Provide optional kit onboarding and `doctor` instructions for maintainers with access. If project registration is needed, scope that change in Engineering and use its supported profile and wrapper. Keep public instructions self-contained and publish only material cleared for redistribution.
- **Acceptance.** A clean checkout with no Engineering credentials or installed skills can follow the public instructions and complete the full contributor check path. A maintainer with the kit can find the applicable skills and run the documented setup check. Record the Engineering revision used. Any distributed skill has a source, version and license.
- **Evidence.** [Project skills](../../AGENTS.md#project-skills) cover Go development and review and ship under the repository license. Codex and Claude Code use the same skill sources. The [Go standards](../coding-standards.md) record the Engineering kit revision used. Public contributors and GitHub Actions run `mise run ci` from the repository's pinned setup. The local Codex discovery check listed both skills and the structural check verified both Claude Code links.

## M1 · Read-only review

### GLM-15 · Load and validate organization workflow policy

**Owner:** Go runtime maintainer. **Depends on:** GLM-01, GLM-04.

- **Work.** Define one schema-versioned, operator-owned config file and a validation command that runs without GitLab access. Use typed policy for project allowlists, branch classes and version targets, permitted operations, required approvals, and template or prompt references. Resolve settings once at startup with explicit precedence for defaults, organization policy and permitted project overrides. Reject unknown keys, unsupported schema versions and conflicting targets. Load secrets separately. Expose a redacted effective policy summary and a policy revision for approvals and support. Publish a sample config, an override example, and a reference with upgrade and rollback steps.
- **Acceptance.** Starting the same binary with two valid files yields predictable differences in effective branches, templates and permitted actions. A malformed file or conflicting rule fails preflight with a useful error. A project override, repository document or tool argument cannot expand the configured project allowlist, operator-approved operations or mandatory approval rules. Updating policy takes effect at restart and invalidates outstanding approvals.
- **Evidence (2026-12-01, `feature/m1-read-only-review`).** `internal/config`: strict YAML decode (unknown keys rejected), schema-version gate (only 1), origin/proxy/tokenEnv validation, project allowlist, branch/template path validation, target-conflict rejection (default/release target must be in the permitted list), narrowing-only precedence (project `permittedOperations` expanding the org baseline rejected; approvals may only increase), policy revision digest stable across cosmetic edits and moved by semantic ones, redacted summary + render (`validate` reports whether the token env var is set, never its value). Preflight CLI: `gitlab-mcp validate --config …` runs with no GitLab access. Sample config + ADR-0001 override fixture shipped under `examples/config/` and kept loadable by tests (`TestOverrideFixtureChangesTargetAndTemplate`). Reference with upgrade/rollback: `docs/config/reference.md`. Gap: tool-level binding of policy into MR/rebase target selection lands with GLM-10–12; config-side resolution (`ResolveTarget`) is implemented and tested.

### GLM-06 · Build the GitLab HTTPS boundary

**Owner:** Go runtime maintainer. **Depends on:** GLM-15 for startup integration.

- **Work.** Implement typed startup configuration and a bounded GitLab REST client derived from the operator-configured HTTPS origin and, where supported, a deployment path prefix. Support an internal CA with certificate and hostname verification. Use typed request fields, operation-owned endpoint paths, no redirects, deliberate proxy configuration, timeouts, cancellation, bounded results and redacted errors. Allow the operator's intended internal GitLab route and document the supported address and DNS policy.
- **Acceptance.** Transport tests prove the expected origin, custom CA, path handling and paging. Off-origin destinations, redirects, invalid certificates, invalid configuration and unapproved proxy routes are rejected. Error and startup output contain no credentials.
- **Evidence (2026-12-01, `feature/m1-read-only-review`).** `internal/gitlab`: origin-pinned client (https only, query/fragment rejected), optional path prefix (transport-tested `/gitlab/api/v4/...`), internal-CA bundles (untrusted/wrong/fresh-unrelated CA all rejected, hostname verification never disabled), redirects rejected as off-origin escapes, deliberate-proxy-only (`HTTP(S)_PROXY` env ignored — tested; explicit `gitlab.proxy` wired from policy), typed request fields with operation-owned paths (query values proven unable to alter the endpoint), timeouts + cancellation (tested), bounded paging with truncation flag, bounded response bodies, typed `APIError` (NotFound/Unauthorized/Forbidden) with length-capped GitLab messages, token only ever sent as a header — redaction asserted in error paths. All transport checks run against `httptest` TLS servers, no live GitLab.

### GLM-07 · Enforce dedicated identity and per-project capabilities

**Owner:** GitLab integration maintainer. **Depends on:** GLM-01, GLM-06, GLM-15.

- **Work.** Provision a dedicated test identity with the minimum role and scope for each enabled profile. Derive effective capabilities from organization and project policy, verified identity, available token scope, GitLab project role and ref policy. Check introspection for each supported token type and GitLab release. When introspection is unavailable, keep configured reads available through allowlisted endpoints subject to successful GitLab authentication and authorization. Disable writes whenever required permission evidence is unknown or stale. Publish effective capabilities and enforce them again at execution. [Project access tokens](https://docs.gitlab.com/user/project/settings/project_access_tokens/) · [Token introspection API](https://docs.gitlab.com/api/personal_access_tokens/)
- **Acceptance.** An operator can see which actions are available per project and why. An authorized read succeeds with introspection unavailable, with write tools unavailable even by direct invocation. Expired credentials and GitLab read denials still fail. Out-of-allowlist projects, insufficient scope or role for writes, and protected-ref denials produce safe results.
- **Evidence (2026-12-01, `feature/m1-read-only-review`).** `internal/capabilities`: gate derives per-action decisions from policy + verified identity + token introspection + GitLab role with recorded reasons. Executed checks: full evidence grants all ops; **introspection unavailable keeps reads working and disables writes** (error names the rule); GitLab-rejected credentials (401) deny everything; expired/revoked tokens fail with the expiry/revocation reason; `read_api` scope cannot write; Reporter role cannot push but may comment; policy denials win over strong evidence; out-of-allowlist projects fail; stale evidence (beyond 15 min TTL) is re-verified before execution — a revocation taking effect mid-session is caught; GitLab read denials fail safely. Operator visibility: `get_capabilities` tool + `Gate.Describe` report per action with reason. Gap: enforcement is unit/transport-level only; role/scope profiles against a real GitLab release are recorded by GLM-14.

### GLM-08 · Deliver review reads and template resources

**Owner:** MCP integration maintainer. **Depends on:** GLM-06, GLM-07.

- **Work.** Expose branch and compare reads, MR details and diff versions, discussions and resolution status. Resolve workflow comparisons against the same configured target used by MR creation and rebase. Expose operator-selected repository MR templates and contribution guidance as MCP resources at a named ref, preserving revision provenance. Bound pagination and output, surface truncated diffs and treat repo and MR content as untrusted data. Keep local Git fetch in GLM-12.
- **Acceptance.** A real MCP client discovers and calls the read tools against a disposable repository. A reviewer can identify the exact base/head under review, unresolved threads and the template used. Missing templates, stale refs, large diffs, unreadable projects and incomplete results are distinguishable.
- **Evidence (2026-12-01, `feature/m1-read-only-review`).** `internal/tools`: nine read tools registered on the MCP server (get_branch, list_branches, compare, get_merge_request, list_mr_versions, get_mr_diff, list_mr_discussions, get_mr_template, get_capabilities) plus an MR-template resource template (`gitlab://templates/{project}/mr`). A real MCP client exchange (SDK in-memory transport) discovers all tools and reads templates. Compare resolves the target through the same policy resolution used by MR/rebase (default target resolved and echoed; non-permitted targets refused). MR detail surfaces exact base/head (`diff_refs`); discussions expose resolvable/resolved/resolved_by and inline anchors (file + line). Untrusted-data discipline: diff budget (256 KiB total / 64 KiB per file) with per-file and result-level truncation flags, clipped text fields, bounded paging. Missing template vs unreadable project vs stale ref vs missing MR produce distinct errors. Served wired at startup; no policy configured → zero tools. Gap: exercised against a disposable real GitLab project (M1 acceptance run) pending — client-level exchange verified via the SDK client over stdio-shape transport; live instance evidence is GLM-14.

### GLM-09 · Verify GitLab-only runtime egress

**Owner:** Runtime security maintainer. **Depends on:** GLM-01, GLM-06.

- **Work.** Qualify the Docker launch profile on the runtime selected in GLM-01. Layer process-level network restrictions over the Go origin policy so the process and Git children can reach the configured GitLab service through the approved path. Document required DNS and proxy infrastructure and limit writable storage to the managed workspace. Tie write enablement to the operator-controlled launch path that establishes these controls. Treat standalone writes as a separate platform qualification requiring equivalent enforcement.
- **Acceptance.** Tests on the actual Docker launch profile show a successful GitLab request and denied connections to an unapproved hostname and a direct unapproved IP, including from a test child process. Starting the image without the qualified network controls leaves writes disabled. Record the runtime, network rules and observed outcomes in the runbook and deployment view. Re-run the checks through native Git before qualifying Git writes.
- **Evidence (2026-12-01, `feature/m1-read-only-review`).** Stage B executed on the local runtime (Docker 29.6.2, macOS 15 arm64): `scripts/verify-egress.sh` proves the network-boundary shape — in-network approved path reachable (B1), unapproved hostname denied (B2), direct unapproved IP denied (B3), and a `sh`-child wget denied equally (B4). Deliberate-proxy configuration added to policy (`gitlab.proxy`) and wired through the client for approved-path topologies that need one. Runbook `docs/runbooks/egress.md` records stage A (real GitLab deployment: approved-path read, native-git re-check, writes disabled without the qualified profile) — **stage A not yet executed**; it gates write qualification (GLM-10/12) and is the honest boundary of this milestone's evidence.

### GLM-16 · Package the standalone binary and Docker image

**Owner:** Release maintainer. **Depends on:** GLM-04, GLM-15 for packaging. GLM-08, GLM-09 for deployment acceptance.

- **Work.** Build the CLI and a Docker image from the same revision with the same stdio entry point. Provide example MCP client setup for invoking each. Document passing the same operator config, token and CA, mounting configuration read-only, and providing only the writable workspace needed by the selected profile. Use a pinned image version, a non-root runtime and the network controls from GLM-09. Document upgrade and rollback using an artifact version and matching configuration revision.
- **Acceptance.** An operator can start both packages with matching read-only settings and confirm the same build version, effective read policy and successful review read. Standalone stays read-only even with write credentials and policy. The runbook identifies the exact Docker launch profile that qualifies for writes once M2 passes. The image and build evidence contain no token or organization policy file.

## M2 · Approved contributor workflow
- **Evidence (2026-12-01, `feature/m1-read-only-review`).** `Dockerfile`: pinned `golang:1.27.4-alpine` builder → `gcr.io/distroless/static-debian12:nonroot`, same stdio entry point, image build excludes docs/scripts/fixtures (no policy file inside). Executed: `mise run docker-smoke` builds the image, checks `--version`, runs preflight validate from a **read-only** mount, and completes an MCP initialize handshake through the container. Baseline hardening documented in `docs/packaging.md` (`--read-only`, `--cap-drop ALL`, `no-new-privileges`, tmpfs, read-only config mount) with MCP client setup snippets for both launch paths and artifact-version + policy-revision keyed upgrade/rollback. Gaps: release versioning/checksums land with GLM-14; the write-capable profile stays disabled until GLM-09 stage A and GLM-10 qualify.

### GLM-10 · Enforce human approval for remote writes

**Owner:** MCP integration maintainer. **Depends on:** GLM-01, GLM-07, GLM-08.

- **Work.** Put remote writes behind one enforcement path. Show the operator the exact staged change and bind approval to the operator, session, project, operation, payload, policy revision, relevant state and expiry. Qualify the host confirmation selected in GLM-01. If the client only offers basic tool-call consent, use an independently authenticated operator-only channel outside the agent's tools and execution context, or keep that client read-only. Recheck policy, permissions and current state before execution. Record sanitized outcomes and define reconciliation after a timeout with unknown outcome.
- **Acceptance.** The named client version and approval channel demonstrate the exact preview, human confirmation and a single resulting write, including when valid confirmations race. Rejection, expiry, replay, payload edits, policy changes, stale state and attempts to confirm from the agent context cause zero additional writes. A client offering generic tool consent alone has no write route. The runbook shows how to check for a write GitLab accepted before its response was lost.
- **Evidence (2026-12-01, `feature/m2-approved-writes`; amended 2026-12-01 after review).** `internal/approval`: single enforcement path — staged previews bound to session, project, operation, canonical payload digest, policy revision and state digest, with single-use consume. Executed checks: approve→execute lands exactly once; **16-goroutine confirmation race produces exactly one write**; replay refused (`already executed`); unapproved consume refused; payload edits detected (canonical digest survives struct-vs-map serialization differences); policy-revision change between staging and approval invalidates the request; expiry (TTL 15 min) refuses both late approval and late consumption; wrong session/project/operation/state each refuse with the audit reason and leave the binding unexecuted; **the ledger is transactional across processes** — every operation takes an exclusive flock, reloads from disk and saves before deciding, proven by a separate-process approval test (real child process), a two-handle server/CLI test and concurrent staging across handles that loses no binding; a corrupt store fails closed. Operator-only channel implemented as `gitlab-mcp approve --store … --id … --operator … --policy-revision …` (outside the agent's tools; matches the ADR-0001 fallback) and records the approving shell's OS identity alongside the operator-supplied name. Gap: qualification with the named client version and the confirmation surface (preview fidelity, context separation, lost-response reconciliation) remains GLM-14/10 runtime evidence — the client-consent path was NOT qualified, so writes stay disabled unless the operator launches with `--approval-store` **and** `--enable-writes` (the double-opt-in attestation of the qualified launch profile; either flag alone refuses to start).

### GLM-11 · Implement MR and discussion writes

**Owner:** GitLab integration maintainer. **Depends on:** GLM-08, GLM-10.

- **Work.** Implement creation and edits of MRs, including title, description and explicitly supported metadata, and inline comments, replies and resolution as narrow operations. Resolve and validate the MR target with the same project policy used by compare and rebase. Anchor inline comments to the reviewed diff version and correct file/line side. Let a user verify a change against the current MR head, approve a reply, and explicitly choose whether to resolve the thread. Define recovery if a reply succeeds and resolution fails. [Merge requests API](https://docs.gitlab.com/api/merge_requests/) · [Discussions API](https://docs.gitlab.com/api/discussions/)
- **Acceptance.** A disposable GitLab project shows the exact approved MR change, an inline comment at the intended location and a verified reply. A stale diff prevents posting at the wrong location. A partial reply-and-resolve failure is reported and can be recovered without a duplicate reply.
- **Evidence (2026-12-01, `feature/m2-approved-writes`; amended 2026-12-01 after review).** `internal/tools` write tools: `stage_create_mr`, `stage_update_mr`, `stage_add_discussion`, `stage_reply`, `stage_resolve_thread` + single `execute_write` (payload re-presented verbatim; server recomputes state from fresh GitLab reads before consuming the approval). Executed checks against a stateful fake GitLab: approved MR creation lands exactly once with policy-resolved target echoed in the preview; staging performs no write; unapproved and unknown requests write nothing; tampered payloads write nothing; **a moved MR head between staging and execution refuses an inline discussion with zero writes** (the stale-diff rule); **the create-MR binding covers the exact source and target commit IDs — a source or target branch that moves after approval refuses with zero writes, and the preview surfaces the approved commits**; reply→resolve with a GitLab-side resolve failure is reported honestly (`failed after approval`), re-staging the resolve alone recovers without duplicating the reply; reads-only projects cannot stage writes. Policy capability checks re-run before every stage and execute. Gap: verification against a disposable real GitLab project (exact approved MR change, anchored comment location) remains runtime evidence for GLM-14.

### GLM-12 · Implement bounded branch fetch, push and rebase

**Owner:** Git workflow maintainer. **Depends on:** GLM-07, GLM-09, GLM-10, GLM-16 for deployment acceptance.

- **Work.** Fetch an already-pushed source branch and its policy-selected integration or release target from the configured GitLab remote into an isolated workspace. The operator uses their own Git tooling for the initial push. Use Git-native ref validation, fixed argument shapes, a fixed HTTPS remote and constrained Git config and credential handling. Bind the preview to exact source, target and rebased commits. Recheck the target before publication and require an explicit lease against the approved source head when publishing back to the feature branch. Surface conflicts for operator resolution. Treat the GitLab MR rebase API as a candidate only if it can preserve approval and concurrency guarantees. [GitLab rebase API](https://docs.gitlab.com/api/merge_requests/#rebase-a-merge-request)
- **Acceptance.** On the qualified Docker profile, the server fetches and rebases an already-pushed feature branch onto its integration branch and an already-pushed release fix onto its versioned target, with no host repository mount. Each uses the same target as its MR. A missing remote source explains how to push it first. A stale target detected before publication requires a new preview, a competing source update fails the lease, and a conflicting rebase or protected-branch denial leaves GitLab unchanged. The Git child process passes the egress checks. If using GitLab's asynchronous rebase, verify the completed outcome separately from request acceptance.
- **Evidence (2026-12-01, `feature/m2-approved-writes`).** `internal/gitwork`: fixed remote, refs validated via `git check-ref-format`, hooks disabled on every invocation (untrusted content never executes), credentials only via a workspace credential-helper script reading the token env var (never in args/URLs/logs). `rebase_publish` staged through the approval flow: the preview binds exact source/target/rebased heads; execute re-fetches and re-verifies both heads before consuming, re-rebases, and publishes with `--force-with-lease` against the approved source head (target-branch publication leases the target head). Executed checks with real local git: exact head binding; missing remote source explains the push-first handoff; clean rebase publishes target+source commits; **conflict aborts the rebase and stages nothing**; **a competing source push after approval fails the publish (state digest / lease)** with the remote tip unchanged; a protected-branch denial surfaces as `GitLab denied the push` with the remote unchanged. Gaps: host-repository-free Docker qualification (GLM-09 stage A) and native-git egress re-check remain runtime evidence; the GitLab MR rebase API was not used (git-native preserves approval + concurrency guarantees).

- **Local workday evidence (2026-12-03).** A Docker fixture used Git 2.49.1,
  authenticated HTTPS, and MCP to rebase an open MR onto its `master` target
  in the session's bare repository. A conflict stopped staging. An unapproved
  request and a moved target left the source unchanged. An update during the
  push won the source lease, and a fresh approval published the exact previewed
  commit with the target in its history. Live GitLab, the release target path,
  and deployment egress qualification remain open.

### GLM-13 · Package the MR workflow skills and prompts

**Owner:** Agent workflow maintainer. **Depends on:** GLM-05, GLM-08 for drafting. GLM-10–12 for mutation examples.

- **Work.** Ship default workflows for opening or updating an MR, reviewing an MR, and verifying a review comment. Let operators select their own MR templates and workflow instructions through the organization configuration. Provide an example that inserts an organization-specific review step or changes the evidence required in the MR draft. Teach agents to read the effective workflow and template, use the policy-resolved target and compare, include architecture and test evidence, write severity-ranked actionable comments, and show the requested approval. Reuse applicable Engineering review, PR-writing and wiki guidance through GLM-05. Link editable workflow sources from `AGENTS.md` and MCP prompts where the chosen client supports them.
- **Acceptance.** A second agent uses both the default and an organization-customized workflow to produce a complete MR description, grounded review notes and a verification reply tied to the current commit. A review uses the MR description, versioned diff and prior open and resolved threads to avoid duplicate findings. The changed template and instructions take effect while the host still presents the exact write for approval and the server enforces it.
- **Evidence (2026-12-01, `feature/m2-approved-writes`).** `internal/tools/prompts.go`: three default MCP prompts — `open_or_update_mr`, `review_mr`, `verify_review_comment` — teaching policy-target resolution, template reading via `get_mr_template`, diff grounding via `compare`/`get_mr_diff`, severity-ranked anchored findings ([P0..P3] with reachable condition + consequence, questions marked as questions), approval-preview discipline, and the reply-vs-resolve separation. Operator customization through configuration only: `workflow.reviewPrompt` is fetched from the project repository and prepended as authoritative instructions. Executed: a second agent (SDK client) discovers all three prompts; `open_or_update_mr` output names the policy target and the org review step end to end; missing arguments fail cleanly. Example org workflow (risk-matrix step, overridden evidence requirements) at `examples/workflow/review.md`; editable sources linked from `AGENTS.md`. Gap: exercising both default and customized workflows in a real host session is GLM-14 runtime evidence.

- **Review workflow evidence (2026-12-02).** MCP client fixtures verify read-only tool annotations, the MR description, description and note truncation flags, and both discussion states. The review prompt instructs the reviewer to check earlier threads, qualify partial evidence, and report in chat unless asked to post. The local Docker image advertises the workflow during MCP initialization. In a fresh Codex CLI 0.163.0 session with the project-local review skill, a plain-language request with a live MR URL fetched the description, diff and discussions through MCP after native Keychain approval.

### GLM-14 · Exercise runbooks and qualify a release candidate

**Owner:** Release maintainer. **Depends on:** GLM-02 through GLM-13, GLM-15 and GLM-16 for the M2 candidate. Start the read-only runbook during M1.

- **Work.** Document installation, read-only CLI and qualified Docker startup, organization policy onboarding and rollback, token rotation, CA and egress configuration, approval and audit troubleshooting, GitLab branch handoff and rebase conflict recovery, and release and rollback under `docs/runbooks/`. Include commands, expected results, recovery steps and last verified environment. Build versioned artifacts and checksums for the supported platforms. Reconcile arc42, the C4 views and the backlog with the exercised release profile.
- **Acceptance.** A second operator follows the runbooks on a clean supported host, validates and applies an alternate organization policy and rolls it back. Record both artifact versions, policy revisions, client and GitLab versions, role and scope profiles, actual network enforcement, write and denial results, and remaining gaps. Report fixture, live GitLab and release-artifact checks separately. Public publishing and production enrollment require separate authorization.
- **Evidence (2026-12-02).** Local CI, the Compose examples, and the Linux
  first-push fixture passed. Trivy 0.76.0 reported seven high-severity package
  findings in the development container. A test rebuild with refreshed Alpine
  packages cleared the high and critical findings. Refresh and rescan the
  actual release artifact before distributing a container. Hosted CI, live
  write qualification, and a confirmed ownership and reporting route remain
  open.
- **Write qualification gap.** Verify that stored MR descriptions and comments
  cannot trigger GitLab Quick Actions outside the approved operation. The
  local patch tool rejects Quick Actions. The standard staged MR and
  discussion workflows still need the same boundary check.
  [GitLab Quick Actions](https://docs.gitlab.com/user/project/quick_actions/)

## Follow-on · Publish local commits

### GLM-17 · Import an operator-selected local commit for first push

**Owner:** Git workflow maintainer. **Depends on:** GLM-10, GLM-12, GLM-16.

- **Work.** Select a bounded operator-controlled handoff, such as a Git bundle produced from a named ref or a specifically mapped read-only repository input. Import the selected commit into the managed workspace. Apply the existing project, ref, approval and egress rules to the first push. Show the exact source commit and proposed remote branch in the approval preview and check that a branch created concurrently is not overwritten.
- **Acceptance.** An operator imports a commit that exists only locally and publishes it to an allowed feature branch using the supported launch profile. The operator's repository remains unchanged. An invalid import, substituted commit, stale approval or concurrently created branch prevents publication.

- **Evidence (2026-12-02).** The local publishing profile accepts a Git patch,
  prepares the exact commit on the fetched target, and stages the branch and
  merge request as one approved operation. A Linux Docker fixture exercised
  the MCP tools, authenticated Git over HTTPS, an actual remote ref update,
  and MR creation. An unapproved execution, an edited payload, and a replay
  performed no additional writes. A competing branch was preserved, and a
  description containing a GitLab quick action was refused during staging.
  A live Codex CLI 0.163.0 session obtained the credential from macOS Keychain
  and staged the patch against the current GitLab target. The preview expired
  without operator approval, so live publication remains open.
  [Operator runbook](../runbooks/local-review.md#publish-an-approved-patch)
- **Existing MR evidence (2026-12-02).** An isolated Linux MCP fixture pushed
  the original local commit SHA to an existing MR source branch over HTTPS and
  posted one separately approved reply. It rejected unapproved and replayed
  writes, a protected branch, a stale source head and a reply containing a
  quick action. The built image exposed the new tools in the publishing
  profile with `comment` enabled. Live mutations remain unverified.
  [Existing MR runbook](../runbooks/local-review.md#push-an-exact-commit-to-an-existing-merge-request)
- **Codex approval evidence (2026-12-02).** A production Docker build sent
  an exact staged reply to Codex CLI's app server via MCP elicitation. An
  isolated client fixture checked accept and decline. The MCP SDK fixture
  also checks cancellation, unsupported clients, edited payloads and
  replay. [Codex approval runbook](../runbooks/local-review.md#approve-in-codex)

## Follow-on · Shared HTTPS review

### GLM-18 · Serve shared HTTPS review with user credentials

**Owner** MCP integration maintainer. **Depends on** GLM-06–08.

- **Work.** Serve the read-only MCP backend over mutually authenticated HTTPS. Allow a configured server GitLab token or use the authenticated caller's separate GitLab token from the organization gateway per request. Document gateway identity verification and credential handling. [ADR-0002](../arc42/adr/0002-shared-https-credentials.md)
- **Acceptance.** A qualified gateway routes two authenticated users with different project permissions to the same backend. Reads reflect their respective GitLab permissions, missing credentials fail closed, and neither request enables write tools. Verify the gateway strips user-supplied credential headers and supplies credentials only from the configured user delegation flow.
- **Evidence.** Local MCP client and HTTPS fixtures cover mutual TLS, a credential changed between requests, project denials, missing credentials, server-token precedence and read-only tool registration. The built CLI started with no server token and completed a mutual-TLS initialize exchange. Live gateway and GitLab qualification remains open. [Operator runbook](../runbooks/shared-http.md)

## Follow-on · Local Keychain approval

### GLM-19 · Approve one local read-only session

**Owner** MCP integration maintainer. **Depends on** GLM-08 and GLM-16.

- **Work.** Request native macOS Keychain approval and pass the credential over
  a private input pipe to one Docker stdio connection. Verify project access
  and keep the token in memory for that read-only session.
  [ADR-0004](../arc42/adr/0004-local-keychain-read-approval.md)
- **Acceptance.** A named client lists branches from the selected project
  after Keychain confirmation. Denied approval never enables MCP. The
  credential stays out of command arguments, environment, MCP payloads and
  persistence. Expiry and disconnect end access.
  [Operator runbook](../runbooks/local-review.md)
- **Evidence (2026-12-01).** The built Docker image and Codex CLI 0.163.0
  completed a branch read against an HTTPS fixture using a synthetic token
  supplied through the launch pipe. Docker rejected an MCP frame without a
  credential and closed a session at a shortened deadline.
- **Evidence (2026-12-02).** Adding Project Read resolved the live GitLab
  project's `403 insufficient_granular_scope`. With a token supplied by Keychain,
  a Docker probe verified that GitLab accepted Project Read and Branch Read,
  and that the project response supplied neither membership level. The local
  profile accepts successful branch-read evidence for private or internal
  projects in this case. Codex CLI 0.163.0 and Docker 29.6.2 completed a live
  branch list after native Keychain approval. The response returned 200 branch
  names and the capability report listed read as the only allowed operation.
  Denying native Keychain access in a new connection stopped the server before
  the required MCP handshake.
- **Session duration evidence (2026-12-02).** Both Docker profiles used an
  eight-hour deadline with a TLS fixture and exited when the client
  disconnected. The duration stays at 15 minutes unless configured.
- **Workday evidence (2026-12-02).** A Docker Compose fixture initialized
  two independent MCP connections with one synthetic credential, denied
  another UID, rejected an approval from the closed connection, and
  disconnected at the fixed deadline. A live Keychain activation is pending.
  [Workday runbook](../runbooks/local-review.md#enable-one-workday)
- **Inline discussion evidence (2026-12-02).** An MCP client and TLS fixture
  exercised local publishing with client confirmation. The tool rejected a
  quick action, a declined preview, and changed diff refs before posting.
  It sent the approved body and exact text position once. Live GitLab
  verification remains open.
  [Inline discussion runbook](../runbooks/local-review.md#post-a-new-inline-discussion)
- **Protocol evidence (2026-12-03).** The Go MCP fixtures reject the old
  handshake and bind a native approval continuation to its original
  arguments and connection. Codex desktop and the Docker workday completed
  native accept and decline on MCP `2026-07-28`, and execution sent the
  approved inline comment once to the HTTPS fixture.
- **Explicit approval evidence (2026-12-03).** The bundled Codex app server
  (0.173.0-alpha.4.1) received the exact staged reply and required decision
  from the Docker publishing profile against an HTTPS fixture. An explicit
  approval returned the executable preview. An empty acceptance, a decline,
  and a Full Access session with approval policy `never` each denied staging.

## Follow-on · Config-first policy

The proposed PRD ticket IDs below come from the config, policy and setup PRD
(2026-12-03). The first two are delivered; the rest record the accepted scope.

### CFG-01 · Lock the config contract and compatibility fixtures

**Owner:** Go runtime maintainer. **Depends on:** None.

- **Work.** Document the v2 profiles, precedence, field schema and intentional
  limits in the configuration reference; ship equivalent YAML/JSON fixtures for
  the contract examples plus the legacy v1 fixtures, with an executable
  expected-decision matrix. No production behavior changes.
- **Acceptance.** The examples resolve to documented outcomes for inherited
  defaults, an added branch, explicit empty operations and an unlisted project;
  tests and fixtures distinguish v1 empty-list inheritance from v2 denial.
- **Evidence (2026-12-03, `feature/config-policy-v2`).**
  [docs/config/reference.md](../config/reference.md) gains the schema-v2
  section (profiles, fields, resolution and denial rules, the Example B
  decision matrix, deliberate v1→v2 differences, v2 revision semantics,
  fixture links). Fixtures: `examples/config/v2-minimal-local.yaml`,
  `examples/config/v2-shared-pilot.yaml` and its `.json` twin. Tests
  (`internal/config/v2_test.go`): `TestV2ExampleFixturesLoadAndDecide` proves
  the matrix from the shipped files in both formats (one shared revision);
  `TestV2EmptyOperationsDenyWhileV1Inherits` pins the empty-list difference.
  Gap: the examples are not yet launchable — profile wiring is CFG-03.
- **Addendum (2026-12-03, single-format decision).** The maintainer replaced
  the dual-schema plan: v2 is the only format. `organization.yaml` and
  `organization-override.yaml` are schema 2; the ADR-0001 override
  target+template contract is proven by `TestOverrideFixtureChangesTargetAndTemplate`,
  and the retired-v1 dispatch test was replaced by the migration-hint
  rejection test (`TestParseSingleSchema`). The empty-list difference is now
  v2-only behavior (`TestV2EmptyOperationsDeny`).
- **Addendum (2026-12-03, v1 accepted for migration).** The maintainer
  restored the PRD's dual-schema scope for this release: schema 2 stays
  canonical, and the deprecated schema 1 layout is parsed again for migration
  with its original semantics and revision (`internal/config/v1.go`), so an
  existing v1 deployment does not break on upgrade and the
  integrationBranch→targets.default hazard cannot hit an unchanged file. The
  v2 examples stay canonical; the migration guide documents the mapping
  (including `defaults.integrationBranch` → `policy.defaults.targets.default`,
  whose silent `main` fallback the guide now warns about).

### CFG-02 · Parse and resolve strict v2 YAML and JSON

**Owner:** Go runtime maintainer. **Depends on:** CFG-01.

- **Work.** Add schema dispatch, one typed normalized model, defensive
  validation, source provenance and a deterministic v2 revision. Keep the v1
  parser and resolver intact; bound parsing; emit path-specific, redacted
  errors.
- **Acceptance.** Equivalent YAML and JSON produce identical behavior and
  revision; semantic edits move the revision and cosmetic ones do not;
  unknown keys, duplicates, malformed refs, scalar type drift, nulls, wrong
  schema, prohibited YAML constructs and write operations under either v2
  profile fail; existing v1 tests pass unchanged.
- **Evidence (2026-12-03, `feature/config-policy-v2`).**
  `internal/config/v2.go`: `ParsePolicy`/`LoadPolicy` dispatch on
  schemaVersion — v1 to the untouched legacy parser, v2 to a strict node-tree
  walker, other versions rejected. `V2Effective` model with
  builtin/defaults/project provenance; `policy2-` revision over sorted sets.
  Executed: YAML/JSON equivalence incl. revision; 33-case rejection table
  (unknown/duplicate keys, multiple documents, aliases, merge keys, custom
  tags, nulls, type drift, wildcard paths, malformed refs, orphan workflow
  keys, and targeted write denial `…exceeds the shared-review profile; remove
  it. No write-enabled v2 profile is available`); origin errors redact
  embedded credentials; 256 KiB parse bound; `mise run check` and
  `mise run test` (race) green with the v1 test file untouched. Gaps:
  launch-path binding (CFG-03), CLI commands (CFG-04), migration preview
  (CFG-05).
- **Addendum (2026-12-03, single-format decision).** Maintainer decision:
  v2 replaces the retired v1 layout — one schema, one parser and one resolved
  model (`config.Parse`/`Load`); a v1 file is rejected with its rename list
  instead of being parsed. `profile: stdio` was added for the direct server,
  and `connection.tokenEnv`, `requiredApprovals` and
  `targets.releaseTarget` carry the launch-path settings. Write operations
  parse as ordinary policy; enforcement lives at the entry points, which now
  gate profile compatibility (stdio serve ↔ `stdio`, serve-http ↔
  `shared-review` and refuses write-enabled policies, local launcher ↔
  `local-review`). Executed: unified `Effective` model with provenance and
  the `policy2-` revision incl. approvals and release target; all
  capabilities, tools and cmd tests migrated to schema 2; example and
  local-keychain policies rewritten; entry-point profile-gate tests pass;
  `mise run check`, `mise run test` (race) and `mise run smoke` green.
  Entry-point profile binding landed with this swap, ahead of CFG-03's
  remaining runtime work; open gaps at the time: CLI commands (CFG-04, since
  delivered), migration preview (CFG-05, since superseded), shared pilot
  qualification (CFG-06, still open).
- **Addendum (2026-12-03, v1 parser restored for migration).** The version
  gate dispatches again: an unquoted `1` goes to `parseV1` (strict
  `KnownFields` decode, the original validation errors, and v1 resolution
  semantics including empty-operations-inherits-baseline), `2` to the v2
  walker, anything else rejected. The v1 conversion builds the unified
  `Effective` model (implied `stdio` profile, `LegacySchema` marker) and
  computes the revision with the original v1 algorithm, so an unchanged v1
  file keeps its revision and outstanding approvals stay valid; migrating to
  a schema 2 file moves the revision by design. Executed:
  `internal/config/v1_test.go` (acceptance, rejection table, resolve,
  redaction), `TestV1RevisionMatchesTheOriginalAlgorithm` as the golden
  proof that the digest is byte-identical with the retired loader,
  `TestV1IntegrationBranchSeedsDefaultTarget` for the migration mapping,
  and `TestV1EmptyOperationsInheritBaseline` for the inherited-baseline
  divergence from v2. `mise run check`, `mise run test` (race) green.

### CFG-03 · Wire profile and effective policy into real launch paths

**Owner:** Go runtime maintainer. **Depends on:** CFG-02.

- **Work.** Reuse the existing review launchers and authorization gate. Bind
  the resolved profile to the launch entry point; use the resolved allowed
  projects, targets and operations as the enforcement input. Preserve
  per-user delegation in shared review.
- **Acceptance.** Neither review runtime registers a write tool. Mismatched
  entry points fail before binding. A missing shared user credential fails
  closed without server-token fallback. A denied project/action makes no
  GitLab call. A project with explicit empty operations cannot read.
  Identities with different GitLab permissions get different results.
  Publishing/approval regressions still pass.
- **Evidence (2026-12-03, `feature/config-policy-v2`).** Landed with the
  single-format swap (`feat(config)!: make schema v2 the only policy
  format`). `serve` requires `profile: stdio` (buildDeps gate) and
  `connection.tokenEnv`; `serve-http` requires `shared-review`, refuses
  write-enabled policies before binding, and keeps the existing fail-closed
  credential order (server token only when configured, otherwise exactly one
  gateway user header, else 403 — `TestSharedHTTPGitLabCredentials` proves
  per-user delegation and that alice/bob/no-project identities get different
  results); `serve-local-review`/`serve-local-publish` require
  `local-review` with the read-only and write-grant checks
  (`cmd/gitlab-mcp/local_review_test.go`). Review runtimes register only
  read tools (`TestWriteGateRegistration`); the capability gate re-enforces
  policy at execution before any GitLab call, and an explicit
  `operations: []` project denies reads at the policy line
  (`TestV2EmptyOperationsDeny`, gate policy-denial tests). All publishing,
  approval and workday regressions pass under the unified model
  (`mise run test` race green). Gap: live pilot qualification with two real
  identities stays CFG-06.
- **Addendum (2026-12-03, shared-review identity).** Schema 2 shared-review
  is strictly per-user: the parser now rejects `connection.tokenEnv` under
  the profile (the editor schema carries the same rule), so the handler's
  service-token branch is unreachable from a v2 policy and a missing gateway
  credential fails closed with 403
  (`TestSharedHTTPGitLabCredentials`). The retired schema 1 layout keeps its
  historical service-credential precedence on `serve-http` and every entry
  point prints a deprecation warning naming the identity consequence
  (`TestSharedHTTPPolicyGate`,
  `TestLegacySharedHTTPKeepsServiceCredentialPrecedence`); `validate` and
  `doctor` label the legacy file and its implied profile. Workflow prompts
  now route through the capability gate like every read tool, and the
  regression test counts GitLab API calls to prove a paused
  (`operations: []`) project makes none (`TestPromptsDenyPausedProject`).

### CFG-04 · Ship init, machine-readable validate, and offline doctor

**Owner:** Go runtime maintainer. **Depends on:** CFG-02.

- **Work.** Generate YAML or JSON starter configs, add structured validation
  output, and explain the profile, credential source, revision, rule
  provenance and unsupported actions. Keep offline checks free of network
  requests.
- **Acceptance.** Generated configs revalidate in both formats; no project
  argument grants nothing; invalid input exits nonzero with a usable reason.
  Output never includes a token. Offline doctor marks runtime and GitLab
  access not checked. CLI snapshot tests cover one minimal local setup and
  one shared denial.
- **Evidence (2026-12-03, `feature/config-policy-v2`, `afa955a`).**
  `cmd/gitlab-mcp/config_cli.go`: `init` emits a minimal starter policy for
  every profile in YAML or JSON and revalidates it through the strict loader
  before printing — invalid profile/origin/project fail with the parser's
  field-path diagnostic; without `--project` the allowlist is empty
  (`TestGenerateConfigRevalidates` proves zero projects over all profile ×
  format combinations; `TestGenerateConfigSnapshot` pins the minimal local
  setup text). `validate --format json` emits the redacted summary with
  per-rule provenance (`internal/config` Summary gained
  operations/approvals/target sources; `TestValidateJSONFormat` asserts
  schema, profile, credential source, provenance and revision, and that a
  set token value never appears). `doctor` is offline by default:
  `TestDoctorReport` proves the not-checked labels for runtime, GitLab
  access and the running revision across profiles, the per-project intent
  line, and the profile-specific next step; no network, TLS or Keychain
  interaction exists on the path. The shared denial is covered by the Example
  B decision matrix fixture (paused project, unlisted project, blocked write)
  and the doctor output states that anything not listed is blocked and makes
  no GitLab call. Executed against the built binary: `init | validate` round
  trip, doctor for `v2-shared-pilot.yaml`, JSON validate. `mise run check`,
  `mise run test` (race), `mise run smoke` green.

### CFG-05 · Add a no-write migration preview

**Status: superseded (2026-12-03).** The single-format decision removed the
v1 parser, so there is nothing to convert from: a retired-layout file is
rejected at load with its full rename list
(`checkSchemaVersion`/`v1MigrationHint` in `internal/config/v2.go`), and
`docs/config/reference.md` carries the step-by-step migration. Keeping a
second parser alive only to preview conversions would reintroduce the
dual-schema surface the decision removed. Activation always stays with the
normal validate → diff → restart rollout.
- **Addendum (2026-12-03, v1 parser restored).** With schema 1 parsing again
  for migration, the rationale above no longer holds — but the conclusion
  does: no preview command is needed, because a v1 file keeps parsing with
  its own semantics and revision, so an operator can diff the effective
  policy directly. Migration stays a validate → diff → restart rollout, and
  pending v1 approvals intentionally expire at the v1→v2 revision switch.

## Sources and handoff

- **User direction.** Go, public repository, Apache 2.0, contribution guidelines, `mise`, Engineering skills and guidelines, arc42, C4, runbooks and a backlog. The product is a simplified version-oriented Gitflow MCP with rebase support and organization-defined workflows and deployment. This handoff is the backlog only.
- **Design reference.** *GitLab MCP Workflow and Permissions Design*, pp. 1–6, supplies candidate workflows and boundaries. The examples and claims about token introspection, host confirmations, SDK support, and sandbox guarantees are design inputs to qualify against the selected client and GitLab deployment. Keep the source PDF external to the public checkout.
- **Engineering baseline.** The installed kit was `4f4dc1c04a7196e89a9112f0fe3e3ab87916cd31-dirty-f707b8b105`. Engineering `main` was `f2c59ebd52c6579982bc4942eb8c54ee7a54e309` when checked. GLM-05 should choose and record the approved revision for adoption. Use Engineering's development workflow, documentation and C4 standards, and the relevant Go, contract evolution, security boundary and CI topics.
- **Maintainer decisions.** Start with GLM-01. Keep existing task IDs stable and use the milestone dependencies to pick up work. Confirm the client and approval channel, GitLab release and Docker runtime before qualifying writes. M2 uses GitLab-hosted branches and GLM-17 covers direct local commit publishing. GLM-18 adds shared review within a single organization profile. The first release scope excludes merge execution, protected-branch administration, token provisioning through MCP, arbitrary command execution and hosted multi-tenant operation.
- **Recording acceptance.** Update the owning task with the candidate, environment, checks run, results and gaps. Link the updated architecture or runbook and any retained evidence. Keep this file as the canonical index if tasks later need separate pages.
