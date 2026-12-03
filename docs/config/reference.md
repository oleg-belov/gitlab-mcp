# Organization policy reference

The organization policy is one schema-versioned file, owned by the operator
and loaded once at startup (GLM-15). Manage secrets separately from policy.

- **Schema v1** is the contract the serving entry points run today: stdio
  reads its launch token from `gitlab.tokenEnv`, and the shared HTTPS backend
  uses a configured server token or the request's GitLab credential from the
  [organization gateway](../runbooks/shared-http.md).
- **Schema v2** is the config-first contract in the next section. Its parser,
  resolver, revision and diagnostics ship in `internal/config`
  (`ParsePolicy`/`LoadPolicy`); binding v2 profiles to the launch entry
  points, the CLI commands and migration land with CFG-03/04/05. A v2 file is
  **not** yet a supported server launch configuration.

## Schema v2: profiles, precedence, and limits (CFG-01)

v2 makes omission, inheritance, explicit denial and unsupported operations
distinguishable. YAML and JSON are interchangeable representations of one
contract: both decode through the same strict parser and resolve to the same
model and revision. Loading rejects unknown and duplicate keys, multiple
documents, explicit nulls, scalar type drift ("2" stays a string, never
coerced), YAML aliases, merge keys and custom tags, with a field path and a
remediation in every diagnostic. Parsing is bounded (256 KiB per file), and
diagnostics never contain credential values.

### Profiles

The operator explicitly chooses a profile; an omitted credential field is
never a mode switch. Credentials stay in the existing secret and launcher
paths, never in the policy file.

| Profile | Launch and credentials | Built-in ceiling |
| --- | --- | --- |
| `local-review` | The local macOS Keychain review launcher supplies a credential to its read-only backend. The policy parser never reads Keychain. | Review reads only. |
| `shared-review` | The authenticated shared HTTPS gateway supplies each request's GitLab credential. Existing transport and certificate requirements are retained. | Review reads only, even when a user has a GitLab write role. |

### Fields

| Field | Meaning and default |
| --- | --- |
| `schemaVersion` | Required integer `2`. Dispatch sends v1 to its existing parser and resolver; unknown versions are rejected. |
| `profile` | Required. One of `local-review` or `shared-review`; determines transport compatibility and the credential source. |
| `connection.gitlabUrl` | Required self-managed HTTPS origin. No embedded credentials, query, fragment, or deployment subpath — the subpath belongs in `pathPrefix`. |
| `connection.pathPrefix`, `connection.caCertificate`, `connection.proxy` | Optional connection knobs reusing the existing parsing and trust rules (`pathPrefix` starts with `/` and has no trailing `/`; `proxy` is `http://`). Never silently dropped in a migration; launch TLS credentials stay outside this file. |
| `policy.defaults.operations` | Defaults to `[read]`. The existing operation names are recognized for clear diagnostics, but any write operation (`comment`, `write_branch`, `create_mr`) is rejected under either v2 profile. An explicit `[]` denies all. |
| `policy.defaults.targets.default` | Defaults to `main`. |
| `policy.defaults.targets.allowed` | When omitted, defaults to the resolved default branch alone. An explicit empty list is invalid; disable project access through operations or remove the project. The resolved default must be listed. |
| `policy.projects` | Map keyed by exact GitLab project path. Omitted or empty means no access — omission from the map is never a grant. An entry of `{}` inherits the resolved defaults. |
| `policy.projects.<id>.operations` | Omitted inherits the organization operations. A list narrows them; `[]` denies all operations for the project. A project cannot add an operation absent from the organization ceiling. |
| `policy.projects.<id>.targets` | Each omitted field inherits the resolved organization target setting. An explicit `allowed` list replaces that project's inherited list; it is operator-authored policy, not a request-time override and not a way around GitLab permissions. The resolved default must be listed. |
| `workflow.reviewPrompt` | Optional repository-relative prompt reference using the existing fetch and validation rules. Omit for the built-in review workflow. |
| `workflow.projects.<id>.mrTemplate`, `mrTemplateRef` | Optional MR-template reference and ref, for projects already in the policy map (orphan keys are rejected). Workflow settings affect presentation, never permissions. |

