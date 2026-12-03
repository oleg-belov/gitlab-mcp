# gitlab-mcp architecture

gitlab-mcp gives MCP clients policy-controlled access to a self-managed GitLab
instance. Start with [the system boundary](#3-context-and-scope), use
[the component map](#5-building-block-view) to find the code, or follow
[an end-to-end request](#6-runtime-view). For setup and recovery, start at
[the documentation map](../README.md).

This record follows [arc42](https://arc42.org/overview/). “Current” describes the
checkout. The project uses **Proposed** and **Verified** for deployment
qualification, with evidence in the [delivery backlog](../backlog/README.md#delivery-gates).
The diagrams were checked against the source on 2026-12-01. Their
[editable Mermaid sources](diagrams/) are checked against the embeds in CI.

## 1. Introduction and Goals

Reviewers can inspect branches, merge requests (MRs), specific diff versions,
discussions and the organization's MR template. Contributors can prepare MR
and discussion changes for a human to approve. The planned contributor profile
also rebases an already-pushed branch onto a policy-selected target and
publishes the result back to the source branch.

| Stakeholder | What they need |
| --- | --- |
| Reviewer | Identify the exact revision under review, read relevant discussion threads and see when results are incomplete. |
| Contributor | Use one target for compare, MR creation and rebase. Know what a proposed change will do before seeking approval. |
| Operator | Control GitLab access, project policy, deployment credentials and the human approval surface. Diagnose denials and recover after uncertain outcomes. |
| Maintainer | Trace authorization from tool registration to the GitLab call and reproduce the scope of qualification. |

The primary quality goals are **safe automation**, **review provenance** and
**operator control**. Safety takes precedence when write authority or relevant
GitLab state is uncertain. See [quality scenarios](#10-quality-requirements)
for expected outcomes and evidence.

The [first release scope](../backlog/README.md#sources-and-handoff) excludes merge
execution, protected-branch administration, credential provisioning through
MCP, arbitrary commands, and hosted multi-tenant operation. Local commit import
is tracked under [GLM-17](../backlog/README.md#glm-17--import-an-operator-selected-local-commit-for-first-push).

## 2. Architecture Constraints

| Constraint | Architectural consequence |
| --- | --- |
| One self-managed GitLab origin and organization policy per process | GitLab REST destinations and allowed projects come from operator configuration. Shared callers use the same policy with the selected GitLab identity. |
| Organization policy narrows GitLab permissions | A tool needs an allowed project and operation. GitLab remains the authority for the token's actual access and protected refs. |
| Stdio is the first client profile. Shared HTTPS is a read-only extension. | The stdio host manages the child process and reserves stdout for MCP. HTTPS delegates caller authentication to the organization gateway. |
| Clients use MCP `2026-07-28` | Each request carries the protocol version and client capabilities. Native approval uses a form input request to continue the staging call. |
| Human confirmation must be independent of agent execution | The operator controls a separate approval CLI and ledger. The proposed deployment must qualify the separation and the exact preview shown in the chosen host. |
| Remote-only branch handoff for the contributor profile | The operator pushes the starting branch with their own Git tooling. The worker design fetches into a managed workspace. |
| Public build and CI | Go and the MCP SDK are pinned through [mise.toml](../../mise.toml) and [go.mod](../../go.mod). The normal source checks use public dependencies and synthetic fixtures. |

[ADR-0001](adr/0001-first-supported-profile.md) records the candidate client,
GitLab release and runtime. [ADR-0002](adr/0002-shared-https-credentials.md)
records the HTTPS extension.

The public repository and Go module use `github.com/oleg-belov/gitlab-mcp`.
[Source repository](https://github.com/oleg-belov/gitlab-mcp)

## 3. Context and Scope

```mermaid
---
title: gitlab-mcp · C4 system context · Current interfaces
---
flowchart LR
    operator["Operator [Person]<br/>Owns policy, credentials and deployment"]
    contributor["Reviewer or contributor [Person]<br/>Reviews GitLab work in an MCP host"]
    host["MCP host [External system]<br/>Runs the client and agent"]
    gateway["Organization gateway [External system]<br/>Authenticates shared MCP callers"]
    server["gitlab-mcp [Software system]<br/>Applies organization policy to GitLab workflows"]
    gitlab["Self-managed GitLab [External system]<br/>Owns repositories, MRs and project permissions"]

    contributor -->|"Requests review"| host
    operator -->|"Configures policy and credentials"| server
    host -->|"Local MCP [stdio]"| server
    host -->|"Shared MCP [HTTPS]"| gateway
    gateway -->|"Read-only MCP [mutual TLS]"| server
    server -->|"Reads and configured MR or discussion mutations [HTTPS REST]"| gitlab
```

The people and external systems are outside the gitlab-mcp system boundary.
Arrows show requests or configuration flowing toward the recipient.

| Boundary | Data and responsibility |
| --- | --- |
| MCP host → local server | Tools, resources and prompts over stdio. The host starts a server with operator-owned configuration. MCP arguments identify resources such as projects and refs. |
| MCP host → gateway → HTTPS backend | The gateway authenticates and authorizes the MCP caller. The private backend authenticates the gateway with mTLS and receives a separate GitLab credential when delegation is enabled. |
| Server → GitLab | Fixed-origin HTTPS REST reads and narrowly defined REST mutations. GitLab owns repository contents, MR state, discussions and project permissions. The separately qualified contributor profile also needs Git-over-HTTPS access for the worker. |
| Operator → server and approval CLI | The operator supplies policy and trust material. In the contributor profile, the operator confirms a specific preview through the CLI and controls access to the shared ledger. |

The gateway and its credential provider are external dependencies. The backend
trusts the gateway to replace client-supplied delegation headers and enforce
caller access before forwarding. The approval model likewise depends on the
operator keeping the approval shell and ledger outside the MCP host's execution
context. [Gateway runbook](../runbooks/shared-http.md) ·
[Approval decision](adr/0001-first-supported-profile.md)

## 4. Solution Strategy

- **Resolve policy at startup.** Validate a versioned policy and derive the
  effective rules for each project. The default integration branch is `main`
  and the baseline operation is read. Organization defaults can replace them.
  A project can select targets and narrow the baseline operations. Compare,
  MR creation and rebase share the same target resolver. Policy takes effect
  at restart and a changed revision invalidates existing bindings.
- **Gate each action.** Intersect organization policy with credential evidence
  and GitLab project access. Keep GitLab calls behind typed methods on a
  bounded HTTPS client.
- **Keep identity at the transport boundary.** Stdio binds a credential at
  startup. Shared HTTPS makes a fresh capability gate for each request and
  gives its GitLab client the selected credential. The configured GitLab
  transport and effective policy are reused.
- **Stage and consume before mutation.** The server produces a preview, the
  operator records confirmation, and execution checks the binding against
  current evidence before attempting the change. Single use controls execution
  attempts. GitLab owns the resulting state.
- **Use native Git for rebase.** The worker prepares a rebased candidate in a
  managed workspace. A lease protects the source branch during publication.
  CLI integration and runtime qualification remain part of the contributor
  profile. [GLM-12](../backlog/README.md#glm-12--implement-bounded-branch-fetch-push-and-rebase)

## 5. Building Block View

```mermaid
---
title: gitlab-mcp · C4 container view · Current process and storage boundaries
---
flowchart LR
    host["MCP host [External system]"]
    gateway["Organization gateway [External system]"]
    operator["Operator [Person]"]
    gitlab["Self-managed GitLab [External system]"]

    subgraph system["gitlab-mcp [Software system boundary]"]
        service["MCP server [Application: Go]<br/>Runs in stdio or HTTPS mode"]
        cli["Approval CLI [Application: Go]<br/>Records operator confirmation"]
        ledger[("Approval ledger [Data store: local JSON]<br/>Staged bindings and consumption status")]
    end

    host -->|"Local review and optionally staged writes [stdio]"| service
    gateway -->|"Shared review [Streamable HTTP over mTLS]"| service
    operator -->|"Confirms a staged request [operator shell]"| cli
    service -->|"Stages and consumes bindings [filesystem, stdio with ledger]"| ledger
    cli -->|"Reads binding and records confirmation [filesystem]"| ledger
    service -->|"Calls allowed endpoints [HTTPS REST]"| gitlab
```

The server and approval command are separate processes built from the same Go
entry point. The cylinder is their local data store. Arrows name the process
interaction and its transport. Stdio and HTTPS are alternative server modes.

| Component | Owns | Interface with the rest of the system |
| --- | --- | --- |
| [CLI and stdio composition](../../cmd/gitlab-mcp/main.go) | Subcommand dispatch, startup credential, policy loading and tool registration | Starts the MCP SDK server with review dependencies. With policy and an approval store, adds staged write handlers. Also exposes the offline policy commands (`init`, `validate`, `doctor`) and the operator approval command. |
| [HTTPS composition](../../cmd/gitlab-mcp/http.go) | Private TLS listener, credential selection and request lifetime | Builds a stateless read-only MCP server for each request. Passes a credential-bound GitLab client into the tool dependencies. |
| [Configuration](../../internal/config/config.go) and the [schema](../../internal/config/v2.go) | Strict policy schema: version 2 canonical, deprecated version 1 accepted for migration ([v1.go](../../internal/config/v1.go), original semantics and revision), launch profiles, defaulting, project rules, provenance and revision digest | Supplies the profile and credential source, the allowlist, operations, approvals, approved targets, template references and a redacted provenance-carrying summary. Each launch entry point refuses a policy whose profile does not match (schema 1 resolves to stdio and is warned about). |
| [Capability gate](../../internal/capabilities/capabilities.go) | Authorization for a project and operation | Evaluates policy, PAT introspection, token scope and effective GitLab role. Reuses evidence within its freshness window. |
| [Review tools](../../internal/tools/tools.go) and [prompts](../../internal/tools/prompts.go) | MCP tool and resource contracts, workflow prompts and bounded review output | Use the gate and REST client for reads. Expose MR versions, discussion state and template provenance to the review workflow. |
| [Write handlers](../../internal/tools/writes.go) | Operation-specific previews, state checks and execution | Pass binding metadata to the approval store. Route an authorized execution to the REST client or the optional Git worker. |
| [GitLab client](../../internal/gitlab/transport.go) and [API methods](../../internal/gitlab/api.go) | HTTPS origin and trust settings, credential headers, typed REST calls and bounded decoding | Supplies identity, project permissions, review data and MR or discussion mutations. Normalizes REST failures for callers. |
| [Approval store](../../internal/approval/approval.go) | Binding digest, expiry, confirmation and consumption | Persists metadata in `approvals.json`. A store instance serializes its own operations. Cross-process coordination is a qualification gap described in [section 11](#11-risks-and-technical-debt). |
| [Git worker](../../internal/gitwork/gitwork.go) | Managed repository, ref validation, fetch, local rebase and lease-guarded push | Runs native Git against a configured remote. Tests supply the workspace directly. The current CLI leaves that dependency unset. |

## 6. Runtime View

### Review a merge request

1. The client selects an allowlisted GitLab project and an MR. The server checks
   the read operation and GitLab project access for the selected credential.
2. The server advertises the `review_mr` workflow and marks its read tools
   as read-only for MCP clients.
   `get_merge_request` supplies the description and diff refs. The client
   pins the review to the base and head returned by `get_mr_diff` for the
   selected version. `list_mr_discussions` includes open and resolved threads
   so the reviewer can check findings against earlier discussion before
   reporting them. Posting needs a separate request and approval.
3. For branch review, `compare` uses the policy default when the request omits a
   target. An explicit target must be in the project's permitted list.
4. The server bounds lists, text and diffs. Use the reported revision and
   truncation flags when interpreting findings. A disallowed project, a
   missing resource and a partial diff produce different results.

[Read contract and evidence](../backlog/README.md#glm-08--deliver-review-reads-and-template-resources)

### Shared HTTPS review

The backend checks the gateway certificate before calling the MCP handler. A
configured server token takes precedence. In delegated mode, the backend
requires a single GitLab token header from the authenticated gateway and
removes that header and `Authorization` before handing the request to the SDK.
The selected credential supplies GitLab requests for this call only.

```mermaid
---
title: gitlab-mcp · Shared review request · Current HTTPS backend
config:
    sequence:
        mirrorActors: false
---
sequenceDiagram
    participant H as MCP host
    participant G as Organization<br/>gateway
    participant S as HTTPS backend
    participant L as GitLab REST API

    H->>G: Send MCP read request with MCP credential
    G->>G: Authenticate caller, authorize route<br/>and replace delegation header
    G->>S: Forward MCP request over mTLS
    alt No configured server token and no valid delegation header
        S-->>G: HTTP 403
    else GitLab credential selected
        S->>S: Bind client and capability gate to this request
        S->>S: Check project and operation against policy
        S->>L: Check identity and project access<br/>with selected token
        alt GitLab authorization and policy allow the read
            S->>L: Read review data
            L-->>S: Review data
            S-->>G: Bounded MCP result
        else Read denied
            S-->>G: MCP tool error
        end
    end
    G-->>H: Return backend response
```

Participants are the MCP host, the external gateway, the Go backend and
GitLab. Solid arrows show calls. Dashed arrows show responses.
[Backend handler](../../cmd/gitlab-mcp/http.go) ·
[GLM-18 qualification](../backlog/README.md#glm-18--serve-shared-https-review-with-user-credentials)

### Approve an MR or discussion change

1. A staging tool checks capabilities, reads the relevant GitLab state and
   records a binding. The preview returns the request ID, exact payload,
   revision, state summary and expiration. At this point there has been
   no remote mutation.
2. In the native approval profile, the MCP client displays the preview and
   submits the operator's decision with the continuation for the same tool
   and arguments on the same connection. The server records acceptance on
   the original binding and returns the approved preview. The contributor
   profile records confirmation through the operator CLI.
3. `execute_write` gets the request ID and the preview payload, checks
   capabilities again and reconstructs the operation's state from GitLab.
   The store verifies session, project, operation, payload digest, policy
   revision, state digest, confirmation and expiry. A mismatch stops the
   attempt before a remote mutation.
4. Once the store consumes the approval, the handler attempts the GitLab call.
   The result distinguishes a completed response from an error after
   consumption. If GitLab may have accepted the request before the response
   was lost, inspect the MR or discussion in GitLab before staging another
   attempt. Reply and resolution use separate operations, so a failed
   resolution can be staged on its own after a successful reply.

Inline discussion execution checks the MR head against the binding and uses
the chosen diff version's base, start and head SHAs to construct the line
position. Local publishers with the `comment` policy, including workday
connections, can stage new discussions and replies. Local inline anchors
must match the current MR diff refs at staging and execution. The ledger
marks consumption before the GitLab outcome is known.
[Approval path](../backlog/README.md#glm-10--enforce-human-approval-for-remote-writes) ·
[MR and discussion operations](../backlog/README.md#glm-11--implement-mr-and-discussion-writes)

### Rebase and publish an already-pushed branch

The Keychain publishing profile, including the workday connector, stages a
rebase by MR IID. It reads the open MR and validates its source and target,
then fetches those two branches into the session's bare repository. Staging
prepares an exact candidate from the pushed source commits. Execution
rechecks both heads and publishes the approved commit with a source-branch
lease. Conflicts stop staging and a competing push fails the lease.
[Local operator procedure](../runbooks/local-review.md#rebase-an-existing-merge-request)

The managed stdio flow shown below requires a configured workspace. It also
fetches both refs for staging. At execution it fetches again to compare the
heads, then reruns the rebase and pushes with a source-branch lease.

```mermaid
---
title: gitlab-mcp · Rebase and publish · Component flow
config:
    sequence:
        actorMargin: 28
        width: 118
        mirrorActors: false
---
sequenceDiagram
    participant A as MCP host
    participant S as MCP server
    participant W as Git worker
    participant O as Approval CLI
    participant D as Approval ledger
    participant G as GitLab

    Note over S,W: Requires an injected workspace
    A->>S: Stage rebase
    S->>S: Check policy and resolve target
    S->>W: Prepare preview
    W->>G: Fetch source and target
    W->>W: Rebase in the managed workspace
    alt Source missing or conflict
        S-->>A: Staging failed
    else Preview ready
        S->>D: Store input heads and preview digest
        S-->>A: Preview and request ID
        O->>D: Record confirmation
        A->>S: Execute approved preview
        S->>S: Recheck capabilities
        S->>W: Re-fetch to verify input heads
        W->>G: Fetch source and target
        S->>D: Check binding and consume approval
        alt Binding refused
            S-->>A: Denial before push
        else Approval consumed
            S->>W: Rebase again and publish
            W->>G: Push with source-head lease
            G-->>W: Push response
            S-->>A: Report published head or failure
        end
    end
```

The Git worker uses the managed workspace. The operator approval CLI interacts
with the ledger over the filesystem. Solid arrows show calls and dashed arrows
show responses. Workspace integration, exact published-head verification and
the real GitLab path are qualification items. [Rebase handlers](../../internal/tools/writes.go) ·
[GLM-12](../backlog/README.md#glm-12--implement-bounded-branch-fetch-push-and-rebase)

## 7. Deployment View

```mermaid
---
title: gitlab-mcp · Deployment view · Current launch profiles
---
flowchart TB
    subgraph local["Local stdio profile"]
        subgraph machine["MCP host environment"]
            host["MCP client [Application]"]
            stdio["gitlab-mcp serve<br/>[Go process]"]
            host -->|"Launches server [stdio MCP]"| stdio
        end
    end

    subgraph approved["Keychain-approved local Docker profiles"]
        keychain["macOS login Keychain [Data store]"]
        localClient["MCP client [Application]"]
        subgraph docker["Local review container"]
            review["gitlab-mcp serve-local-review<br/>[Go process]"]
        end
        localClient -->|"Requests operator approval [macOS security command]"| keychain
        keychain -->|"Supplies an approved credential [private stdin pipe]"| review
        localClient -->|"Launches server [stdio MCP]"| review
        subgraph publishDocker["Local publishing container"]
            publish["gitlab-mcp serve-local-publish<br/>[Go process]"]
        end
        operator["Approval CLI [Operator process]"]
        ledger["Approval ledger [Data store]"]
        keychain -->|"Supplies an approved credential [private stdin pipe]"| publish
        localClient -->|"Launches server [stdio MCP]"| publish
        operator -->|"Approves one preview [local filesystem]"| ledger
        publish -->|"Records and consumes approval [mounted filesystem]"| ledger
        connector["Workday connector container<br/>[gitlab-mcp connect-local]"]
        workday["Workday publishing container<br/>[gitlab-mcp serve-local-publish]"]
        keychain -->|"Supplies one approved credential [private stdin pipe]"| workday
        localClient -->|"Launches per-chat connection [stdio MCP]"| connector
        connector -->|"Connects to workday [private Unix socket]"| workday
        workday -->|"Records separate chat approvals [mounted filesystem]"| ledger
    end

    subgraph shared["Shared HTTPS profile"]
        caller["MCP client [Application]"]
        gateway["Organization gateway<br/>[External application]"]
        subgraph private["Private backend environment"]
            web["gitlab-mcp serve-http<br/>[Go process]"]
        end
        caller -->|"Public MCP endpoint [HTTPS]"| gateway
        gateway -->|"Private /mcp route [mutual TLS]"| web
    end

    gitlab["Self-managed GitLab [External system]"]
    stdio -->|"GitLab REST [HTTPS]"| gitlab
    review -->|"GitLab REST [HTTPS]"| gitlab
    publish -->|"Git and GitLab REST [HTTPS]"| gitlab
    workday -->|"Git and GitLab REST [HTTPS]"| gitlab
    web -->|"GitLab REST [HTTPS]"| gitlab
```

Boxes group the alternative launch profiles and show where their processes
run. Arrows show process launch or network requests. The operator limits
access to the private backend environment to the gateway path.

Every policy file names exactly one launch profile (`stdio`,
`local-review`, `shared-review`) and the policy schema has exactly one
version (2): each entry point refuses a policy that declares another
profile instead of guessing the launch mode, and the retired policy layout
is rejected with its migration path
([Configuration reference](../config/reference.md)).

| Profile | Runtime and state | Qualification |
| --- | --- | --- |
| Local stdio review | One Go process per launch, standalone or in Docker. Reads policy and a startup token, and writes protocol traffic to stdout. The normal review path uses no ledger or repository mount. | SDK and packaging smoke evidence exists. Live read qualification is tracked in [GLM-14](../backlog/README.md#glm-14--exercise-runbooks-and-qualify-a-release-candidate). |
| Keychain-approved local review | The Mac launch confirms access to a Keychain item and sends the credential to one Docker stdio process through a private pipe. The approved connection defaults to 15 minutes. The operator can configure up to eight hours. The process keeps the credential in memory and exits on disconnect or expiry. | Live client and GitLab qualification is tracked in [GLM-19](../backlog/README.md#glm-19--approve-one-local-read-only-session). |
| Keychain-approved local publishing | A separate Docker stdio process prepares commits in a temporary bare workspace. Each first push, existing branch update, MR rebase, new discussion, and reply requires its own approval in the mounted ledger. | [GLM-17](../backlog/README.md#glm-17--import-an-operator-selected-local-commit-for-first-push) and [GLM-12](../backlog/README.md#glm-12--implement-bounded-branch-fetch-push-and-rebase) record evidence by operation. |
| Keychain-approved workday | The operator starts one publishing process. Network-disabled connectors share its private Docker socket while keeping a different approval binding for each chat. The workday expires at a fixed deadline. | [GLM-19](../backlog/README.md#glm-19--approve-one-local-read-only-session) records fixture evidence and live qualification. |
| Shared HTTPS review | A private Go listener serving `/mcp`, plus an external gateway. The backend loads policy, certificates and an optional server token at startup. It uses stateless MCP. | Local mTLS fixtures and CLI initialization are recorded. Live gateway and GitLab acceptance remains open in [GLM-18](../backlog/README.md#glm-18--serve-shared-https-review-with-user-credentials). |
| Contributor profile | Docker launch with restricted egress for the server and its Git children, an operator-owned ledger directory, and managed writable Git storage. The image carries native git; the process attaches the workspace only when launched with the double opt-in (`--approval-store` + `--enable-writes` plus `--workspace-dir`). | Local network isolation, component tests and MCP-level registration tests cover parts of the design. End-to-end rebase through the containerized entry point against real GitLab remains unexercised. Qualification remains under [GLM-09](../backlog/README.md#glm-09--verify-gitlab-only-runtime-egress), [GLM-10](../backlog/README.md#glm-10--enforce-human-approval-for-remote-writes) and [GLM-12](../backlog/README.md#glm-12--implement-bounded-branch-fetch-push-and-rebase). |

The same source revision builds the standalone binary and non-root image.
Artifact startup, mounts, rollback and environment checks live in
[Packaging and deployment](../packaging.md), the
[gateway runbook](../runbooks/shared-http.md) and the
[egress runbook](../runbooks/egress.md).

## 8. Cross-cutting Concepts

### Authorization and credential lifetime

Effective permissions depend on policy, token evidence, GitLab role and the
operation. An introspection failure can leave an authorized review read
available if the GitLab project and resource checks succeed. Writes need fresh
scope evidence and sufficient project role. The Keychain-approved local profile
can verify read access with a one-branch request when a private or internal
project response has no membership level. GitLab authorizes each subsequent
resource request. The local publishing profile checks the configured project,
feature prefix and push service before asking for approval. A first push binds
the prepared commit and MR details. An update binds the existing MR, current
source head and the exact local commit. The push lease requires that head
to remain current. A policy that enables `comment` also exposes replies to
existing discussions, with a separate approval bound to the MR head, thread
and reply. Local publishing can request confirmation through a trusted
MCP client that supports form elicitation. The confirmation form requires
an explicit **Approve** selection. The server records that client decision
against the existing preview and checks the session, immutable payload and
current GitLab state before execution. GitLab authorizes each write at
execution.
[Local publishing decision](adr/0005-local-publish-approval.md)

Discovery is separate from
authorization: appearing in a tool list does not guarantee that a particular
project or operation will pass the gate.

Stdio's gate belongs to its process credential and reuses evidence for up to
15 minutes. The HTTPS gate belongs to one request and one selected token.
A server-token deployment gives admitted users
the same GitLab identity and relies on the gateway to authorize access to that
shared identity. [Capability gate](../../internal/capabilities/capabilities.go) ·
[HTTPS credential decision](adr/0002-shared-https-credentials.md)

### Egress and resource limits

REST calls go through the configured HTTPS origin and path prefix with
certificate and hostname verification. The client rejects redirects and uses
only a deliberately configured proxy. This controls REST destinations. The
qualified Docker profile also needs runtime egress restrictions covering child
processes. [REST transport](../../internal/gitlab/transport.go) ·
[Egress runbook](../runbooks/egress.md)

GitLab JSON decoding is limited to 4 MiB per response, and paginated reads
default to ten pages. Review diff text has a 256 KiB result budget and a
64 KiB per-file budget. Repository text, diffs, MR descriptions and comments
are data from GitLab. Workflow overrides and templates are deliberately
selected by operator policy and use the same project read boundary.
[REST limits](../../internal/gitlab/transport.go) ·
[Review output limits](../../internal/tools/tools.go) ·
[Workflow prompts](../../internal/tools/prompts.go)

### State, audit and recovery

| State | Lifetime and owner |
| --- | --- |
| Effective policy | In memory from startup. The operator manages the source file. The revision covers the resolved rules: schema, profile, connection settings, project membership, operations, approvals, targets and workflow references, over sorted sets. |
| Credential evidence | Held by the applicable capability gate. In stdio it can be reused within the freshness window. Shared HTTPS starts a fresh gate for each request. |
| Approval metadata | A local JSON file carries digests, timestamps, confirmation and consumption. The client re-presents the preview payload. Requests expire after 15 minutes by default. Consumption records an attempt and GitLab holds the outcome. |
| MR, discussion and ref state | GitLab is authoritative. Resolve uncertain write outcomes by reading current GitLab state. |
| Managed Git workspace | Local worker state for fetched refs, the candidate branch and Git credential helper. It belongs to the proposed contributor deployment. |

Startup diagnostics go to stderr. Policy validation prints a redacted summary
and requires no GitLab call. The operator provisions secrets separately from
the artifact and policy. [Startup and validation](../../cmd/gitlab-mcp/main.go) ·
[Approval persistence](../../internal/approval/approval.go) ·
[Configuration reference](../config/reference.md)

## 9. Architecture Decisions

[ADR-0001](adr/0001-first-supported-profile.md) establishes the initial supported
profile and its approval and credential model.
[ADR-0002](adr/0002-shared-https-credentials.md) extends the transport boundary
for shared HTTPS review.
[ADR-0003](adr/0003-write-enablement-and-approval-counts.md) attests write
enablement, moves the image to an Alpine runtime with native git, and caps
approval counts at 1 until the channel can authenticate distinct approvers.
[ADR-0004](adr/0004-local-keychain-read-approval.md) binds Keychain approval
to one local read-only stdio connection.
The [ADR index](adr/README.md) records decision status.

[ADR-0005](adr/0005-local-publish-approval.md) adds the separate opt-in local
publishing profile and its approval boundary.
[ADR-0006](adr/0006-local-workday-session.md) shares one approved GitLab
credential across local connections with a fixed deadline.

## 10. Quality Requirements

| Quality | Scenario and expected outcome | Evidence and remaining scope |
| --- | --- | --- |
| Review provenance | Given an MR with several diff versions, a reviewer can request a specific version and tie discussion anchors to the reviewed revision. An oversized result identifies truncation. | Local tool and SDK coverage. Real client and GitLab evidence is tracked in [GLM-08](../backlog/README.md#glm-08--deliver-review-reads-and-template-resources) and [GLM-14](../backlog/README.md#glm-14--exercise-runbooks-and-qualify-a-release-candidate). |
| Caller isolation | Two authenticated gateway callers with different GitLab access get results for their selected identities. A missing delegated token in delegated mode gives HTTP 403. Both tool lists are read-only. | Local mTLS and credential fixtures. End-to-end gateway isolation is a [GLM-18](../backlog/README.md#glm-18--serve-shared-https-review-with-user-credentials) acceptance criterion. |
| Local read consent | The operator confirms Keychain access for one read-only stdio connection. The container ends access on disconnect or expiry. | [Local review runbook](../runbooks/local-review.md) records the exercise and remaining qualification. |
| Destination control | A GitLab redirect is rejected. In the intended write runtime, an approved destination works and an unapproved destination fails from both the server and a native Git child. | REST fixtures and local Docker network shape evidence. Runtime with GitLab and native Git is open in [GLM-09](../backlog/README.md#glm-09--verify-gitlab-only-runtime-egress). |
| Approval safety | A staged request can authorize at most one mutation attempt. Unapproved, expired, modified, stale and replayed requests stop before mutation. A lost response can be reconciled from GitLab. | Local fixtures include a race on a single store, a separate-process operator approval and concurrent two-handle staging. The real host still needs the end-to-end checks in [GLM-10](../backlog/README.md#glm-10--enforce-human-approval-for-remote-writes) and [GLM-14](../backlog/README.md#glm-14--exercise-runbooks-and-qualify-a-release-candidate). |
| Safe publication | A rebase conflict stops staging. A changed input head requires a new preview. A competing source push is rejected by the lease. | Local native Git evidence covers conflict and lease rejection. Qualified Docker and GitLab paths remain open in [GLM-12](../backlog/README.md#glm-12--implement-bounded-branch-fetch-push-and-rebase). |
| Operability | An operator can validate policy offline, identify the effective revision and roll back using a matching artifact and policy. | Offline validation and packaging smoke are recorded. A second-operator walkthrough is tracked in [GLM-14](../backlog/README.md#glm-14--exercise-runbooks-and-qualify-a-release-candidate). |

## 11. Risks and Technical Debt

| Risk or gap | Consequence and owning work |
| --- | --- |
| Operator and server share the ledger across processes | Resolved at the store level: every ledger operation takes an exclusive flock on the store's lock file, reloads the ledger from disk and saves before deciding, so an approval recorded by the operator CLI process is visible to the running server. Proven by a separate-process approval test and concurrent two-handle staging. End-to-end confirmation evidence with a real client and host stays in [GLM-10](../backlog/README.md#glm-10--enforce-human-approval-for-remote-writes) and [GLM-14](../backlog/README.md#glm-14--exercise-runbooks-and-qualify-a-release-candidate). |
| Approval counts above 1 are unenforceable | Closed by failing closed: policy validation rejects `requiredApprovals` above 1 (floor or per project) because the ledger records a single operator confirmation and cannot authenticate distinct approvers. Enforcing real multi-approver counts lands with the authenticated channel in [GLM-10](../backlog/README.md#glm-10--enforce-human-approval-for-remote-writes) and [GLM-14](../backlog/README.md#glm-14--exercise-runbooks-and-qualify-a-release-candidate). [Policy resolution](../../internal/config/config.go) |
| Write registration rests on an operator attestation | Writes register only under the double opt-in: `--approval-store` plus `--enable-writes`, whose help and startup log state that the operator attests the qualified launch profile (GLM-09). The binary cannot verify the host's network controls itself, so the attestation is deliberate but not machine-checked; qualification must establish the operator-controlled launch boundary in [GLM-09](../backlog/README.md#glm-09--verify-gitlab-only-runtime-egress) and [GLM-10](../backlog/README.md#glm-10--enforce-human-approval-for-remote-writes). |
| Managed stdio rebase recomputes its candidate | The managed stdio executor reruns rebase without comparing the resulting commit with the previewed commit. The Keychain publishing executor publishes the retained candidate. Real GitLab qualification for both flows belongs to [GLM-12](../backlog/README.md#glm-12--implement-bounded-branch-fetch-push-and-rebase). |
| A consumed approval can precede an unknown GitLab outcome | A network error can obscure whether the MR, discussion or source ref changed. Recovery needs GitLab-side reconciliation before a new attempt. [GLM-14](../backlog/README.md#glm-14--exercise-runbooks-and-qualify-a-release-candidate) owns the exercised recovery procedure. |
| Delegated access depends on the external gateway | Caller authentication, correct credential replacement and private routing need evidence from the deployment. The backend fixture verifies its side of that boundary. [GLM-18](../backlog/README.md#glm-18--serve-shared-https-review-with-user-credentials) owns shared acceptance. |

## 12. Glossary

| Term | Meaning |
| --- | --- |
| Integration branch | The configured default target for feature work, typically `main`. |
| Release target | A versioned stabilization branch, generally `release/<semver>`, selected under project target rules. |
| Organization policy | Operator-managed rules covering the GitLab origin, project scope, permitted operations, targets and workflow selection. |
| Policy revision | A digest identifying the resolved rules covered by the revision calculation. Staged approvals carry this value. |
| Effective capabilities | Actions allowed by project policy, credential evidence and GitLab role, subject to GitLab's checks on the actual request. |
| Diff version | A GitLab MR snapshot identified by a version ID and its base, start and head commits. |
| Approval binding | The stored identity of a staged request: session, project, operation, payload digest, policy revision, state digest and expiry. |
| Delegated GitLab credential | A GitLab-issued access token selected by the organization gateway on behalf of an authenticated MCP caller. |
| Managed workspace | A server-owned local repository used to fetch refs, prepare a rebase and publish its candidate. |
| Push lease | A Git condition that updates a branch only if its remote head still matches an expected commit. |
