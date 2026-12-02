# Organization policy reference

The organization policy is one schema-versioned YAML file, owned by the
operator and loaded once at startup (GLM-15). Manage secrets separately from
policy. Stdio reads its launch token from `gitlab.tokenEnv`. The shared HTTPS
backend can use a configured server token or the request's GitLab credential
from the [organization gateway](../runbooks/shared-http.md).

## File layout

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
and weak approvals fail preflight with actionable errors.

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
