# Architecture documentation (arc42)

Architecture record for **gitlab-mcp**, following the
[arc42](https://arc42.org/overview) template. Diagrams are editable Mermaid sources in
[`diagrams/`](diagrams/); each fenced `mermaid` block below is verified to match its
source file by `scripts/check-docs.sh` (`mise run check`). Statements are marked
**Proposed** or **Verified** — see the status vocabulary in the
[documentation map](../README.md#status-vocabulary).

## 1. Introduction and Goals

gitlab-mcp exposes self-managed GitLab to MCP clients for **review reads** and a
**policy-gated contributor workflow** (fetch → rebase → publish, MR and discussion
writes). Non-goals for the first release: merge execution, protected-branch
administration, token provisioning through MCP, arbitrary command execution, hosted
multi-tenancy (see backlog §Maintainer decisions).

Primary goals:

- **G1 Safety.** The agent context can never cause a GitLab write without a
  human-confirmed, bound approval (ADR-0001). Reads degrade safely when token
  introspection is unavailable; unknown or stale permission evidence disables writes.
- **G2 Operator control.** One schema-versioned organization policy file decides
  projects, branch classes, targets, permitted operations, approvals and templates
  (GLM-15). Overrides have explicit precedence; policy changes require restart and
  invalidate outstanding approvals.
- **G3 One binary, two launch paths.** The same build runs standalone (read-only) or
  in Docker (write-capable only under the qualified, network-restricted launch
  profile, GLM-09/GLM-16).
- **G4 Reviewable workflow.** Review reads resolve comparisons against the same
  configured target used by MR creation and rebase (GLM-08); rebase uses Git-native
  operations with a lease on the approved source head (GLM-12).

## 2. Architecture Constraints

| Constraint | Source | Consequence |
| --- | --- | --- |
| Apache-2.0 public repository; no private Engineering or GitLab secrets in CI | Backlog, ADR-0001 | Public-only toolchain; checks must run from a clean checkout (`mise run check`/`test`/`build`) |
| stdio transport only (first release) | ADR-0001 | No HTTP server surface; stdout reserved for protocol traffic |
| Remote-only branch handoff for M2 | ADR-0001 | The server never reads an operator's local repository in M0–M2; import is GLM-17 |
| MCP Go SDK pinned via `go.mod`/`go.sum` | GLM-04 | SDK capabilities bound by that version; upgrades are reviewed changes |
| Client writes need a qualified confirmation channel | GLM-10 | Until qualified, every client profile is read-only |
| Organization rules may only *narrow* GitLab permissions | ADR-0001 | Policy is an additional gate, never a bypass of GitLab protections/scopes |

The Engineering kit provides structural checks privately; this repository ships
**public equivalents** (`scripts/check-docs.sh`, `mise` tasks, CI) so an outside
contributor can run everything without private access (GLM-05).

## 3. System Scope and Context

Stakeholders: **operator** (organization admin who authors policy, launches the
server, approves writes), **maintainer** (contributes code via the same Gitflow), and
**reviewer** (consumes review reads). External systems: the MCP host (client + LLM
agent) and the self-managed GitLab instance. The critical trust boundary is between
the human surfaces (policy file, approval channel) and the agent surfaces (MCP
tools) — approvals never traverse agent-reachable routes.

```mermaid
flowchart TB
    title["C4 context · gitlab-mcp · Proposed (qualified in GLM-09/10/14)"]

    subgraph human["Human trust boundary — surfaces the agent cannot reach"]
        operator["Operator<br/>owns org policy · maintainer · reviewer"]
        approvalChannel["Operator-only approval channel<br/>(config file · approval CLI, ADR-0001)"]
    end

    subgraph host["MCP host — agent execution context"]
        client["MCP client + LLM agent<br/>e.g. Claude Code CLI (stdio)"]
    end

    server["gitlab-mcp<br/>[Go MCP server, stdio]<br/>policy-gated review reads;<br/>writes only in the qualified Docker launch profile"]
    gitlab["Self-managed GitLab<br/>[REST API · Git over HTTPS]"]

    operator -- "authors organization policy,<br/>starts the binary or container" --> server
    operator -- "confirms staged writes<br/>(GLM-10; outside agent tools)" --> approvalChannel
    approvalChannel -- "approval verdict for a bound preview" --> server
    client <== "MCP over stdio:<br/>tools · resources · prompts" ==> server
    server -- "allowlisted HTTPS REST calls,<br/>origin-pinned, no redirects (GLM-06)" --> gitlab
    server -. "git fetch/push in the write profile<br/>from the managed workspace (GLM-12)" .-> gitlab

    style human fill:#f6f8fa,stroke:#0969da,stroke-dasharray: 6 4
    style host fill:#fff8c5,stroke:#9a6700
```

## 4. Solution Strategy

- **Policy-first.** Startup resolves the organization config once (defaults <
  organization policy < project override), computes an effective-policy summary plus
  a **policy revision**; every execution re-checks policy, capabilities and current
  GitLab state (GLM-15, GLM-07).
- **Hardened egress.** One HTTPS boundary client: fixed configured origin, internal
  CA support, no redirects, timeouts, bounded results, redacted errors (GLM-06). The
  Docker profile layers process-level network restriction over it (GLM-09).
- **Approval as a ledger.** Writes stage a preview bound to operator, session,
  project, operation, payload, policy revision, relevant state and expiry; execution
  re-verifies the binding and marks approvals single-use (GLM-10).
- **Git-native, small surface.** Git operations use fixed argument shapes in an
  isolated workspace; the MR rebase API is a candidate only if it preserves approval
  and concurrency guarantees (GLM-12).
- **Proposed-vs-Verified discipline.** Every mechanism above starts Proposed and
  gains Verified evidence only through the qualifying tasks (GLM-08/09/10/14).

## 5. Building Block View

Level 1 is the single `gitlab-mcp` process. Level 2 containers (inside the process):
MCP endpoint (SDK), policy engine, capability gate, GitLab REST client, approval
ledger, Git worker, managed workspace. Mapping to code lands with GLM-04 (module
layout) and GLM-15/06/07/08/10/12 (packages).

```mermaid
flowchart TB
    title["C4 container view · gitlab-mcp process · Proposed"]

    subgraph proc["gitlab-mcp process (Go binary / container, stdio only)"]
        endpoint["MCP endpoint<br/>[modelcontextprotocol/go-sdk]<br/>tools · resources · prompts"]
        policy["Policy engine<br/>loads + validates org config,<br/>resolves precedence, computes policy revision"]
        caps["Capability gate<br/>dedicated identity, token scope,<br/>per-project effective capabilities (GLM-07)"]
        api["GitLab REST client<br/>HTTPS boundary: fixed origin,<br/>internal CA, no redirects, timeouts (GLM-06)"]
        approval["Approval ledger<br/>stages previews, binds confirmations,<br/>enforces expiry + single-use (GLM-10)"]
        git["Git worker<br/>bounded fetch / rebase / lease-push<br/>in the managed workspace (GLM-12)"]
        ws["Managed workspace<br/>the only writable directory"]
    end

    gitlab["Self-managed GitLab<br/>[REST API · Git over HTTPS]"]

    endpoint -- "resolve policy once at startup" --> policy
    policy -- "effective policy + revision" --> caps
    endpoint -- "every tool call is re-checked" --> caps
    caps -- "authorized read calls" --> api
    endpoint -- "write tools route through" --> approval
    approval -- "verified write executes" --> caps
    api -- "origin-pinned HTTPS, no redirects" --> gitlab
    git -- "fetch + lease push, fixed arg shapes" --> gitlab
    approval -- "binds preview to exact commits" --> git
    git --- ws

    style ws fill:#f6f8fa,stroke:#0969da,stroke-dasharray: 6 4
```

## 6. Runtime View

The central runtime scenario is the **approval-and-rebase** flow: preview → human
confirmation on the operator-only channel → binding re-verification → bounded
fetch/rebase → lease-guarded publish, with all denial paths leaving GitLab unchanged.
Review reads follow the simpler path: resolve effective target → authorized REST read
→ bounded, truncated-when-large result with untrusted-content discipline (GLM-08).

```mermaid
sequenceDiagram
    autonumber
    participant A as MCP client + agent
    participant S as gitlab-mcp
    participant O as Operator (human channel)
    participant G as GitLab

    A->>S: rebase.preview(project, source, target?)
    S->>G: read source head + resolved target head
    S->>S: bind preview: operation, payload digest,<br/>policy revision, source/target heads, expiry
    S-->>A: preview + approval request id (nothing executed)

    Note over A,O: the agent context has no route to step 5 (ADR-0001)

    O->>S: approve(request id) — operator-only channel
    S->>S: verify binding: policy unchanged · heads unchanged ·<br/>not expired · not replayed · single execution
    alt verification fails (expired / replayed / stale state)
        S-->>A: denied, zero writes; staged entry discarded
    else verification passes
        S->>G: fetch source + target into managed workspace
        S->>S: rebase source onto target (conflicts → abort, surface to operator)
        S->>G: push rebased branch, lease = approved source head
        alt lease lost (competing update) or push denied (protected ref)
            S-->>A: failed safely, GitLab unchanged; new preview required
        else push accepted
            S-->>A: outcome + sanitized result; approval recorded single-use
        end
    end

    Note over S,G: lost response after push → runbook reconciliation (GLM-14)
```

## 7. Deployment View

Two launch paths from the same revision: standalone binary (read-only, no repo mount,
no writes even with write-scope credentials) and Docker container (non-root, pinned
version, network-restricted, single writable workspace volume; write-capable only
under the qualified launch profile). Both consume the same organization policy file
(read-only) and separately loaded secrets, and support preflight config validation.

```mermaid
flowchart LR
    title["Deployment view · launch paths · Proposed (qualified in GLM-09/GLM-16)"]

    subgraph standalone["Standalone binary launch — read-only"]
        bin["./gitlab-mcp<br/>stdio MCP server<br/>writes disabled regardless of credentials"]
        hostfs["Host filesystem<br/>no repo checkout required"]
    end

    subgraph docker["Docker launch — write-capable when qualified (GLM-09)"]
        ctr["gitlab-mcp container<br/>non-root · pinned version<br/>writes enabled only under this profile"]
        net["Network enforcement<br/>egress restricted to the configured GitLab origin<br/>(applies to server process and git children)"]
        ws["Managed workspace volume<br/>read/write — the only writable mount"]
    end

    config["Organization policy file<br/>(schema-versioned, read-only mount)<br/>+ secrets loaded separately"]
    gitlab["Self-managed GitLab<br/>origin-pinned HTTPS"]

    operator["Operator"]

    operator -- "starts either launch path with the same config" --> standalone
    operator -- "starts either launch path with the same config" --> docker
    config -. "mounted read-only" .-> bin
    config -. "mounted read-only" .-> ctr
    bin -- "review reads only" --> gitlab
    ctr --> net
    net -- "REST + git, approved origin only" --> gitlab

    style standalone fill:#f6f8fa,stroke:#0969da
    style docker fill:#fff8c5,stroke:#9a6700
```

## 8. Cross-cutting Concepts

- **Untrusted content.** Branch names, diffs, MR bodies, comments and template text
  are untrusted data: length-bounded, never executed, clearly delimited in tool
  output; pagination is bounded and truncation is surfaced (GLM-08).
- **Credential hygiene.** Secrets are loaded separately from config, never logged;
  errors and startup output are redacted; the image/build contains no token or policy
  file (GLM-06, GLM-16).
- **Deny by default.** Unknown policy keys, unsupported schema versions, conflicting
  targets, out-of-allowlist projects and unapproved egress all fail closed.
- **Checkable docs.** Documentation links, diagram embeds and Markdown structure are
  enforced by `scripts/check-docs.sh` in CI — the public equivalent of the Engineering
  structural checks.

## 9. Architecture Decisions

| ADR | Title | Status |
| --- | --- | --- |
| [ADR-0001](adr/0001-first-supported-profile.md) | First supported profile (host, module path, client, GitLab, runtimes, approval posture, credential model) | Accepted — runtime rows unqualified until evidenced |

## 10. Quality Requirements

| Quality | Scenario (abridged) | Priority |
| --- | --- | --- |
| Safety (primary) | A valid confirmation replayed or racing a competing write causes exactly one write; every denial path leaves GitLab unchanged (GLM-10/12 acceptance) | Must |
| Security | Off-origin destinations, redirects, invalid certificates and unapproved proxies are rejected; no credentials in any output (GLM-06/09) | Must |
| Operability | Preflight validates config without GitLab access; effective policy is inspectable and redacted; upgrade/rollback use artifact + policy revisions (GLM-15/16) | Must |
| Reviewability | A reviewer can identify exact base/head, unresolved threads and the template in use from tool output alone (GLM-08) | Must |
| Buildability | Clean checkout → `mise install && mise run check && mise run test && mise run build` succeeds with no private access (GLM-04) | Must |

## 11. Risks and Technical Debts

| Risk / debt | Impact | Mitigation |
| --- | --- | --- |
| Client confirmation surfaces are unqualified (ADR-0001) | Writes cannot ship; clients stay read-only | GLM-10 qualification is the gate; independent operator CLI is the fallback channel |
| Token introspection semantics vary by token type/GitLab release | Capability derivation may lack evidence | GLM-07 degrades to reads-only when evidence is unknown or stale |
| Docker network enforcement depends on host runtime behavior | Egress boundary may be weaker than assumed | GLM-09 tests on the actual runtime, including from git child processes |
| Module path/org names are provisional (ADR-0001) | Renaming is a coordinated breaking change | Confirmed with the repository owner before public publication (GLM-03) |

## 12. Glossary

| Term | Meaning |
| --- | --- |
| Integration branch | The protected branch feature work targets (`main` by default), configurable per organization/project |
| Release target | The active `release/<semver>` branch selected for versioned fixes when policy permits |
| Organization policy | The operator-owned, schema-versioned configuration that selects projects, targets, operations, approvals and templates |
| Policy revision | Server-computed digest of the effective policy; approvals bind to it and policy changes invalidate outstanding approvals |
| Effective capabilities | Per-project derived set of permitted actions from policy + verified identity + token scope + GitLab role + ref policy |
| Approval binding | The tuple (operator, session, project, operation, payload, policy revision, relevant state, expiry) a confirmation is tied to |
| Qualified launch profile | The GLM-09-verified Docker launch configuration that may enable writes |
| Managed workspace | The only server-writable directory; git fetch/rebase/push happen there |
| Standalone profile | Binary launch path, permanently read-only in the first release |
| Remote-only handoff | The operator pushes branches with their own Git tooling; the server only fetches (GLM-12), imports are GLM-17 |
