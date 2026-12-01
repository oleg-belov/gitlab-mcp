# gitlab-mcp

A Go [Model Context Protocol](https://modelcontextprotocol.io) server for
**self-managed GitLab**, built for a simplified, version-oriented Gitflow:
review reads first, then a policy-gated contributor workflow (fetch → rebase →
publish, merge requests and discussions) in which **every write requires a
human-confirmed approval** bound to the exact change.

Organizations deploy the same binary standalone (read-only) or as a Docker image
(write-capable under a network-restricted, qualified launch profile), supplying
their own project rules and workflow templates through one schema-versioned
configuration file.

## Status

Work in progress. The [backlog](docs/backlog/README.md) is the work-selection
index; the first milestone (M0, public project foundation) is landing now, the
first product milestone (M1, read-only review) follows. Architecture records:
[docs/arc42](docs/arc42/README.md) · [ADRs](docs/arc42/adr/0001-first-supported-profile.md).

## What it will do

| Area | Tools | Status |
| --- | --- | --- |
| Review reads | branches, compare, MR details/versions, discussions, templates | M1 (GLM-08) |
| Policy | organization config: projects, targets, operations, approvals, templates | M1 (GLM-15) |
| Writes | MR create/edit, comments, replies, resolution — approval-gated | M2 (GLM-10/11) |
| Git workflow | bounded fetch, rebase, lease-guarded publish to already-pushed branches | M2 (GLM-12) |

Writes are **disabled everywhere until the approval channel is qualified**
([ADR-0001](docs/arc42/adr/0001-first-supported-profile.md)); the standalone
binary stays read-only permanently in the first release.

## Quickstart

Prerequisites: [mise](https://mise.jdx.dev) (installs the pinned Go toolchain).

```sh
mise install        # pinned toolchain + tools
mise run check      # formatting, vet, docs structure checks
mise run test       # unit tests with race detector
mise run build      # -> bin/gitlab-mcp
mise run smoke      # MCP initialize handshake against the built binary
```

Register with an MCP client (example, Claude Code CLI):

```sh
claude mcp add gitlab -- bin/gitlab-mcp --config examples/config/organization.yaml
```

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
