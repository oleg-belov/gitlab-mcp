package tools

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oleg-belov/gitlab-mcp/internal/approval"
	"github.com/oleg-belov/gitlab-mcp/internal/config"
	"github.com/oleg-belov/gitlab-mcp/internal/gitlab"
	"github.com/oleg-belov/gitlab-mcp/internal/gitwork"
)

const (
	publishLocalPatch  approval.Operation = "publish_local_patch"
	publishLocalUpdate approval.Operation = "publish_local_update"
)

type localPublishInput struct {
	Project     string `json:"project" jsonschema:"The configured GitLab project path"`
	Branch      string `json:"branch" jsonschema:"New feature branch under the configured prefix"`
	Target      string `json:"target,omitempty" jsonschema:"Allowed target branch; defaults to the configured integration branch"`
	Patch       string `json:"patch" jsonschema:"Git diff in unified or Git binary patch format, at most 1 MiB"`
	Message     string `json:"message" jsonschema:"Commit message for the ticket"`
	Title       string `json:"title" jsonschema:"Exact merge request title"`
	Description string `json:"description,omitempty" jsonschema:"Exact merge request description"`
}

type localPublishPayload struct {
	Branch      string `json:"branch"`
	Target      string `json:"target"`
	Base        string `json:"base"`
	Head        string `json:"head"`
	Message     string `json:"message"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

type localUpdateInput struct {
	Project      string `json:"project" jsonschema:"The configured GitLab project path"`
	MRIID        int    `json:"mr_iid" jsonschema:"Open merge request whose same-project feature branch to update"`
	Head         string `json:"head" jsonschema:"Full SHA-1 of the existing local commit"`
	CommitObject string `json:"commit_object" jsonschema:"Base64 of the exact bytes from git cat-file commit HEAD"`
	Patch        string `json:"patch" jsonschema:"Git diff --binary --full-index for that single commit, at most 1 MiB"`
}

type localUpdatePayload struct {
	MRIID  int    `json:"mr_iid"`
	Branch string `json:"branch"`
	Base   string `json:"base"`
	Head   string `json:"head"`
}

// RegisterLocalPublish attaches the local publishing workflows. It uses the
// GitLab receive-pack permission check and the MR endpoint's own authorization
// in addition to the operator's project policy and single-use approval.
func RegisterLocalPublish(server *mcp.Server, deps Deps, publisher *gitwork.LocalPublisher, prefix string) {
	deps.localSessionID = rand.Text()
	approvalStep := "Show the preview and obtain approval through the separate CLI."
	if deps.ClientApproval {
		approvalStep = "Staging displays the exact preview and asks the user for confirmation in the MCP client. Continue only if staging returns an approved preview."
	}
	registerStage(server, deps, "stage_local_patch",
		"Fetch the allowed target, apply a Git patch, and prepare an exact branch, commit and merge request for operator approval. Staging performs no GitLab write.",
		func(ctx context.Context, deps Deps, session string, in localPublishInput) (*approval.Preview, error) {
			target, err := authorizeLocalPublish(ctx, deps, prefix, in.Project, in.Branch, in.Target)
			if err != nil {
				return nil, err
			}
			if strings.TrimSpace(in.Title) == "" || len(in.Title) > 255 ||
				strings.ContainsAny(in.Title, "\r\n\x00") || len(in.Description) > 16<<10 {
				return nil, errors.New("expected an MR title (at most 255 bytes) and description (at most 16 KiB)")
			}
			if containsQuickAction(in.Description) {
				return nil, errors.New("MR descriptions for local publishing cannot contain GitLab quick actions")
			}
			base, head, err := publisher.Prepare(ctx, target, in.Patch, in.Message)
			if err != nil {
				return nil, err
			}
			if err := publisher.PushNew(ctx, in.Branch, head, true); err != nil {
				return nil, fmt.Errorf("GitLab did not confirm the new-branch push: %w", err)
			}
			payload := localPublishPayload{
				Branch: in.Branch, Target: target, Base: base, Head: head, Message: in.Message,
				Title: in.Title, Description: in.Description,
			}
			return deps.Ledger.Stage(session, in.Project, publishLocalPatch, payload, deps.Effective.Revision,
				localPublishState(payload.Branch, payload.Target, payload.Base))
		})

	registerLocalUpdate(server, deps, publisher, prefix)
	registerLocalRebase(server, deps, publisher, prefix)
	for _, rules := range deps.Effective.Projects {
		if rules.Allows(config.OpComment) {
			registerStage(server, deps, "stage_add_discussion",
				"Stage a new MR discussion for operator approval. For an inline comment, use the current diff version, both file paths and the line on the reviewed side.", stageAddDiscussion)
			registerStage(server, deps, "stage_reply",
				"Stage a reply to an existing MR discussion for operator approval. Returns the exact text and discussion ID to review.", stageReply)
			registerSession(server, deps, "execute_write",
				"Post an approved MR discussion or reply exactly once. Use the unchanged payload from stage_add_discussion or stage_reply.", executeWrite)
			break
		}
	}

	registerSession(server, deps, "execute_local_patch",
		"After operator approval, publish the exact prepared commit to a new feature branch and open its merge request. The approval is single-use.",
		func(ctx context.Context, deps Deps, session string, in executeWriteInput) (*writeResult, error) {
			if in.Operation != string(publishLocalPatch) {
				return nil, errors.New("expected a publish_local_patch preview")
			}
			var payload localPublishPayload
			if err := decodePayload(in.Payload, &payload); err != nil {
				return nil, err
			}
			target, err := authorizeLocalPublish(ctx, deps, prefix, in.Project, payload.Branch, payload.Target)
			if err != nil {
				return nil, err
			}
			base, err := deps.GitLab.Branch(ctx, in.Project, target)
			if err != nil {
				return nil, userErr("target branch", in.Project, err)
			}
			state := localPublishState(payload.Branch, target, branchHead(base))
			if err := deps.Ledger.Consume(in.RequestID, session, in.Project, publishLocalPatch, in.Payload, deps.Effective.Revision, state); err != nil {
				return nil, err
			}
			if err := publisher.PushNew(ctx, payload.Branch, payload.Head, false); err != nil {
				return nil, fmt.Errorf("approval consumed; check branch %q at %s before retrying: %w", payload.Branch, payload.Head, err)
			}
			source, err := deps.GitLab.Branch(ctx, in.Project, payload.Branch)
			if err != nil || branchHead(source) != payload.Head {
				return nil, fmt.Errorf("pushed %s at %s; GitLab did not confirm that head, so MR creation stopped", payload.Branch, payload.Head)
			}
			mr, err := deps.GitLab.CreateMR(ctx, in.Project, gitlab.CreateMRInput{
				SourceBranch: payload.Branch, TargetBranch: target, Title: payload.Title, Description: payload.Description,
			})
			if err != nil {
				var api *gitlab.APIError
				if errors.As(err, &api) {
					return nil, fmt.Errorf("pushed %s at %s; GitLab did not confirm MR creation (HTTP %d); check for an existing MR before retrying",
						payload.Branch, payload.Head, api.Status)
				}
				return nil, fmt.Errorf("pushed %s at %s; MR outcome unknown; check for an existing MR before retrying", payload.Branch, payload.Head)
			}
			if mr.IID <= 0 || mr.SourceBranch != payload.Branch || mr.TargetBranch != target || mr.State != "opened" {
				return nil, fmt.Errorf("pushed %s at %s; merge request response did not confirm the approved MR", payload.Branch, payload.Head)
			}
			return &writeResult{Operation: string(publishLocalPatch), Branch: payload.Branch, Head: payload.Head, MRIID: mr.IID, WebURL: mr.WebURL}, nil
		})

	server.AddPrompt(&mcp.Prompt{
		Name:        "local_publish_workflow",
		Description: "Publish a new ticket branch, update an existing MR, or rebase its source branch, with operator approval.",
	}, func(context.Context, *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{{
			Role:    "user",
			Content: &mcp.TextContent{Text: "For a new branch and MR, use stage_local_patch with the selected diff and the exact MR details. For an existing MR, use get_merge_request to confirm its source branch and head. Use stage_local_update with the full SHA, base64 of the selected commit's exact git cat-file commit output, and the git diff --binary --full-index from its parent. The selected commit must directly follow the current source head. To rebase the pushed source branch onto the MR target, use stage_local_rebase with the project and MR IID. " + approvalStep + " Execute the unchanged preview with execute_local_patch, execute_local_update, or execute_local_rebase and verify the returned head. If GitLab leaves the outcome uncertain, inspect the branch and MR before retrying. When stage_reply is available and the operator asks to reply, read the target discussion at the verified head, then stage and approve the reply separately before calling execute_write."},
		}}}, nil
	})
}

func registerLocalUpdate(server *mcp.Server, deps Deps, publisher *gitwork.LocalPublisher, prefix string) {
	registerStage(server, deps, "stage_local_update",
		"Prepare an exact local commit as a fast-forward of the source branch of an existing MR. Returns the old and new commit SHAs for operator approval.",
		func(ctx context.Context, deps Deps, session string, in localUpdateInput) (*approval.Preview, error) {
			mr, err := localOpenMR(ctx, deps, prefix, in.Project, in.MRIID)
			if err != nil {
				return nil, err
			}
			branch, base := mr.SourceBranch, mrHead(mr)
			if len(in.CommitObject) > base64.StdEncoding.EncodedLen(64<<10) {
				return nil, errors.New("commit object must be at most 64 KiB")
			}
			commit, err := base64.StdEncoding.Strict().DecodeString(in.CommitObject)
			if err != nil {
				return nil, errors.New("commit object must use standard base64 encoding")
			}
			if err := publisher.PrepareUpdate(ctx, branch, in.Patch, string(commit), base, in.Head); err != nil {
				return nil, err
			}
			if err := publisher.PushUpdate(ctx, branch, base, in.Head, true); err != nil {
				return nil, fmt.Errorf("GitLab did not confirm the source branch push: %w", err)
			}
			payload := localUpdatePayload{MRIID: in.MRIID, Branch: branch, Base: base, Head: in.Head}
			return deps.Ledger.Stage(session, in.Project, publishLocalUpdate, payload, deps.Effective.Revision, branch+"@"+base)
		})
	registerSession(server, deps, "execute_local_update",
		"Push the approved exact commit to an existing MR source branch. The branch must still be at the approved base.",
		func(ctx context.Context, deps Deps, session string, in executeWriteInput) (*writeResult, error) {
			if in.Operation != string(publishLocalUpdate) {
				return nil, errors.New("expected a publish_local_update preview")
			}
			var payload localUpdatePayload
			if err := decodePayload(in.Payload, &payload); err != nil {
				return nil, err
			}
			mr, err := localOpenMR(ctx, deps, prefix, in.Project, payload.MRIID)
			if err != nil {
				return nil, err
			}
			branch, base := mr.SourceBranch, mrHead(mr)
			if branch != payload.Branch || base != payload.Base {
				return nil, approval.ErrStateStale
			}
			if err := deps.Ledger.Consume(in.RequestID, session, in.Project, publishLocalUpdate, in.Payload, deps.Effective.Revision, branch+"@"+base); err != nil {
				return nil, err
			}
			if err := publisher.PushUpdate(ctx, branch, base, payload.Head, false); err != nil {
				return nil, fmt.Errorf("approval consumed; check branch %q at %s before retrying: %w", branch, payload.Head, err)
			}
			updated, err := deps.GitLab.Branch(ctx, in.Project, branch)
			if err != nil || branchHead(updated) != payload.Head {
				return nil, fmt.Errorf("GitLab did not confirm the approved commit %s on %q; check the branch before retrying", payload.Head, branch)
			}
			return &writeResult{Operation: string(publishLocalUpdate), Branch: branch, Head: payload.Head, MRIID: payload.MRIID}, nil
		})
}

func localOpenMR(ctx context.Context, deps Deps, prefix, project string, iid int) (*gitlab.MergeRequest, error) {
	rules := deps.Effective.ProjectRules(project)
	if iid <= 0 || rules == nil || !rules.Allows(config.OpWriteBranch) {
		return nil, errors.New("expected an open MR in a project with branch updates enabled")
	}
	if err := deps.Gate.Authorize(ctx, project, config.OpRead); err != nil {
		return nil, err
	}
	mr, err := deps.GitLab.MergeRequest(ctx, project, iid)
	if err != nil {
		return nil, userErr("merge request", project, err)
	}
	branch := mr.SourceBranch
	if mr.IID != iid || mr.State != "opened" || mr.SourceProjectID <= 0 || mr.SourceProjectID != mr.TargetProjectID ||
		branch == mr.TargetBranch || !isLocalFeatureBranch(rules, prefix, branch) {
		return nil, errors.New("expected an open same-project MR with a permitted feature source branch")
	}
	source, err := deps.GitLab.Branch(ctx, project, branch)
	if err != nil {
		return nil, userErr("source branch", project, err)
	}
	head := branchHead(source)
	if source.Name != branch || source.Protected || head == "" || head != mrHead(mr) {
		return nil, errors.New("source branch is protected or GitLab has not confirmed its current MR head")
	}
	return mr, nil
}

func authorizeLocalPublish(ctx context.Context, deps Deps, prefix, project, branch, target string) (string, error) {
	rules := deps.Effective.ProjectRules(project)
	if rules == nil || !rules.Allows(config.OpWriteBranch) || !rules.Allows(config.OpCreateMR) {
		return "", errors.New("policy does not permit publishing a branch and merge request for this project")
	}
	if !isLocalFeatureBranch(rules, prefix, branch) {
		return "", fmt.Errorf("destination must be a new feature branch under %q", prefix)
	}
	if err := deps.Gate.Authorize(ctx, project, config.OpRead); err != nil {
		return "", err
	}
	return deps.Effective.ResolveTarget(project, target)
}

func isLocalFeatureBranch(rules *config.ProjectRules, prefix, branch string) bool {
	return strings.HasPrefix(branch, prefix) && len(branch) > len(prefix) &&
		!slices.Contains(rules.Targets.Allowed, branch) && branch != rules.Targets.ReleaseTarget &&
		gitwork.ValidateRef(branch) == nil
}

func localPublishState(branch, target, base string) string {
	return fmt.Sprintf("destination=%s (absent);target=%s@%s", branch, target, base)
}
