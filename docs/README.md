# Documentation map

This repository builds **gitlab-mcp**, a Go MCP server for self-managed GitLab with a
simplified, version-oriented Gitflow (rebase-based) and operator-defined organization
policy. Start here; every canonical record is reachable from this map.

## Where to go

| I want to … | Go to |
| --- | --- |
| Pick up or check open work | [Backlog — the work-selection index](../docs/backlog/README.md) |
| Understand the architecture | [arc42 architecture record](arc42/README.md) |
| See the system and trust boundaries | [Context and scope](arc42/README.md#3-context-and-scope) |
| Find the code behind a capability | [Building block view and component map](arc42/README.md#5-building-block-view) |
| Follow a review, approval or rebase | [Runtime view](arc42/README.md#6-runtime-view) |
| Understand launch paths and qualification | [Deployment view](arc42/README.md#7-deployment-view) |
| Find quality scenarios and open architecture gaps | [Quality requirements](arc42/README.md#10-quality-requirements) and [risks and technical debt](arc42/README.md#11-risks-and-technical-debt) |
| Read (or add) architecture decisions | [ADR index](arc42/adr/README.md) |
| Build, check and validate locally | [Local validation runbook](runbooks/local-validation.md) |
| Configure organization policy | [Configuration reference](config/reference.md) + [examples](../examples/config/) |
| Deploy binary or container | [Packaging and deployment](packaging.md) |
| Share the read-only MCP backend across users | [Organization gateway runbook](runbooks/shared-http.md) |
| Review or publish a patch from macOS | [Local Keychain approval runbook](runbooks/local-review.md) |
| Try MCP tool arguments in a sandbox | [Publish a patch through MCP](../examples/workflow/local-publish.md) |
| Follow the coding rules | [Coding standards](coding-standards.md) |
| Use the Go development or review skills | [Project skills](../AGENTS.md#project-skills) |
| Contribute | [CONTRIBUTING.md](../CONTRIBUTING.md) |
| Report a vulnerability | [SECURITY.md](../SECURITY.md) |

## Document ownership and conventions

- **arc42** (`arc42/README.md`) is the architecture record. All 12 arc42 areas are
  numbered sections in one file; diagrams live as editable Mermaid sources in
  `arc42/diagrams/*.mmd` and are embedded in the arc42 file — the structural check
  (`scripts/check-docs.sh`, wired into `mise run check`) verifies the embeds match the
  sources and that all relative links resolve.
- **ADRs** (`arc42/adr/`) record consequential, hard-to-reverse decisions. They are
  indexed from arc42 §9 and never edited after acceptance; superseding is a new ADR.
- **Runbooks** (`runbooks/`) are operator procedures with commands, expected results,
  recovery steps and a *last verified* line.
- **Backlog** (`backlog/README.md`) is the canonical work index; acceptance evidence
  for tasks is recorded there by the owning task.

## Status vocabulary

The architecture record describes current source and distinguishes planned profiles
and local evidence from deployment qualification. **Proposed** identifies a target
profile awaiting qualification. **Verified** applies to the environment and outcome
recorded in the owning task or runbook. The [delivery gates](backlog/README.md#delivery-gates)
point to the release criteria and evidence.
