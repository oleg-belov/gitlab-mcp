# Documentation map

This repository builds **gitlab-mcp**, a Go MCP server for self-managed GitLab with a
simplified, version-oriented Gitflow (rebase-based) and operator-defined organization
policy. Start here; every canonical record is reachable from this map.

## Where to go

| I want to … | Go to |
| --- | --- |
| Pick up or check open work | [Backlog — the work-selection index](../docs/backlog/README.md) |
| Understand the architecture | [arc42 documentation](arc42/README.md) |
| See the system boundary | [C4 context view](arc42/diagrams/c4-context.mmd) |
| See the internal building blocks | [C4 container view](arc42/diagrams/c4-container.mmd) |
| Follow the approval + rebase flow | [Runtime sequence](arc42/diagrams/sequence-approval-rebase.mmd) |
| Understand the launch paths | [Deployment view](arc42/diagrams/deployment-view.mmd) |
| Read (or add) architecture decisions | [ADR index (arc42 §9)](arc42/README.md#9-architecture-decisions) |
| Build, check and validate locally | [Local validation runbook](runbooks/local-validation.md) |
| Configure organization policy | [Configuration reference](config/reference.md) + [examples](../examples/config/) |
| Deploy binary or container | [Packaging and deployment](packaging.md) |
| Follow the coding rules | [Coding standards](coding-standards.md) |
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

Architecture statements carry one of two markers: **Proposed** (designed, not yet
qualified against a real client/GitLab/Docker deployment) and **Verified** (qualified,
with environment and outcome recorded in the owning task or runbook). ADR-0001
introduces the convention; qualification evidence lands via GLM-09, GLM-10 and GLM-14.
