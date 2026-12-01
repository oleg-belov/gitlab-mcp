---
name: gitlab-mcp-go-review
description: Review Go changes or release readiness in gitlab-mcp. Use for a diff, branch, or checkout review covering implementation behavior, policy enforcement, or the evidence behind backlog acceptance.
---

# Review gitlab-mcp in Go

Establish the exact candidate and available baseline. For a current-change review use the checkout including local edits and new files against freshly fetched `origin/main`. When the baseline is unavailable, state the source snapshot reviewed. Read the [Go coding standards](../../../docs/coding-standards.md) and use the [documentation map](../../../docs/README.md) to locate the contract and acceptance criteria.

1. Compare the requested outcome and documented contract with the actual executable, MCP tools, and deployment entry points. Trace permission, approval, wrong-identity, stale-state, and partial-failure paths as applicable.
2. Verify each candidate finding at the owning call site and check the strongest existing test. Match the evidence to the claim. A same-process test covers in-process behavior. Separate operator and server processes, native Git, and a qualified Docker launch each need evidence from that boundary when the contract depends on it.
3. Report findings with severity, reachable consequence, exact file and line, and a narrow fix. Record checks run, scope inspected, and outstanding live qualification. Keep the review read-only unless the user requests implementation.
