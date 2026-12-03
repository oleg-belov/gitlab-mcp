# Packaging and deployment

Both packages build from the same revision with the same stdio entry point
(GLM-16):

| Artifact | Command | Contents |
| --- | --- | --- |
| Standalone binary | `mise run build` → `bin/gitlab-mcp` | static Go binary for the local platform |
| Container image | `mise run docker-build` → `gitlab-mcp:dev` | pinned Alpine, non-root, static binary plus native git for the rebase worker |

Neither artifact contains a token or an organization policy file; the image
build excludes docs, scripts and example fixtures. Both smoke checks run
offline: `mise run smoke` (binary) and `mise run docker-smoke` (image:
build + `--version` + preflight validate from a read-only mount + MCP
discovery through the container).

## Identity of a build

Plain builds report version `dev` (`gitlab-mcp --version`). Release builds
stamp the artifact version (`go build -ldflags` / release pipeline, GLM-14);
upgrade and rollback are keyed to that artifact version **plus** the policy
revision printed at startup — a policy change without an artifact change is
still a deployment change.

## Registering with an MCP client

Use a client that supports MCP `2026-07-28`.

The standard `serve` launches below read the operator configuration file and
the credential from the environment variable named by `connection.tokenEnv`.
Set `connection.caCertificate` for an internal CA. The separate macOS Keychain
profiles accept the credential over stdin and keep `connection.tokenEnv` unset.
[Keychain and Compose setup](runbooks/local-review.md)

### Standalone binary (read-only profile)

```sh
# Claude Code CLI
claude mcp add gitlab -- \
  /usr/local/bin/gitlab-mcp serve --config /etc/gitlab-mcp/organization.yaml
```

```jsonc
// Generic MCP client configuration (e.g. Claude Desktop style)
{
  "mcpServers": {
    "gitlab": {
      "command": "/usr/local/bin/gitlab-mcp",
      "args": ["serve", "--config", "/etc/gitlab-mcp/organization.yaml"]
    }
  }
}
```

Inject `GITLAB_MCP_TOKEN` into the MCP process environment at launch. For a
desktop client, use a launcher that reads the credential from your keychain
or secret manager. Keep the policy and MCP client configuration limited to
the variable name, launcher command and other non-secret settings.

The standalone review launch shown above registers only review tools. Staged
write tools require a **double opt-in**: `--approval-store <dir>` (the operator
approval ledger) **and** `--enable-writes` (the explicit attestation that the
qualified launch profile — GLM-09 network controls — is in place). Either
flag alone refuses to start, and the startup log records the attestation.
Rebase publication additionally needs `--workspace-dir`. Qualification of the
approval and Docker launch controls remains open.
[Deployment view](arc42/README.md#7-deployment-view)

### Docker image

Build the local tag used in these examples with `mise run docker-build`.

```sh
docker run --rm -i \
  --read-only \
  --cap-drop ALL --security-opt no-new-privileges \
  --tmpfs /tmp:rw,size=64m \
  -v /etc/gitlab-mcp/organization.yaml:/etc/gitlab-mcp/organization.yaml:ro \
  -v /etc/gitlab-mcp/internal-ca.pem:/etc/gitlab-mcp/internal-ca.pem:ro \
  -e GITLAB_MCP_TOKEN \
  gitlab-mcp:dev serve --config /etc/gitlab-mcp/organization.yaml
```

The flags above are the *baseline* hardening. The **write-capable launch
profile** additionally requires the network controls qualified in GLM-09
(restricted egress to the configured GitLab origin for the process and its git
children), documented in the
[egress runbook](runbooks/egress.md), and the double opt-in flags:

```sh
docker run --rm -i \
  --read-only \
  --cap-drop ALL --security-opt no-new-privileges \
  --tmpfs /tmp:rw,size=64m \
  -v /etc/gitlab-mcp/organization.yaml:/etc/gitlab-mcp/organization.yaml:ro \
  -v /etc/gitlab-mcp/internal-ca.pem:/etc/gitlab-mcp/internal-ca.pem:ro \
  -v /var/lib/gitlab-mcp/approvals:/var/lib/gitlab-mcp/approvals \
  -v /var/lib/gitlab-mcp/workspace:/var/lib/gitlab-mcp/workspace \
  -e GITLAB_MCP_TOKEN \
  gitlab-mcp:dev serve --config /etc/gitlab-mcp/organization.yaml \
    --approval-store /var/lib/gitlab-mcp/approvals \
    --enable-writes \
    --workspace-dir /var/lib/gitlab-mcp/workspace
```

Both writable mounts must be owned by the container user so the process can
create the ledger and run `git` in the workspace. The approval store is a host
directory on purpose: the operator confirms staged writes from their own
shell with `gitlab-mcp approve --store /var/lib/gitlab-mcp/approvals …`,
outside the container and the agent. Use the read-only launch shown above
while the GLM-09 qualification is still open.

Claude Code CLI registration:

```sh
claude mcp add gitlab -- \
  docker run --rm -i \
  -v /etc/gitlab-mcp/organization.yaml:/etc/gitlab-mcp/organization.yaml:ro \
  -e GITLAB_MCP_TOKEN \
  gitlab-mcp:dev serve --config /etc/gitlab-mcp/organization.yaml
```

## Preflight before connecting

```sh
gitlab-mcp validate --config /etc/gitlab-mcp/organization.yaml
```

Prints the redacted effective policy and its revision. Record the revision
with the deployment; approvals (GLM-10) bind to it and a policy change
invalidates outstanding approvals at restart.

For a shared read-only HTTPS endpoint, use `serve-http` with the same image or
binary and follow the [organization gateway runbook](runbooks/shared-http.md).
For local Keychain sessions, use the
[macOS Compose examples](runbooks/local-review.md) for review or approved patch
publishing.

## Upgrade and rollback

1. Note the current artifact version (`gitlab-mcp --version` / image tag) and
   the policy revision from the last validate/startup.
2. Replace the artifact (new binary or new pinned image tag); configuration
   format changes are schema-versioned — the new binary validates the old
   file during preflight before you switch.
3. Restart the server process/container. Policy takes effect at restart;
   outstanding approvals from older revisions are invalidated by design.
4. **Rollback**: redeploy the previous artifact version and confirm the
   startup revision matches the recorded one. Approval records are never
   replayed across revisions.

## Known gaps

- Release artifact versioning and checksums land with GLM-14; today's builds
  report `dev` and images are developer tags.
- The write-capable Docker profile awaits GLM-09 qualification; network
  flags shown here are the baseline, not the qualified profile. The
  `--enable-writes` attestation gates accidental launches, but only the
  stage A evidence in the egress runbook qualifies the profile.