There is no v2 `requireApproval` field or approval count: neither v2 profile
can execute a write. Release-specific target selection stays v1; migration
(CFG-05) must not translate it by silently dropping it.

### Resolution and denial rules

1. Resolve the built-in profile ceiling, apply the config defaults, resolve
   project overrides. A file with no approved projects permits no project
   operations.
2. Enforcement applies the profile ceiling, project membership, project
   operations and target list. Invalid configuration is rejected before any
   server binds or registers tools. GitLab authorization is a separate
   mandatory check on the selected identity at use time; unknown or
   unavailable access is not a grant.
3. Rejected inputs: unknown/duplicate keys, multiple documents, null policy
   values, wrong types, invalid project paths or branch refs, patterns and
   wildcards, orphan workflow project keys, non-permitted default branches,
   and any write operation. Existing ref validation is reused — v2
   introduces no second branch syntax. Diagnostics name the field path and a
   remediation, without credential values.

Example of a targeted error:

```text
config: policy.projects.platform/api.operations: create_mr exceeds the
shared-review profile; remove it. No write-enabled v2 profile is available
```

### Decision matrix (Example B)

For [examples/config/v2-shared-pilot.yaml](../../examples/config/v2-shared-pilot.yaml)
(identical JSON twin beside it):

| Request | Config result | What still needs checking |
| --- | --- | --- |
| Read `platform/api` on `main` | Eligible under config | The caller's GitLab access. |
| Read `platform/web` on `release/1.2` | Eligible; default remains `main` | GitLab access and whether the ref exists. |
| Read `platform/paused` | Blocked: explicitly no operations | Nothing — no GitLab call for the denied request. |
| Read `platform/new-repo` | Blocked: project not listed | Nothing. |
| Open an MR on `platform/api` | Blocked: profile is read-only | Approval is not an available workaround. |

### Deliberate v1 → v2 differences

- **Empty operations list.** In v1 an explicit empty `permittedOperations`
  list *inherits* the organization baseline; in v2 the same list is an
  *explicit denial*. A migrated project that intends inheritance must omit
  the field.
- **No credentials in the file.** v2 has no `tokenEnv`; the profile names the
  credential source instead.
- **No approval or release-routing fields.** Writes and release routing stay
  v1; nothing in v2 reinterprets the v1 approval floor or ledger.
- **Distinct revisions.** v2 revisions carry the `policy2-` prefix; a v1 hash
  is never equal to a v2 hash. Migration compares resolved behavior, not
  hashes, and approval records never cross schema, profile or runtime
  boundaries.

### Revision semantics (v2)

The v2 revision digests the resolved rules: profile, connection (URL,
prefix, CA bundle, proxy), project membership, effective operations and
targets, and workflow references, all over sorted sets. Comments, key order,
formatting and equivalent list order keep the revision; semantic changes move
it. Cosmetic-only edits are activation-neutral.

### Fixtures

- Example A (minimal local reviewer):
  [examples/config/v2-minimal-local.yaml](../../examples/config/v2-minimal-local.yaml)
- Example B (shared pilot) in both formats:
  [examples/config/v2-shared-pilot.yaml](../../examples/config/v2-shared-pilot.yaml) ·
  [examples/config/v2-shared-pilot.json](../../examples/config/v2-shared-pilot.json)
- Legacy v1 fixtures used by the compatibility tests:
  [examples/config/organization.yaml](../../examples/config/organization.yaml) ·
  [examples/config/organization-override.yaml](../../examples/config/organization-override.yaml)

## File layout (schema v1)

