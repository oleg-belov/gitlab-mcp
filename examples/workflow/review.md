# Organization review workflow (example)

This document shows how an organization inserts its own review steps and
changes the evidence the MR workflow requires — purely through configuration
(`workflow.reviewPrompt` in the organization policy, read from the project
repository's default branch). Copy it, edit it, and point your policy at it.

## Before you review anything (organization-specific step)

1. Check the change against the internal change-risk matrix:
   - touches a money-movement path → [P0] label required, two approvals;
   - touches an admin surface → threat-model note in the MR description;
   - adds a new dependency → justification + license note in the description.
2. The review must pin the exact base/head under review; do not comment on a
   diff you reconstructed from memory.

## Evidence the MR draft must contain (overrides the default)

- Test evidence: names of the tests added or updated and what behavior each
  proves (not "tests pass").
- Architecture evidence: one paragraph on which module boundary the change
  crosses and why the boundary choice is the smallest useful one.
- Rollout note: how this change is enabled and how it is reverted.

## Comment style

- Severity-ranked: [P0] blocks merge, [P1] should fix, [P2]/[P3] optional.
- Every finding names its file/line anchor, the reachable condition and the
  consequence. Questions are marked as questions, never as defects.
- Do not resolve threads you did not open unless the author asks.

## Verification replies

- A verification reply states the head sha it verified and the evidence
  observed (test output, code path).
- Resolving a thread after verification is a separate, explicit decision.
