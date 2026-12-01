# ADR-0003 · Write enablement, image runtime and approval counts

**Status** Accepted. The registration and validation behavior is implemented
and covered by local tests. The qualified launch profile itself still awaits
the stage A evidence recorded under GLM-09; until then `--enable-writes` is an
operator attestation, not a machine-checked guarantee.

A review of the M2 approval workflow found that the documented read-only
guarantee was not enforced in code: a lone `--approval-store` flag registered
write tools on any launch path, the shipped image could not run the rebase
worker at all, and a configured approval count above one was displayed while
the ledger recorded only a single confirmation.

Three decisions, all fail closed:

1. **Attested double opt-in.** Write tools register only when the launch
   carries both `--approval-store` (the operator approval ledger) and
   `--enable-writes` (an explicit attestation of the qualified launch
   profile). Either flag alone refuses to start, and the startup log records
   the attestation with a pointer to the egress runbook. The binary cannot
   verify the host's network controls itself; the attestation makes
   accidental enablement impossible while machine-checked gating remains with
   the GLM-09 qualification.
2. **Alpine runtime with native git.** The image base moves from
   distroless/static (no git binary, no shell) to a pinned Alpine release
   with git and an updated CA bundle, so the managed-workspace rebase worker
   can run through the actual container entry point. The hardening flags
   (read-only rootfs, dropped capabilities, no new privileges, non-root user)
   are unchanged; the larger runtime surface is the documented cost, and the
   read-only launch never invokes git.
3. **Approval counts above 1 are rejected at validation.** The ledger records
   a single operator confirmation and the channel cannot authenticate
   distinct approvers, so `requiredApprovals` above 1 (floor or per project)
   would display an enforcement the server cannot perform. Policy validation
   rejects such configurations; enforcing real multi-approver counts lands
   with the authenticated channel (GLM-10/14).

Consequences: standalone and Docker launches behave identically at the flag
level, so the qualified profile is a documented launch command rather than a
different binary; the approval ledger records the approving shell's OS
identity alongside the operator-supplied name; example policies and the
ADR-0001 override fixture carry the floor approval only. This decision
tightens the write-enablement boundary proposed in
[ADR-0001](0001-first-supported-profile.md).