| Key | Meaning |
| --- | --- |
| `schemaVersion` | Must be `1` (the only supported version; others are rejected) |
| `gitlab.origin` | HTTPS origin of the self-managed GitLab, no query/fragment |
| `gitlab.pathPrefix` | Optional deployment path prefix (starts with `/`, no trailing `/`) |
| `gitlab.caCertificate` | Optional PEM bundle path for the internal CA |
| `gitlab.tokenEnv` | Environment variable name (`A-Z0-9_`). Required for `serve` with a policy. In shared HTTPS mode, an omitted name or empty variable selects the gateway-provided user credential per request. Leave it unset for [local Keychain approval](../runbooks/local-review.md). |
| `defaults.integrationBranch` | Default work target, `main` when unset |
| `defaults.permittedOperations` | Organization baseline; one of `read`, `comment`, `write_branch`, `create_mr` |
| `defaults.requiredApprovals` | Minimum human approvals for writes (approval floor). Use `1`, `0`, or leave unset. `0` is equivalent to leaving the floor unset. Validation rejects negative counts and counts above `1` (GLM-10). |
| `workflow.reviewPrompt` | Optional organization review-workflow document reference (GLM-13) |
| `projects[].id` | GitLab project path (`group/project`) — the allowlist |
| `projects[].targets.default` | Project work target (defaults to the integration branch) |
| `projects[].targets.permitted` | Branches a request may target; `default` must be a member |
| `projects[].targets.releaseTarget` | Active release branch for fix-classified work |
| `projects[].permittedOperations` | Narrows the baseline; may never expand it |
| `projects[].requiredApprovals` | May only increase the floor; must be `1` or unset (see the floor above) |
| `projects[].templates.mrTemplate` / `mrTemplateRef` | Repository-relative MR template path and ref |

See [examples/config/organization.yaml](../../examples/config/organization.yaml)
and the override fixture
[examples/config/organization-override.yaml](../../examples/config/organization-override.yaml)
(target + template change per ADR-0001). For `workflow.reviewPrompt`, copy and
edit the example organization review workflow
[examples/workflow/review.md](../../examples/workflow/review.md) — it shows how
an organization inserts review steps and overrides the evidence the MR draft
must contain. When configured, the document is fetched from each project's
repository (default branch) and prepended to the default workflow prompts.

## Precedence

1. Built-in server defaults (`main`, `read` only, no approvals recorded).
2. Organization `defaults`.
3. Per-project policy — **narrowing only**: a project entry cannot expand the
   allowlist, add operations beyond the baseline, or lower the approval floor.
   Tool arguments, repository documents and project overrides can never widen
   policy; the capability gate (GLM-07) re-enforces the same constraints at
   execution.

## Validation and preflight

```sh
gitlab-mcp validate --config examples/config/organization.yaml
```

Runs the full validation without GitLab access and prints the redacted
effective policy summary with its **policy revision**. Unknown keys,
unsupported schema versions, conflicting targets, out-of-baseline operations
and weak approvals fail preflight with actionable errors. The CLI runs the
v1 path today; v2-aware output (schema, profile, credential source, provenance)
lands with CFG-04.

## Revision semantics

The revision digest covers the resolved rules (projects, targets, operations,
approvals, templates, origin). Cosmetic edits keep the revision stable;
semantic changes move it. The server binds every approval to the revision
active at staging (GLM-10), so a policy change invalidates outstanding
approvals — either by restart or by revision mismatch at execution time.

## Upgrade and rollback

**Upgrade (schema or policy change):**

1. Run `gitlab-mcp validate --config <new-file>` against the new file on the
   operator workstation; resolve every reported error.
2. Deploy the new file to the config location (read-only mount for Docker).
3. Restart the server process/container. Policy takes effect at restart;
   outstanding approvals from the old revision are invalidated by design.
4. Re-check the printed revision against the one recorded in the approval
   audit trail.

**Rollback:**

1. Restore the previous policy file (keep the old file under version control
   or beside the new one, e.g. `organization.yaml.bak-<revision>`).
2. Restart the server; the printed revision must match the pre-change value.
3. Approvals issued under the old revision become valid again only when
   re-staged after the restart — never replay approval records across
   revisions.

## Known gaps

- Organization workflow prompt documents are loaded at prompt time from the
  project repository (GLM-13); there is no caching yet.
