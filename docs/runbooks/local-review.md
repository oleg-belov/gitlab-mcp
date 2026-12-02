# Use GitLab MCP from macOS Keychain

Use the local review profile to read one GitLab project. The separate
publishing profile prepares a new feature branch and merge request. Both
profiles use native Keychain consent to pass a credential over a private pipe
to a Docker session that lasts up to 15 minutes.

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
   [publish.yaml](../../examples/local-keychain/publish.yaml). Match the
   integration branch in the publishing policy to your project.
   Leave `gitlab.tokenEnv` unset.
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

Close the MCP connection to end access. It also ends at the session
deadline. To shorten it, pass `--session-duration` in the Compose service
command. If there is no prompt, check the account, service, keychain path, and
item's access settings. Denying the prompt stops startup. Keep the token in
Keychain and let the launch pipe deliver it to the server.

## Publish an approved patch

The publishing profile is a preview. Use a disposable GitLab project to
exercise it. Keep the approval ledger and control of Docker outside the
agent's execution environment. If the agent can write to the ledger or run
containers on the operator's daemon, use the review profile.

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
4. In the operator's terminal, run the approval command with the exact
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
