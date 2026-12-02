# Publish a patch through MCP

Use a disposable GitLab project for the first exercise. Configure the
publishing profile and start the MCP session.
[Keychain and Compose setup](../../docs/runbooks/local-review.md#publish-an-approved-patch)

## Read the target branch

Ask the client to call `get_branch`. This confirms that the project and
target are readable with the approved credential.

```json
{
  "name": "get_branch",
  "arguments": { "project": "platform/sandbox", "branch": "main" }
}
```

## Stage a new branch and draft MR

Use the `local_publish_workflow` prompt or call `stage_local_patch` directly.
The example adds one file. Change the destination branch if it already exists.

```json
{
  "name": "stage_local_patch",
  "arguments": {
    "project": "platform/sandbox",
    "branch": "feature/mcp-example",
    "target": "main",
    "patch": "diff --git a/mcp-example.txt b/mcp-example.txt\nnew file mode 100644\n--- /dev/null\n+++ b/mcp-example.txt\n@@ -0,0 +1 @@\n+Test the approved MCP publishing workflow.\n",
    "message": "Add an MCP publishing example",
    "title": "Draft: Add an MCP publishing example",
    "description": "Exercise the approval workflow in the sandbox project."
  }
}
```

For an existing local change, capture the selected paths with
`git diff --binary HEAD -- path/to/file` and pass the resulting patch as the
`patch` string. Files absent from the Git index need a separate new-file patch.
The server fetches the target itself, so any patch conflict must be resolved
against the current target before you stage again.

## Approve, execute, and verify

Review the server's exact preview with the operator. It identifies the
project, source branch, target, base SHA, prepared commit SHA, commit message,
and MR text. The operator runs the [approval command](../../docs/runbooks/local-review.md#publish-an-approved-patch)
with the returned `request_id` and `policy_revision`.

Call `execute_local_patch` with `request_id`, `project`, `operation`, and
`payload` copied from the preview. Keep the exact payload and the same MCP
session. The successful response gives the branch, commit SHA, MR IID, and URL.

Use `get_branch` to compare the remote head with the approved commit SHA.
Use `get_merge_request` with the returned IID to confirm the source, target,
and open state. If execution reports that the branch was pushed but the MR
outcome is uncertain, look for an existing MR on GitLab before retrying.
