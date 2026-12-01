---
name: gitlab-mcp-go-development
description: Implement or refactor Go behavior in gitlab-mcp. Use for changes to the MCP entry points, policy, GitLab client, approval store, or native Git worker.
---

# Develop gitlab-mcp in Go

Read the [project rules](../../../AGENTS.md) and [Go coding standards](../../../docs/coding-standards.md). Identify the owning package, the normal entry point, and the caller-visible behavior before editing. For a protocol, configuration, or deployment change, read the owning contract in the [documentation map](../../../docs/README.md).

1. Trace a normal call and a relevant denial or failure through their real owners. Resolve configuration and dependencies at the executable entry point. Place policy with the package that enforces it and reuse existing boundaries.
2. Prove the change at the boundary it crosses. Use an MCP session for schemas and tool registration, an HTTPS fixture for transport behavior, a separate process for the operator CLI, and native Git against a disposable remote for branch behavior. Exercise the executable or image when startup wiring is part of the change.
3. Run `mise run check` and `mise run test`, then run the applicable checks in the [validation runbook](../../../docs/runbooks/local-validation.md). Record the path exercised and its limits. Update the canonical record when the public contract, operator procedure, or acceptance evidence changes.
