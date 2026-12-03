# Organization policy reference

The organization policy is one schema-versioned file, owned by the operator
and loaded once at startup (GLM-15). The canonical schema is **version 2**,
implemented by `internal/config` (`config.Load`/`config.Parse`). The
deprecated v1 layout stays readable for migration this release with its
original semantics and revision (see
[Migrating from the deprecated v1 layout](#migrating-from-the-deprecated-v1-layout)).
Manage secrets separately from policy — `connection.tokenEnv` only names the
environment variable that carries the GitLab token, and the local profiles
keep it unset in favor of their launcher or gateway paths.

## Launch profiles

The operator explicitly chooses a profile; an omitted credential field is
never a mode switch. Each launch entry point accepts only its own profile
and refuses a mismatched file rather than guessing the intended launch mode.

| Profile | Entry point | Launch and credentials | Ceiling |
| --- | --- | --- | --- |
| `stdio` | `gitlab-mcp serve` | Direct stdio; the credential is read at startup from the environment variable named by `connection.tokenEnv`. Staged writes additionally require the operator's `--approval-store` **and** `--enable-writes` launch flags. | What the policy grants; writes only with the double opt-in. |
| `local-review` | `serve-local-review`, `serve-local-publish` | The local macOS Keychain launcher supplies a credential over a private pipe. The policy parser never reads Keychain; `connection.tokenEnv` must stay unset. Publishing requires the write operations and one approval in the policy plus its launch flags. | Review reads, or the bounded local publish workflow. |
| `shared-review` | `serve-http` | The authenticated shared HTTPS gateway supplies each request's GitLab credential; `connection.tokenEnv` is rejected under this profile, so every request is served with the caller's own identity. Existing transport and certificate requirements are retained. | Review reads only: the entry point refuses a policy that grants write operations. |

## Fields

| Field | Meaning and default |
| --- | --- |
| `schemaVersion` | Required unquoted integer `2` for the canonical schema. `1` dispatches to the deprecated-layout parser (accepted for migration); anything else is rejected. |
| `profile` | Required. One of `stdio`, `local-review`, `shared-review`; determines transport compatibility and the credential source. |
| `connection.gitlabUrl` | Required self-managed HTTPS origin. No embedded credentials, query, fragment, or deployment subpath — the subpath belongs in `pathPrefix`. |
| `connection.pathPrefix` | Optional deployment path prefix (starts with `/`, no trailing `/`). |
| `connection.caCertificate` | Optional PEM bundle path for the internal CA. |
| `connection.proxy` | Optional deliberate forward-proxy URL (`http://`). Environment proxies are ignored. |
| `connection.tokenEnv` | Optional environment variable name (`A-Z0-9_`) carrying the GitLab token. Required in practice for the `stdio` profile; must stay unset for the local profiles and is rejected for `shared-review`, whose gateway supplies per-user credentials. The value never appears in the file and is never logged. |
| `policy.defaults.operations` | Organization baseline. Defaults to `[read]`. One of `read`, `comment`, `write_branch`, `create_mr`. An explicit `[]` denies all. |
| `policy.defaults.requiredApprovals` | Approval floor: `0` (unset) or `1`. The approval channel records one operator confirmation and cannot authenticate distinct approvers, so higher counts are rejected (GLM-10). |
| `policy.defaults.targets.default` | Default work target, `main` when unset. |
| `policy.defaults.targets.allowed` | When omitted, defaults to the resolved default branch alone. An explicit empty list is invalid; the resolved default must be listed. |
| `policy.projects` | Map keyed by exact GitLab project path. Omitted or empty means no access — omission from the map is never a grant. An entry of `{}` inherits the resolved defaults. |
| `policy.projects.<id>.operations` | Omitted inherits the organization operations. A list narrows them; `[]` denies all operations for the project. A project cannot add an operation absent from the organization ceiling. |
| `policy.projects.<id>.requiredApprovals` | Optional; `0` or `1`. May not lower the organization floor. |
| `policy.projects.<id>.targets.default` | Project work target (defaults to the resolved default). |
| `policy.projects.<id>.targets.allowed` | Branches a request may target; each omitted field inherits the resolved organization target setting, an explicit list replaces the inherited one, and the resolved default must be listed. This is operator-authored policy, not a request-time override and not a way around GitLab permissions. |
| `policy.projects.<id>.targets.releaseTarget` | Active release branch for fix-classified work; must be a member of the allowed list. |
| `workflow.reviewPrompt` | Optional repository-relative prompt reference using the existing fetch and validation rules. Omit for the built-in review workflow. |
| `workflow.projects.<id>.mrTemplate`, `mrTemplateRef` | Optional MR-template reference and ref, for projects already in the policy map (orphan keys are rejected). Workflow settings affect presentation, never permissions. |

## Precedence

1. Built-in ceiling (`read` only, `main`, no approvals recorded).
2. Organization `defaults`.
3. Per-project policy — **narrowing only**: a project entry cannot expand the
   allowlist, add operations beyond the baseline, or lower the approval
   floor. Tool arguments, repository documents and project overrides can
   never widen policy; the capability gate (GLM-07) re-enforces the same
   constraints at execution, and the entry point profile checks constrain
   what a launch can honor at all.

Every effective setting carries its provenance — `builtin`, `defaults` or
`project` — so diagnostics can answer "why does this apply".

## Strict decoding

Loading is offline and strict. Rejected with a field path and a remediation:
unknown and duplicate keys, multiple documents, explicit nulls, scalar type
drift (a quoted `"2"` stays a string, never coerced), YAML aliases, merge
keys and custom tags, invalid project paths or branch refs, patterns and
wildcards, orphan workflow project keys, non-permitted default or release
branches, approval counts outside `0–1`, and origins that violate the
existing HTTPS trust boundary. Credential values never appear in errors.

## Decision matrix (Example B)

For [examples/config/v2-shared-pilot.yaml](../../examples/config/v2-shared-pilot.yaml)
(identical JSON twin beside it), launched through `serve-http`:

| Request | Config result | What still needs checking |
| --- | --- | --- |
| Read `platform/api` on `main` | Eligible under config | The caller's GitLab access. |
| Read `platform/web` on `release/1.2` | Eligible; default remains `main` | GitLab access and whether the ref exists. |
| Read `platform/paused` | Blocked: explicitly no operations | Nothing — no GitLab call for the denied request. |
| Read `platform/new-repo` | Blocked: project not listed | Nothing. |
| Open an MR on `platform/api` | Blocked: the shared-review entry point refuses write-enabled policies | Approval is not an available workaround. |

Under the `stdio` profile the same policy could grant `create_mr`; staging
would then still require the approval ledger, the `--enable-writes`
attestation and the capability gate.

## Revision semantics

The schema 2 revision digest (prefix `policy2-`) covers the resolved rules:
profile, connection (URL, prefix, CA bundle, proxy), project membership,
effective operations, approvals, targets and workflow references, all over
sorted sets. Comments, key order, formatting and equivalent list order keep
the revision; semantic changes move it. A schema 1 file keeps its original
`policy-` digest, computed by the retired v1 algorithm over the v1-resolved
rules, so an unchanged legacy file keeps its revision while it is supported.
The server binds every approval to the revision active at staging (GLM-10),
so a policy change invalidates outstanding approvals. Approvals never cross
schema, profile or runtime boundaries — in particular, a migration from a v1
file to its schema 2 equivalent moves the revision and expires pending v1
approvals by design.

## Preflight commands

```sh
gitlab-mcp init --profile shared-review --gitlab-url https://gitlab.example.internal \
  [--project platform/api]... [--format yaml|json]  # starter policy on stdout
gitlab-mcp validate --config examples/config/organization.yaml [--format text|json]
gitlab-mcp doctor --config examples/config/organization.yaml
```

- **init** prints a minimal, valid starter policy to stdout. `--project` is
  repeatable; without it the allowlist is empty, so there is no project
  access. No
  files are written, no services start, no credentials are requested, and
  the output carries no secret values (the stdio profile names the token
  environment variable, never a token). Every generated file revalidates
  through the same strict loader before it is printed.
- **validate** runs the full offline validation and prints the redacted
  effective-policy summary: schema, revision, profile, credential source,
  origin, whether the token environment variable is set, and per-project
  rules with provenance (`builtin`, `defaults` or `project`). `--format
  json` emits the same summary as structured JSON; diagnostics go to stderr
  and invalid configuration exits nonzero.
- **doctor** is offline by default: it states the file's intent (profile,
  credential source, revision, per-project rules) and labels runtime
  status, GitLab access and the running revision as **not checked**. No
  network request, TLS handshake or Keychain prompt happens during the run;
  a token environment variable is reported only by name and set/unset.

## Migrating from the deprecated v1 layout

Schema 1 is deprecated and stays readable for migration this release: every
launch entry point accepts a v1 file with its original semantics and prints a
deprecation warning, and an unchanged v1 file keeps its policy revision, so
outstanding approvals stay valid. Schema 2 is the canonical format this
release writes and qualifies; `validate` carries the deprecation note and the
parser's rejection of a v2-shaped file names every rename. Apply them once:

1. `schemaVersion: 2` and add `profile:` (`stdio` for the direct server,
   `local-review` for the Keychain launcher paths, `shared-review` for the
   gateway backend).
2. `gitlab.origin` → `connection.gitlabUrl`; `gitlab.pathPrefix`,
   `gitlab.caCertificate`, `gitlab.proxy` and `gitlab.tokenEnv` move under
   `connection.` unchanged. (`shared-review` rejects `tokenEnv`: the gateway
   supplies a per-user credential.)
3. `defaults.integrationBranch` → `policy.defaults.targets.default` — the
   step that is easy to miss. Dropping it without a replacement silently
   retargets every project default to `main`, because that is the built-in
   fallback when no default target resolves. A per-project
   `targets.default` override keeps winning, exactly as in v1.
4. The `projects` list becomes a map keyed by the exact project path
   (`platform/app: {...}`); drop the `id` keys.
5. `permittedOperations` → `operations`; `targets.permitted` →
   `targets.allowed`.
6. `projects[].templates.mrTemplate` / `mrTemplateRef` →
   `workflow.projects.<id>.mrTemplate` / `mrTemplateRef`.
7. An explicit empty operations list now **denies** — in v1 it inherited the
   baseline. Omit the field where inheritance is intended.
8. `validate --config <file>`; resolve every reported error before rollout.

Approvals never replay across a migration: the v2 file computes its revision
with the v2 digest, so pending v1 approvals expire at the switch — by design,
since the resolved rules are what approvals bind to. Rollback of a policy
change stays file-based: restore the previous file, restart, and compare the
printed revision against the approval audit trail. Never replay approval
records across revisions.

## Fixtures

- Example A (minimal local reviewer):
  [examples/config/v2-minimal-local.yaml](../../examples/config/v2-minimal-local.yaml)
- Example B (shared pilot) in both formats:
  [examples/config/v2-shared-pilot.yaml](../../examples/config/v2-shared-pilot.yaml) ·
  [examples/config/v2-shared-pilot.json](../../examples/config/v2-shared-pilot.json)
- Full `stdio` example and the ADR-0001 override fixture:
  [examples/config/organization.yaml](../../examples/config/organization.yaml) ·
  [examples/config/organization-override.yaml](../../examples/config/organization-override.yaml)
- Local Keychain launch policies:
  [examples/local-keychain/review.yaml](../../examples/local-keychain/review.yaml) ·
  [examples/local-keychain/publish.yaml](../../examples/local-keychain/publish.yaml)

## Editor validation and autocomplete

[config.schema.json](config.schema.json) is a JSON Schema (draft 2020-12)
describing this contract. It is advisory — the parser remains the authority,
and `TestPolicySchemaMatchesParser` keeps the schema's key sets, enums and
patterns locked to the parser's own (the parser additionally rejects
constructs JSON Schema cannot express: multiple documents, duplicate keys,
nulls, empty strings, type drift, aliases, merge keys and custom tags).

- **YAML policies**: put a first-line directive in the file (the shipped
  examples already carry it) —
  `# yaml-language-server: $schema=../../docs/config/config.schema.json` —
  or map the schema to your policy file pattern in the editor's settings.
- **JSON policies**: associate the file pattern with the schema in the
  editor's settings. Do **not** embed a `"$schema"` key in the policy file:
  the parser rejects unknown keys, and `$schema` is not part of the policy
  contract.

## Known gaps

- Organization workflow prompt documents are loaded at prompt time from the
  project repository (GLM-13); there is no caching yet.
- Online doctor checks (scoped, read-only, explicit) remain future work
  (CFG-07). The v1→v2 migration preview command stays superseded: schema 1
  is parsed directly for migration (with its own semantics and revision), so
  there is nothing to preview — the deprecation note and the reference
  mapping above carry the move.
