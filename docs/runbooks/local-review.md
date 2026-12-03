# Use GitLab MCP from macOS Keychain

Use the local review profile to read one GitLab project. The separate
publishing profile can create a feature branch and merge request, advance
an existing MR's source branch, and post approved discussions and replies. Both
profiles use native Keychain consent to pass a credential over a private pipe
to one Docker session. The session defaults to 15 minutes and supports up to
eight hours when explicitly configured.

## Prepare the Docker and Keychain settings

1. Run `mise run docker-build` from this checkout to build `gitlab-mcp:dev`
   in your local Docker engine.
2. Copy the example files into an operator-owned directory outside the
   checkout.

   ```sh
   profile="$HOME/Library/Application Support/gitlab-mcp/sandbox"
   umask 077
   mkdir -p "$profile/approvals"
   cp examples/local-keychain/compose.yaml examples/local-keychain/review.yaml \
      examples/local-keychain/publish.yaml "$profile/"
   ```

3. Set your GitLab HTTPS origin and project in
   [review.yaml](../../examples/local-keychain/review.yaml) and, for publishing,
   [publish.yaml](../../examples/local-keychain/publish.yaml). Keep the
   profile `local-review` and match the allowed targets in the publishing
   policy to your project. Leave `connection.tokenEnv` unset — the launcher
   supplies the credential.
4. In [compose.yaml](../../examples/local-keychain/compose.yaml), set `user`
   to the UID and GID from `id -u` and `id -g`. For publishing, set the Git
   author name and email. The Compose file selects the local image, mounts
   the policy, and supplies the container settings before launch.
