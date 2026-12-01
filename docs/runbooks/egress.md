# GitLab-only egress verification runbook (GLM-09)

**Status: Proposed.** The self-contained local stage (stage B) has been
executed on the development runtime (see *Last verified*); the deployment
qualification (stage A against a real self-managed GitLab) is **not yet run**
and is required before the Docker launch profile may enable writes.

## Goal

Layer process-level network restriction over the Go origin policy (GLM-06) so
that the gitlab-mcp process **and its git children** can reach only the
configured GitLab service through the approved path, with writable storage
limited to the managed workspace.

## Stage A — deployment qualification (operator runtime)

Topology: the server container runs on a dedicated, **internal** Docker
network that has no external route; the GitLab service (or the approved
forward proxy, configured via `gitlab.proxy`) is reachable only from that
network.

| # | Check | Command shape | Expected |
| --- | --- | --- | --- |
| A1 | Approved path works | MCP read tool call against the configured GitLab origin | result returned |
| A2 | Unapproved hostname denied | from inside the network: `wget -T3 https://example.com` | connection fails |
| A3 | Unapproved direct IP denied | `wget -T3 http://203.0.113.9` (TEST-NET) | connection fails |
| A4 | Git children denied equally | `git clone https://example.com/x` inside the container | connection fails |
| A5 | Native Git before write qualification | repeat A1–A4 with the git binary, not just the Go client | same outcomes |
| A6 | Writes gated on controls | launch with `--approval-store --enable-writes` outside the restricted network profile and inspect the tool list | write tools register only under the operator attestation; machine-checked gating is the qualification goal |

The launch gate is a **double opt-in**: write tools register only with
`--approval-store` (the ledger) **and** `--enable-writes` (the explicit
attestation of this qualified profile); either flag alone refuses to start,
and the startup log records the attestation. The binary cannot verify the
host's network controls itself — proving them is exactly stage A.
[Architecture risks](../arc42/README.md#11-risks-and-technical-debt)

Record: runtime version, network rules, and observed outcomes per row in the
*Last verified* section below, plus the deployment view
([docs/arc42 §7](../arc42/README.md#7-deployment-view)).

## Stage B — self-contained local check

`scripts/verify-egress.sh` builds the same shape on the local Docker runtime
without a GitLab instance: an internal network with an in-network listener
(approved path) and a default-bridge target (unapproved egress).

| # | Check | Expected |
| --- | --- | --- |
| B1 | In-network approved path reachable | TCP connect to listener succeeds |
| B2 | Unapproved hostname denied | wget to example.com fails |
| B3 | Unapproved direct IP denied | wget to 203.0.113.9 fails |
| B4 | Child process denied | wget runs as a child of `sh` inside the container — same denial |

```sh
mise run egress-check   # or: scripts/verify-egress.sh
```

The script is conservative: if the Docker runtime does not enforce the
internal network (some setups require extra host firewall rules), it FAILS
and says so — that is the correct outcome and blocks write qualification.

## Recovery

- B2/B3 unexpectedly succeed: the runtime is not isolating the network. Add
  host-level firewall rules or a proxy-only topology before any qualification.
- A1 fails while the GitLab is healthy: check the approved route (proxy ACL,
  internal CA bundle, DNS name) — the client rejects off-origin redirects and
  unapproved proxies by design (GLM-06).

## Last verified

- 2026-12-01 · Stage B only · Docker 29.6.2 on macOS 15 arm64 ·
  `scripts/verify-egress.sh` PASS (see the backlog GLM-09 evidence for the
  observed outcomes). Stage A pending: requires the real self-managed GitLab
  deployment and is a prerequisite for write qualification (GLM-10/12).
