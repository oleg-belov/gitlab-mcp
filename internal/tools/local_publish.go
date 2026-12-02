package tools

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/gitlab-mcp/gitlab-mcp/internal/approval"
	"github.com/gitlab-mcp/gitlab-mcp/internal/config"
	"github.com/gitlab-mcp/gitlab-mcp/internal/gitlab"
	"github.com/gitlab-mcp/gitlab-mcp/internal/gitwork"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const publishLocalPatch approval.Operation = "publish_local_patch"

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

// RegisterLocalPublish attaches the narrow first-push workflow. It uses the
// GitLab receive-pack permission check and the MR endpoint's own authorization
// in addition to the operator's project policy and single-use approval.
func RegisterLocalPublish(server *mcp.Server, deps Deps, publisher *gitwork.LocalPublisher, prefix string) {
	registerSession(server, deps, "stage_local_patch",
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
			for line := range strings.SplitSeq(in.Description, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "/") {
					return nil, errors.New("MR descriptions for local publishing cannot contain GitLab quick actions")
				}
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
		Description: "Create a new ticket branch and merge request from a local Git patch with explicit operator approval.",
	}, func(context.Context, *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{{
			Role:    "user",
			Content: &mcp.TextContent{Text: "Use stage_local_patch with the selected Git diff, ticket branch, commit message and exact MR details. Review the base and head in the returned preview with the operator. The operator approves the request through the separate approval CLI. Call execute_local_patch with the exact preview only after approval, then verify the returned branch and MR with get_branch and get_merge_request. If GitLab did not confirm the MR, check the reported branch and look for an existing MR before attempting recovery."},
		}}}, nil
	})
}

func authorizeLocalPublish(ctx context.Context, deps Deps, prefix, project, branch, target string) (string, error) {
	rules := deps.Effective.ProjectRules(project)
	if rules == nil || !rules.Operations[config.OpWriteBranch] || !rules.Operations[config.OpCreateMR] {
		return "", errors.New("policy does not permit publishing a branch and merge request for this project")
	}
	if !strings.HasPrefix(branch, prefix) || len(branch) <= len(prefix) ||
		slices.Contains(rules.PermittedTargets, branch) || branch == rules.ReleaseTarget {
		return "", fmt.Errorf("destination must be a new feature branch under %q", prefix)
	}
	if err := gitwork.ValidateRef(branch); err != nil {
		return "", err
	}
	if err := deps.Gate.Authorize(ctx, project, config.OpRead); err != nil {
		return "", err
	}
	return deps.Effective.ResolveTarget(project, target)
}

func localPublishState(branch, target, base string) string {
	return fmt.Sprintf("destination=%s (absent);target=%s@%s", branch, target, base)
}