5. In **Keychain Access**, create a generic password named
   `gitlab-mcp-review` in the **login** keychain. Use your macOS username
   for the account and the GitLab token for the password. Under
   **Access Control**, select **Confirm before allowing access** and leave
   the always-allowed apps list empty. The launcher reads this Keychain
   item using the built-in `security` command.
   [Apple Keychain access settings](https://support.apple.com/en-gb/guide/mac-help/kychn002/26/mac/26)

For a fine-grained review token, grant **Project Read** and **Branch Read** on
the configured project. Grant any additional read permission needed by the
tools you plan to use. GitLab reports `403 insufficient_granular_scope`
when a request requires another permission.
[GitLab REST permissions](https://docs.gitlab.com/auth/tokens/fine_grained_access_tokens_rest/)

## Register and try a read

Use [mcp.json](../../examples/local-keychain/mcp.json) as a project
`.mcp.json`, or merge the entry from [codex.toml](../../examples/local-keychain/codex.toml)
into your trusted project's `.codex/config.toml`. Use the format your client
reads. Replace the example absolute Compose path, macOS account, Keychain
item name, and login Keychain path. The examples use the `desktop-linux`
Docker context. [Codex MCP configuration](https://developers.openai.com/codex/mcp)

Open a new MCP session and choose **Allow Once** when macOS asks for
Keychain access. Startup waits at most three minutes for the credential.
Ask the client to call `list_branches` on the configured
project. For a private or internal project where GitLab omits membership
levels, startup can verify access with a one-branch read.

To use an eight-hour session, add `--session-duration=8h` to the Compose
service command and open a new MCP connection. The limit starts after Keychain
approval and belongs to that connection's Docker process. A separate launch
asks for Keychain approval again, even if an earlier connection's timer
has time left. Reuse the client's registered connection for staging and
execution. Close it to end access earlier. GitLab still enforces
the credential's expiry and revocation, and each publish still requires its own
approval. If there is no prompt, check the account, service, keychain path, and
item's access settings. Denying the prompt stops startup. Keep the token in
Keychain and let the launch pipe deliver it to the server.

### Review a merge request

Paste the GitLab merge request URL into the client and ask for a review. In
clients that expose MCP prompts, use `review_mr` with the project path and MR
IID. The server also advertises the review tool sequence during discovery.

Read the description with `get_merge_request`, the versioned diff with
`get_mr_diff`, and both open and resolved threads with `list_mr_discussions`.
For a URL with `diff_id`, pass it to `get_mr_diff` as `version_id`. Check
findings against earlier threads before reporting them, and record the base and
head of the version reviewed. If the response flags a clipped description,
discussion, or diff, mention the missing context in the review. Findings go to
the requesting client by default. Posting requires an explicit request and the
existing write approval.

## Publish an approved patch

The publishing profile is a preview. Use a disposable GitLab project to
exercise it. Keep the approval ledger and control of Docker outside the
agent's execution environment. If the agent can write to the ledger or run
containers on the operator's daemon, use the review profile.

### Approve in Codex

Add `--client-approval` to the publishing service command when using a
trusted Codex client with MCP `2026-07-28` form elicitation. Enable MCP
elicitation and choose the user as the
approval reviewer in the project's Codex config. The following settings
preserve other approval categories as denied.

```toml
approval_policy = { granular = { sandbox_approval = false, rules = false, mcp_elicitations = true, request_permissions = false, skill_approval = false } }
approvals_reviewer = "user"
```

Open a fresh chat with MCP elicitation enabled in its effective permissions
and connect to the publishing server. Each staging call asks for a decision
and displays the exact project, operation, current state and payload.
Select **Approve** and submit the form to receive an executable preview.
An empty response or **Decline** leaves the write unapproved. If the chat
runs with `approval_policy = "never"`, Codex can suppress the form. Open
a chat with the policy above before retrying the staging call.

Execute the approved preview from the same connection before its deadline.
Stage a fresh preview if you decline, the connection closes, the preview
expires, or the branch or thread changes.
[Codex app-server approval requests](https://learn.chatgpt.com/docs/app-server#api-overview)

### Enable one workday

Use the `workday` and `connect` services in the [example Compose file](../../examples/local-keychain/compose.yaml).
Both use the same image and UID. Configure client approval as above, then
point Codex at the connector service. This launcher only connects to an
active workday.

```toml
[mcp_servers.gitlab_workday]
command = "/usr/local/bin/docker"
args = ["--context", "desktop-linux", "compose", "--env-file", "/dev/null", "-f", "/absolute/path/to/compose.yaml", "run", "--rm", "-T", "--no-deps", "--interactive=true", "connect"]
required = false
```

Start the session in the operator's terminal. Use the account and service
of the publishing credential in Keychain and select **Allow Once**.

```sh
/usr/bin/security find-generic-password -a KEYCHAIN_ACCOUNT -s KEYCHAIN_SERVICE -w \
  "$HOME/Library/Keychains/login.keychain-db" |
  /usr/local/bin/docker --context desktop-linux compose --env-file /dev/null \
    -f "$profile/compose.yaml" run --rm -T --no-deps --interactive=true \
    --name gitlab-mcp-workday workday
```

Open Codex chats after the server reports that the workday is enabled.
They share the approved credential through the private Docker socket.
Each chat has its own write approvals. The server disconnects all chats
at the eight-hour deadline. After a workday restart, wait for the server to
report that it is enabled, then reconnect the Codex MCP client. Each connector
makes one connection attempt. Reconnect after a failed attempt or disconnect.
To end access earlier, press Ctrl-C in the terminal that started the workday,
or run
`docker --context desktop-linux stop gitlab-mcp-workday`.
The workday profile trusts the Mac login session and Docker daemon.
[Workday decision](../arc42/adr/0006-local-workday-session.md)

### Launch and approve a first push

1. Configure [publish.yaml](../../examples/local-keychain/publish.yaml) for
   one project with `read`, `write_branch`, `create_mr`, and one required
   approval. Use a separate Keychain item such as `gitlab-mcp-publish`.
2. Copy the client entry, give it a different server name, change the service
   argument from `review` to `publish`, and select the publishing Keychain
   item. A fine-grained token needs **Project Read**, **Branch Read**,
   **Code Download**, **Code Push**, and **Merge Request Create and Read**.
   [Git permissions](https://docs.gitlab.com/auth/tokens/fine_grained_access_tokens_other/)
   · [REST permissions](https://docs.gitlab.com/auth/tokens/fine_grained_access_tokens_rest/)
3. Start the MCP session and grant Keychain access. Use the
   `local_publish_workflow` prompt or call `stage_local_patch` with a Git
   patch up to 1 MiB. Review the proposed source branch, fetched target and
   base SHA, prepared commit SHA, and MR text.
4. Accept the preview in the client when `--client-approval` is enabled.
   For CLI approval, run the following command with the exact
   request ID and policy revision from the preview. Use the `profile`
   directory from setup.

   ```sh
   docker --context desktop-linux compose --env-file /dev/null \
     -f "$profile/compose.yaml" run --rm -T --no-deps --interactive=false \
     publish approve --store /approvals --id REQUEST_ID \
     --operator "$(id -un)" --policy-revision POLICY_REVISION
   ```

5. Call `execute_local_patch` in the same MCP session with the returned
   operation, request ID, project, and exact payload. Verify the resulting
   branch and MR using `get_branch` and `get_merge_request`.
   [Example tool calls](../../examples/workflow/local-publish.md)

Stage a fresh preview if the target moved or the destination branch now
exists. If the push succeeds but the MR result is uncertain, verify the
branch's exact head and look for an existing MR before attempting recovery.
GitLab authorizes each write. The profile trusts the Mac login session and
local Docker daemon. See the [publishing decision](../arc42/adr/0005-local-publish-approval.md)
and [egress qualification](egress.md).

### Rebase an existing merge request

Use `stage_local_rebase` with the project path and MR IID. The MR must be
open in the configured project, with an unprotected source under the feature
prefix and a policy-permitted target. The source-only commits must be linear.
The publishing container fetches both branches directly from GitLab and
prepares the rebase in its bare repository. The token needs **Branch Read**,
**Merge Request Read**, **Code Download**, and **Code Push**. GitLab must allow
the token identity to force-push the source branch.
[REST permissions](https://docs.gitlab.com/auth/tokens/fine_grained_access_tokens_rest/)
· [Git permissions](https://docs.gitlab.com/auth/tokens/fine_grained_access_tokens_other/)

Review the source, target and rebased commit IDs in the preview. Approve it
and call `execute_local_rebase` from the same connection with the unchanged
payload. The server checks both input heads again, pushes the approved commit
with a source-branch lease, and confirms the resulting source head in GitLab.
This rebase uses the pushed source branch, so commits that exist only in a
host checkout do not enter the preview.

A conflict stops staging. A changed head requires a fresh preview. If GitLab
does not confirm the push, compare `get_branch` with the approved rebased SHA
before staging again.

### Push an exact commit to an existing merge request

Use `get_merge_request` to identify the current source head. The selected
local commit must have that head as its only parent. The MR must be open
and its source branch must be unprotected, in the same project, and under
the configured feature prefix.

Pass the project, MR IID, full commit SHA, exact base64-encoded commit
object and Git patch to `stage_local_update`. For a selected local commit
`REV`, the corresponding Git commands are:

```sh
git rev-parse --verify 'REV^{commit}'
git cat-file commit REV | base64 | tr -d '\n'
git diff --no-ext-diff --binary --full-index REV^ REV
```

Review the old and new SHAs, approve the preview, and pass the
unchanged preview to `execute_local_update`. The push requires the source
branch to still be at the approved base. Verify the result with `get_branch`.

### Post a new inline discussion

Add `comment` to `defaults.operations` in the publishing policy
and open a new session. The fine-grained token needs Merge Request Read and
Create. [GitLab REST permissions](https://docs.gitlab.com/auth/tokens/fine_grained_access_tokens_rest/#merge-request)

Read the current merge request, its diff version and existing discussions.
Call `stage_add_discussion` with the project, MR IID, reviewed `version_id`,
both file paths, the line on the reviewed side, and the exact Markdown body.
Use `new_line` for an added line and `old_line` for a removed line. Supply
both paths even when the file name stayed the same.

In the workday profile, approve the preview in Codex. Call `execute_write`
in the same session with the original request ID, project, operation and
payload. Verify the returned discussion ID with `list_mr_discussions`. If
the diff changed, review the new diff before staging again. If GitLab did
not confirm the write, check the MR for the comment before retrying.

### Reply to an existing discussion

Use the same [comment policy and token permissions](#post-a-new-inline-discussion).
Read the current MR head and identify the discussion with
`list_mr_discussions`. Call `stage_reply` with the MR IID, discussion ID
and exact Markdown body. After a separate approval, call `execute_write`
with the unchanged preview and verify the returned note ID. If GitLab
does not confirm the reply, read the discussion before staging another.

## Last verified

2026-12-01 · Codex CLI 0.163.0 on macOS arm64 and Docker 29.6.2 · A
synthetic credential entered through the private pipe enabled one fixture
branch read through Codex. An MCP frame without a credential failed before
the handshake. A shortened deadline closed a separate session.

2026-12-02 · Native Keychain approval enabled a live branch read through
Codex CLI 0.163.0 and Docker 29.6.2. GitLab supplied neither membership level,
accepted the branch request, and returned 200 branch names through the MCP
tool. The capability report listed read as the only allowed operation.
Choosing **Deny** in a fresh session prevented the MCP handshake.
[GLM-19 evidence](../backlog/README.md#glm-19--approve-one-local-read-only-session)

2026-12-02 · Docker Compose 5.3.1 on macOS arm64 · Both example policies
validated from read-only mounts. Compose relayed the MCP handshake and both
example services refused startup without an approved credential. The Linux
publishing fixture exercised an approved first push and MR creation.

2026-12-02 · The Compose review and publishing services exited at the
three-minute credential deadline with stdin still open, including an
incomplete credential frame. Both services preserved the buffered MCP startup
message, completed a read against a TLS fixture, and exited at a shortened
session deadline.

2026-12-02 · Both Docker services accepted an eight-hour deadline, completed
the MR review reads against a TLS fixture, and exited when the client
disconnected. CLI tests reject durations above eight hours.

2026-12-02 · Linux Docker fixtures exercised an approved existing-branch
update that preserved the original commit SHA, and a separately approved
discussion reply. The deployed image discovers the update tools and
exposes replies when `comment` is enabled.

2026-12-02 · Codex CLI 0.163.0's app server received a confirmation request
with the staged reply from the Docker server. An isolated TLS fixture
verified accept and decline without live GitLab writes.

2026-12-02 · A Docker Compose fixture supplied one synthetic credential,
closed the input pipe, and initialized two independent MCP clients. It
verified startup and end-of-day denials, socket isolation, client approval
binding, and disconnection at a shortened wall-clock deadline.

2026-12-03 · The bundled Codex desktop client (0.173.0-alpha.4.1) used MCP
`2026-07-28` to accept and decline an inline discussion through the Docker
workday connector. The accepted discussion reached an HTTPS fixture once.
The fixture verified the exact body and diff position and rejected replay.
