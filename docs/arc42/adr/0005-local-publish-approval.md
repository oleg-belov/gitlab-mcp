# ADR-0005 · Publish a Git patch from a Keychain-approved session

**Status** Accepted for the opt-in local publishing profile. Qualification
is tracked in GLM-17.

An operator needs Codex to turn a selected local Git patch into a new feature
branch and merge request. The Keychain credential and Git work must stay
within the configured session and project. The operator must see and approve
the change before GitLab receives a write.

Use a separate `serve-local-publish` profile. It accepts one Keychain
credential over stdin and runs a Linux Git process in a session-owned bare
repository. The operator selects the project, target policy, branch prefix,
author identity, and approval ledger. Git can read an HTTPS authorization
header through a sealed anonymous Linux file descriptor. The credential
stays out of process arguments, environment variables, and Docker mounts.

`stage_local_patch` fetches the target, applies the Git patch to the index,
creates the proposed commit, and checks access to GitLab's push service.
The preview binds the exact commit, destination, target head, and merge
request details to the operator's single-use approval. At execution, a
target recheck and an empty destination lease protect against concurrent
changes. GitLab authorizes the push and the subsequent MR request separately.
A description cannot include GitLab quick actions, which can request further
mutations when the description is saved.
A failed or uncertain MR request can leave the approved branch on GitLab.

The existing read-only profile owns local review. The publishing profile
requires an operator-controlled approval channel distinct from the agent
process, and trusts the Mac login session and local Docker daemon.
[Operator runbook](../../runbooks/local-review.md#publish-an-approved-patch).
