# Security policy

gitlab-mcp holds GitLab credentials and controls a path to GitLab writes, so its
security posture is part of the product. The trust model and boundaries are
recorded in the [arc42 architecture record](docs/arc42/README.md) (context and
deployment views, [ADR-0001](docs/arc42/adr/0001-first-supported-profile.md)).

## Reporting a vulnerability

**Do not open a public issue for a suspected vulnerability.**

Report privately to the maintainers through the security contact published at
the top of this repository once the repository owner confirms it (placeholder
during bootstrap: open a private advisory via the source host's security
advisory feature, or contact the repository owner directly).

When reporting, include:

- affected component (GitLab client boundary, policy engine, capability gate,
  approval path, packaging, …),
- the revision you tested (branch/commit),
- reproduction steps and observed vs. expected behavior,
- any logs with credentials already redacted.

## Response expectations

- Acknowledgement within 5 business days; a triage decision (affected versions,
  severity, fix plan) within 10.
- Fixes land on a private branch, are released with an advisory, and are
  credited unless the reporter asks otherwise.

## Scope

In scope: anything that lets an agent context cause a GitLab write without a
human-confirmed, bound approval; credential or policy disclosure via output or
logs; bypass of the project allowlist, approval binding (replay, expiry, race),
or the HTTPS/egress boundary; unsafe handling of untrusted GitLab content.

Out of scope: vulnerabilities in GitLab itself, in the MCP client, or in the
Docker runtime — report those upstream; misconfiguration of the operator's own
policy file that the preflight validation warns about.

## Design invariants (report violations of these immediately)

1. Agent-reachable surfaces (MCP tools) never receive approvals; approvals come
   only from the operator's own channel.
2. Organization policy can narrow but never widen GitLab permissions.
3. Standard writes require token scope and project role evidence. Local patch
   publishing requires a successful GitLab push preflight, exact operator
   approval, and GitLab authorization at execution.
4. No credentials appear in logs, errors, tool output, images or build evidence.
5. Read-only profiles register only review tools. Write profiles require
   explicit operator enablement and a separately controlled approval ledger.
