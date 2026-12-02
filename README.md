# gitlab-mcp

A Go [Model Context Protocol](https://modelcontextprotocol.io) server for teams
that want agents to review changes on **self-managed GitLab** within
organization-defined rules. It starts with read-only review. The contributor
workflow requires a human to approve the exact change before the server writes
to GitLab.

## When to use gitlab-mcp

Use GitLab's built-in `/api/v4/mcp` for general GitLab access, including creating,
editing, and reviewing merge requests (MRs). GitLab made it generally available
in 19.5 across Free, Premium, and Ultimate, including Self-Managed.
[GitLab MCP tools](https://docs.gitlab.com/user/model_context_protocol/mcp_server_tools/) ·
[GitLab 19.5 release notes](https://docs.gitlab.com/releases/19/gitlab-19-5-released/)

Choose `gitlab-mcp` when your team needs the MCP server to enforce these controls.

- **Organization policy for reviews.** The server enforces which projects,
  target branches, and operations agents may use. One configuration file also
  lets operators select repository MR templates and review instructions.
  [Organization policy reference](docs/config/reference.md)
- **Dedicated GitLab credentials.** The server calls GitLab's REST API, which
  accepts project and group access tokens. The built-in MCP endpoint accepts
  OAuth access tokens with the `mcp` scope or fine-grained personal access tokens
  with MCP Execute permission. The standard `serve` write path requires token
  scope and project role evidence. The Keychain publishing preview uses GitLab's
  push service and MR authorization for its narrow workflow.
  [REST API authentication](https://docs.gitlab.com/api/rest/authentication/#personal-project-and-group-access-tokens) ·
  [Built-in MCP authentication](https://docs.gitlab.com/user/model_context_protocol/mcp_server/#authentication)
- **Human approval for a specific write.** The server stages an MR, discussion,
  or branch change for a human to approve, then checks that the approved change,
  policy, and relevant GitLab state still match before executing it.
  [Approval design](docs/backlog/README.md#glm-10--enforce-human-approval-for-remote-writes)
- **Rebase and publish under the same policy.** The server fetches an already
  pushed branch into an isolated workspace, rebases it onto the configured
  integration or release branch, and publishes with `--force-with-lease` after
  approval. The policy selects the same target for the comparison, MR, and rebase.
  [Git workflow](docs/backlog/README.md#glm-12--implement-bounded-branch-fetch-push-and-rebase)

If you use both servers, route writes that require these controls through
`gitlab-mcp`. Give the built-in MCP connection read-only access to any project
where writes must follow this approval workflow.

## Status

Work in progress. Start with read-only review. Staged writes, rebase, and local
patch publishing are previews. Production writes await qualification of the
operator approval channel and network-restricted Docker deployment.
[Delivery gates](docs/backlog/README.md#delivery-gates) ·
[First supported profile](docs/arc42/adr/0001-first-supported-profile.md)

`serve-http` provides shared read-only access behind an authenticated organization
gateway. Without a server token, each request uses the GitLab credential supplied
for that user by the gateway. See the [shared HTTPS runbook](docs/runbooks/shared-http.md).

## Quickstart

Prerequisites: [mise](https://mise.jdx.dev) (installs the pinned Go toolchain).

```sh
mise install        # pinned toolchain + tools
mise run check      # formatting, vet, docs structure checks
mise run test       # unit tests with race detector
mise run build      # -> bin/gitlab-mcp
mise run smoke      # MCP initialize handshake against the built binary
```

Choose a launch example for your client.

- **macOS and Docker Desktop.** Build with `mise run docker-build`, then use the
  [Keychain setup](docs/runbooks/local-review.md) with the ready-to-copy
  [project JSON](examples/local-keychain/mcp.json) or
  [Codex TOML](examples/local-keychain/codex.toml).
- **Standalone stdio or Docker.** Use the
  [client and launch examples](docs/packaging.md#registering-with-an-mcp-client).
- **Approved patch publishing.** Use a sandbox GitLab project to try the
  [example MCP tool calls](examples/workflow/local-publish.md).

The server speaks MCP over stdio; stdout is reserved for protocol traffic,
diagnostics go to stderr. No GitLab credentials are needed to build, test or run
the checks — see the [local validation runbook](docs/runbooks/local-validation.md).

## Documentation

- [Documentation map](docs/README.md) — where all canonical records live
- [Backlog](docs/backlog/README.md) — open work and acceptance evidence
- [arc42 architecture](docs/arc42/README.md) — 12 areas, C4 views, ADRs
- [Runbooks](docs/runbooks/README.md) — operator procedures
- [Contributing](CONTRIBUTING.md) · [Security policy](SECURITY.md) ·
  [Code of conduct](CODE_OF_CONDUCT.md)

## License

[Apache License 2.0](LICENSE) — see [NOTICE](NOTICE) for third-party
attributions. Examples and fixtures use synthetic placeholders only.
