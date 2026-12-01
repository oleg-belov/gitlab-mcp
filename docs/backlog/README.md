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

### GLM-03 · Add public licensing and contribution policies

**Owner:** Repository maintainer. **Depends on:** None for drafting. GLM-01 for host-specific routes.

- **Work.** Add the Apache 2.0 `LICENSE` and appropriate copyright and third-party notices, with `NOTICE` where required. Draft the root `README.md`, `CONTRIBUTING.md`, project code of conduct and `SECURITY.md`. Cover setup, issue and change submission, review expectations, validation evidence and a maintained private vulnerability-reporting route. Confirm the copyright holder and reporting contact with the repository owner before publication. [Apache License 2.0](https://www.apache.org/licenses/LICENSE-2.0)
- **Acceptance.** The source and distribution licensing are consistent. An outside contributor can find the setup, checks, contribution process and reporting routes. Examples and fixtures use placeholders or synthetic data, and reused materials have documented permission and attribution.
- **Evidence (2026-12-01, `feature/m0-foundation`).** Apache-2.0 `LICENSE`, `NOTICE` (third-party: MCP Go SDK), root `README.md`, `CONTRIBUTING.md` (setup, issue/branch/rebase process, review expectations, evidence), Contributor Covenant 2.1 `CODE_OF_CONDUCT.md`, `SECURITY.md` with private reporting route, scope and design invariants. Gap: copyright holder and security contact are provisional pending repository-owner confirmation before publication (flagged in NOTICE, SECURITY, ADR-0001). All examples/fixtures use synthetic names.

### GLM-04 · Bootstrap Go, mise and CI

**Owner:** Go maintainer. **Depends on:** GLM-01.

- **Work.** Create the Go module and minimal `gitlab-mcp` stdio entry point. Pin a supported Go toolchain and required tool versions in `mise.toml`, and pin the official MCP Go SDK through `go.mod` and `go.sum`. Use `mise` as the shared command entry point for formatting, checks, tests and build. Wire the chosen host's CI to the same tasks and add dependency and advisory checks. Keep the initial fixture path free of live credentials. [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) · [mise tasks](https://mise.jdx.dev/tasks/)
- **Acceptance.** An outside contributor can run `mise install`, `mise run check`, `mise run test` and `mise run build` from a clean checkout. CI runs the same checks without private Engineering access or GitLab secrets, and a failing check fails CI. The built binary completes an MCP initialize exchange with stdout reserved for protocol traffic.
- **Evidence (2026-12-01, `feature/m0-foundation`).** Module `github.com/gitlab-mcp/gitlab-mcp`, Go `1.27.4` + MCP Go SDK `v1.8.0` pinned via `go.mod`/`go.sum`; tasks in `mise.toml` (`check`, `test`, `build`, `smoke`, `advisories`). Executed on macOS 15 arm64, mise 2026.11.16: `mise install && mise run check && mise run test && mise run build && mise run smoke && mise run advisories` — all green; initialize exchange proven over in-memory transports (Go test) and against the real binary over stdio (`scripts/mcp-smoke.sh`; stdout carries exactly one protocol frame, diagnostics on stderr). CI: GitHub Actions runs the same mise tasks; Dependabot covers gomod + actions. Advisories: 0 called vulnerabilities; 1 uncalled module-level finding GO-2026-5024 (`x/sys/windows`, transitive via the SDK) — no action. Failing-check-fails-CI holds by construction (tasks exit non-zero); not yet observed on a real hosted run.

### GLM-05 · Adopt shared Engineering guidelines and skills

**Owner:** Engineering integration maintainer. **Depends on:** GLM-01. Coordinate task names with GLM-04.

- **Work.** Add a concise root `AGENTS.md` and public coding guidance covering project commands, documentation owners and review expectations. Derive project rules from Eu-Prosper Engineering's development workflow, coding standards, Go topics and documentation standard. Use the installed skills for wiki upkeep, writing, review and testing where applicable. Provide optional kit onboarding and `doctor` instructions for maintainers with access. If project registration is needed, scope that change in Engineering and use its supported profile and wrapper. Keep public instructions self-contained and publish only material cleared for redistribution.
- **Acceptance.** A clean checkout with no Engineering credentials or installed skills can follow the public instructions and complete the full contributor check path. A maintainer with the kit can find the applicable skills and run the documented setup check. Record the Engineering revision used. Any distributed skill has a source, version and license.
- **Evidence (2026-12-01, `feature/m0-foundation`).** Root `AGENTS.md` (commands, documentation owners, review expectations, optional kit onboarding) and `docs/coding-standards.md` (public rules derived from kit revision `4f4dc1c04a7196e89a9112f0fe3e3ab87916cd31`, checked 2026-12-01: workflow, Go bootstrap/boundaries/validation/fail-closed/redaction, testing, docs rules, enforcement map). No skills are distributed from this repository; the clean checkout needs no kit — the full check path is `mise install && mise run check && mise run test && mise run build && mise run smoke` (verified in GLM-04).

## M1 · Read-only review

### GLM-15 · Load and validate organization workflow policy

**Owner:** Go runtime maintainer. **Depends on:** GLM-01, GLM-04.

- **Work.** Define one schema-versioned, operator-owned config file and a validation command that runs without GitLab access. Use typed policy for project allowlists, branch classes and version targets, permitted operations, required approvals, and template or prompt references. Resolve settings once at startup with explicit precedence for defaults, organization policy and permitted project overrides. Reject unknown keys, unsupported schema versions and conflicting targets. Load secrets separately. Expose a redacted effective policy summary and a policy revision for approvals and support. Publish a sample config, an override example, and a reference with upgrade and rollback steps.
- **Acceptance.** Starting the same binary with two valid files yields predictable differences in effective branches, templates and permitted actions. A malformed file or conflicting rule fails preflight with a useful error. A project override, repository document or tool argument cannot expand the configured project allowlist, operator-approved operations or mandatory approval rules. Updating policy takes effect at restart and invalidates outstanding approvals.

### GLM-06 · Build the GitLab HTTPS boundary

**Owner:** Go runtime maintainer. **Depends on:** GLM-15 for startup integration.

- **Work.** Implement typed startup configuration and a bounded GitLab REST client derived from the operator-configured HTTPS origin and, where supported, a deployment path prefix. Support an internal CA with certificate and hostname verification. Use typed request fields, operation-owned endpoint paths, no redirects, deliberate proxy configuration, timeouts, cancellation, bounded results and redacted errors. Allow the operator's intended internal GitLab route and document the supported address and DNS policy.
- **Acceptance.** Transport tests prove the expected origin, custom CA, path handling and paging. Off-origin destinations, redirects, invalid certificates, invalid configuration and unapproved proxy routes are rejected. Error and startup output contain no credentials.

### GLM-07 · Enforce dedicated identity and per-project capabilities

**Owner:** GitLab integration maintainer. **Depends on:** GLM-01, GLM-06, GLM-15.

- **Work.** Provision a dedicated test identity with the minimum role and scope for each enabled profile. Derive effective capabilities from organization and project policy, verified identity, available token scope, GitLab project role and ref policy. Check introspection for each supported token type and GitLab release. When introspection is unavailable, keep configured reads available through allowlisted endpoints subject to successful GitLab authentication and authorization. Disable writes whenever required permission evidence is unknown or stale. Publish effective capabilities and enforce them again at execution. [Project access tokens](https://docs.gitlab.com/user/project/settings/project_access_tokens/) · [Token introspection API](https://docs.gitlab.com/api/personal_access_tokens/)
- **Acceptance.** An operator can see which actions are available per project and why. An authorized read succeeds with introspection unavailable, with write tools unavailable even by direct invocation. Expired credentials and GitLab read denials still fail. Out-of-allowlist projects, insufficient scope or role for writes, and protected-ref denials produce safe results.

### GLM-08 · Deliver review reads and template resources

**Owner:** MCP integration maintainer. **Depends on:** GLM-06, GLM-07.

- **Work.** Expose branch and compare reads, MR details and diff versions, discussions and resolution status. Resolve workflow comparisons against the same configured target used by MR creation and rebase. Expose operator-selected repository MR templates and contribution guidance as MCP resources at a named ref, preserving revision provenance. Bound pagination and output, surface truncated diffs and treat repo and MR content as untrusted data. Keep local Git fetch in GLM-12.
- **Acceptance.** A real MCP client discovers and calls the read tools against a disposable repository. A reviewer can identify the exact base/head under review, unresolved threads and the template used. Missing templates, stale refs, large diffs, unreadable projects and incomplete results are distinguishable.

### GLM-09 · Verify GitLab-only runtime egress

**Owner:** Runtime security maintainer. **Depends on:** GLM-01, GLM-06.

- **Work.** Qualify the Docker launch profile on the runtime selected in GLM-01. Layer process-level network restrictions over the Go origin policy so the process and Git children can reach the configured GitLab service through the approved path. Document required DNS and proxy infrastructure and limit writable storage to the managed workspace. Tie write enablement to the operator-controlled launch path that establishes these controls. Treat standalone writes as a separate platform qualification requiring equivalent enforcement.
- **Acceptance.** Tests on the actual Docker launch profile show a successful GitLab request and denied connections to an unapproved hostname and a direct unapproved IP, including from a test child process. Starting the image without the qualified network controls leaves writes disabled. Record the runtime, network rules and observed outcomes in the runbook and deployment view. Re-run the checks through native Git before qualifying Git writes.

### GLM-16 · Package the standalone binary and Docker image

**Owner:** Release maintainer. **Depends on:** GLM-04, GLM-15 for packaging. GLM-08, GLM-09 for deployment acceptance.

- **Work.** Build the CLI and a Docker image from the same revision with the same stdio entry point. Provide example MCP client setup for invoking each. Document passing the same operator config, token and CA, mounting configuration read-only, and providing only the writable workspace needed by the selected profile. Use a pinned image version, a non-root runtime and the network controls from GLM-09. Document upgrade and rollback using an artifact version and matching configuration revision.
- **Acceptance.** An operator can start both packages with matching read-only settings and confirm the same build version, effective read policy and successful review read. Standalone stays read-only even with write credentials and policy. The runbook identifies the exact Docker launch profile that qualifies for writes once M2 passes. The image and build evidence contain no token or organization policy file.

## M2 · Approved contributor workflow

### GLM-10 · Enforce human approval for remote writes

**Owner:** MCP integration maintainer. **Depends on:** GLM-01, GLM-07, GLM-08.

- **Work.** Put remote writes behind one enforcement path. Show the operator the exact staged change and bind approval to the operator, session, project, operation, payload, policy revision, relevant state and expiry. Qualify the host confirmation selected in GLM-01. If the client only offers basic tool-call consent, use an independently authenticated operator-only channel outside the agent's tools and execution context, or keep that client read-only. Recheck policy, permissions and current state before execution. Record sanitized outcomes and define reconciliation after a timeout with unknown outcome.
- **Acceptance.** The named client version and approval channel demonstrate the exact preview, human confirmation and a single resulting write, including when valid confirmations race. Rejection, expiry, replay, payload edits, policy changes, stale state and attempts to confirm from the agent context cause zero additional writes. A client offering generic tool consent alone has no write route. The runbook shows how to check for a write GitLab accepted before its response was lost.

### GLM-11 · Implement MR and discussion writes

**Owner:** GitLab integration maintainer. **Depends on:** GLM-08, GLM-10.

- **Work.** Implement creation and edits of MRs, including title, description and explicitly supported metadata, and inline comments, replies and resolution as narrow operations. Resolve and validate the MR target with the same project policy used by compare and rebase. Anchor inline comments to the reviewed diff version and correct file/line side. Let a user verify a change against the current MR head, approve a reply, and explicitly choose whether to resolve the thread. Define recovery if a reply succeeds and resolution fails. [Merge requests API](https://docs.gitlab.com/api/merge_requests/) · [Discussions API](https://docs.gitlab.com/api/discussions/)
- **Acceptance.** A disposable GitLab project shows the exact approved MR change, an inline comment at the intended location and a verified reply. A stale diff prevents posting at the wrong location. A partial reply-and-resolve failure is reported and can be recovered without a duplicate reply.

### GLM-12 · Implement bounded branch fetch, push and rebase

**Owner:** Git workflow maintainer. **Depends on:** GLM-07, GLM-09, GLM-10, GLM-16 for deployment acceptance.

- **Work.** Fetch an already-pushed source branch and its policy-selected integration or release target from the configured GitLab remote into an isolated workspace. The operator uses their own Git tooling for the initial push. Use Git-native ref validation, fixed argument shapes, a fixed HTTPS remote and constrained Git config and credential handling. Bind the preview to exact source, target and rebased commits. Recheck the target before publication and require an explicit lease against the approved source head when publishing back to the feature branch. Surface conflicts for operator resolution. Treat the GitLab MR rebase API as a candidate only if it can preserve approval and concurrency guarantees. [GitLab rebase API](https://docs.gitlab.com/api/merge_requests/#rebase-a-merge-request)
- **Acceptance.** On the qualified Docker profile, the server fetches and rebases an already-pushed feature branch onto its integration branch and an already-pushed release fix onto its versioned target, with no host repository mount. Each uses the same target as its MR. A missing remote source explains how to push it first. A stale target detected before publication requires a new preview, a competing source update fails the lease, and a conflicting rebase or protected-branch denial leaves GitLab unchanged. The Git child process passes the egress checks. If using GitLab's asynchronous rebase, verify the completed outcome separately from request acceptance.

### GLM-13 · Package the MR workflow skills and prompts

**Owner:** Agent workflow maintainer. **Depends on:** GLM-05, GLM-08 for drafting. GLM-10–12 for mutation examples.

- **Work.** Ship default workflows for opening or updating an MR, reviewing an MR, and verifying a review comment. Let operators select their own MR templates and workflow instructions through the organization configuration. Provide an example that inserts an organization-specific review step or changes the evidence required in the MR draft. Teach agents to read the effective workflow and template, use the policy-resolved target and compare, include architecture and test evidence, write severity-ranked actionable comments, and show the requested approval. Reuse applicable Engineering review, PR-writing and wiki guidance through GLM-05. Link editable workflow sources from `AGENTS.md` and MCP prompts where the chosen client supports them.
- **Acceptance.** A second agent uses both the default and an organization-customized workflow to produce a complete MR description, grounded review notes and a verification reply tied to the current commit. The changed template and instructions take effect while the host still presents the exact write for approval and the server enforces it.

### GLM-14 · Exercise runbooks and qualify a release candidate

**Owner:** Release maintainer. **Depends on:** GLM-02 through GLM-13, GLM-15 and GLM-16 for the M2 candidate. Start the read-only runbook during M1.

- **Work.** Document installation, read-only CLI and qualified Docker startup, organization policy onboarding and rollback, token rotation, CA and egress configuration, approval and audit troubleshooting, GitLab branch handoff and rebase conflict recovery, and release and rollback under `docs/runbooks/`. Include commands, expected results, recovery steps and last verified environment. Build versioned artifacts and checksums for the supported platforms. Reconcile arc42, the C4 views and the backlog with the exercised release profile.
- **Acceptance.** A second operator follows the runbooks on a clean supported host, validates and applies an alternate organization policy and rolls it back. Record both artifact versions, policy revisions, client and GitLab versions, role and scope profiles, actual network enforcement, write and denial results, and remaining gaps. Report fixture, live GitLab and release-artifact checks separately. Public publishing and production enrollment require separate authorization.

## Follow-on · Publish local commits

### GLM-17 · Import an operator-selected local commit for first push

**Owner:** Git workflow maintainer. **Depends on:** GLM-10, GLM-12, GLM-16.

- **Work.** Select a bounded operator-controlled handoff, such as a Git bundle produced from a named ref or a specifically mapped read-only repository input. Import the selected commit into the managed workspace. Apply the existing project, ref, approval and egress rules to the first push. Show the exact source commit and proposed remote branch in the approval preview and check that a branch created concurrently is not overwritten.
- **Acceptance.** An operator imports a commit that exists only locally and publishes it to an allowed feature branch using the supported launch profile. The operator's repository remains unchanged. An invalid import, substituted commit, stale approval or concurrently created branch prevents publication.

## Sources and handoff

- **User direction.** Go, public repository, Apache 2.0, contribution guidelines, `mise`, Engineering skills and guidelines, arc42, C4, runbooks and a backlog. The product is a simplified version-oriented Gitflow MCP with rebase support and organization-defined workflows and deployment. This handoff is the backlog only.
- **Design reference.** *GitLab MCP Workflow and Permissions Design*, pp. 1–6, supplies candidate workflows and boundaries. The examples and claims about token introspection, host confirmations, SDK support, and sandbox guarantees are design inputs to qualify against the selected client and GitLab deployment. Keep the source PDF external to the public checkout.
- **Engineering baseline.** The installed kit was `4f4dc1c04a7196e89a9112f0fe3e3ab87916cd31-dirty-f707b8b105`. Engineering `main` was `f2c59ebd52c6579982bc4942eb8c54ee7a54e309` when checked. GLM-05 should choose and record the approved revision for adoption. Use Engineering's development workflow, documentation and C4 standards, and the relevant Go, contract evolution, security boundary and CI topics.
- **Maintainer decisions.** Start with GLM-01. Keep existing task IDs stable and use the milestone dependencies to pick up work. Confirm the client and approval channel, GitLab release and Docker runtime before qualifying writes. M2 uses GitLab-hosted branches and GLM-17 covers direct local commit publishing. The first release scope excludes merge execution, protected-branch administration, token provisioning through MCP, arbitrary command execution and hosted multi-tenant operation.
- **Recording acceptance.** Update the owning task with the candidate, environment, checks run, results and gaps. Link the updated architecture or runbook and any retained evidence. Keep this file as the canonical index if tasks later need separate pages.
