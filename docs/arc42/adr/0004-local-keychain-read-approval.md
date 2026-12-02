# ADR-0004 · Keychain approval for local read-only stdio

**Status** Accepted for the opt-in local review profile. Live qualification
is tracked in GLM-19.

An operator wants to review one GitLab project with Codex and Docker using a
GitLab credential stored on their Mac. They want macOS to confirm credential
access without re-entering the token for each session.

Use the macOS `security` command in the Codex launch configuration to ask
Keychain for a generic password item that requires confirmation. The launch
writes the value on a private input pipe to `gitlab-mcp serve-local-review`
before relaying stdio. The process verifies GitLab project access and
retains the token in memory for one read-only connection of up to 15 minutes.
The operator can end access by closing the connection.

This profile trusts the Mac user session and the local Docker daemon. It
requires a file-based login keychain item with a confirmation ACL. The
container uses stdin for credentials and review requests, and it publishes
no port. The existing gateway profile owns shared access. The
[operator runbook](../../runbooks/local-review.md) covers launch and recovery.
