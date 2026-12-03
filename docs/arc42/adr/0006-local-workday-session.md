# ADR-0006 · Share a Keychain-approved workday across local chats

**Status** Accepted for the opt-in local workday profile. Live qualification
is tracked in GLM-19.

An operator wants to grant access at the start of the workday and open
multiple MCP chats without reopening the Keychain item for each chat.
The same approval must end at a fixed deadline even with clients connected.

Use the existing publishing executable in a long-running Docker container.
The operator starts it with one approved Keychain credential on stdin.
The publishing process verifies GitLab access and keeps the token in its
own memory. A second invocation of the same executable forwards each Codex
stdio connection over an owner-only Unix socket in a Docker volume. The
connector has no network access and receives neither the policy nor the
approval ledger. The service publishes no host port.

Each socket connection has a distinct MCP session ID. The existing GitLab
policy and native MCP approval apply to each write and bind it to that
connection. The server enforces a wall-clock deadline of at most eight
hours and closes the listener and all connections on expiry or operator
shutdown. The volume holds only the socket and its singleton lock.

The profile trusts the Mac login session and the local Docker daemon.
See the [operator runbook](../../runbooks/local-review.md#enable-one-workday).
