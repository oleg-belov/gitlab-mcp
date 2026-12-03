package tools

import (
	"context"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oleg-belov/gitlab-mcp/internal/approval"
	"github.com/oleg-belov/gitlab-mcp/internal/gitwork"
)

const rebaseLocalMR approval.Operation = "rebase_local_mr"

type localRebaseInput struct {
	Project string `json:"project" jsonschema:"The configured GitLab project path"`
	MRIID   int    `json:"mr_iid" jsonschema:"Open same-project merge request whose pushed source branch to rebase"`
}

type localRebaseRefs struct {
	MRIID        int    `json:"mr_iid"`
	SourceBranch string `json:"source_branch"`
	SourceHead   string `json:"source_head"`
	TargetBranch string `json:"target_branch"`
	TargetHead   string `json:"target_head"`
}

type localRebasePayload struct {
	localRebaseRefs
	RebasedHead string `json:"rebased_head"`
}

func registerLocalRebase(server *mcp.Server, deps Deps, publisher *gitwork.LocalPublisher, prefix string) {
	registerStage(server, deps, "stage_local_rebase",
		"Fetch the pushed source branch and allowed target of an open MR, then prepare the exact rebased head for approval. Staging performs no GitLab write.",
		func(ctx context.Context, deps Deps, session string, in localRebaseInput) (*approval.Preview, error) {
			refs, err := readLocalRebaseRefs(ctx, deps, prefix, in.Project, in.MRIID)
			if err != nil {
				return nil, err
			}
			head, err := publisher.PrepareRebase(ctx, refs.SourceBranch, refs.TargetBranch, refs.SourceHead, refs.TargetHead)
			if err != nil {
				return nil, err
			}
			if err := publisher.PushRebase(ctx, refs.SourceBranch, refs.SourceHead, head, true); err != nil {
				return nil, fmt.Errorf("GitLab did not confirm the proposed rebase push: %w", err)
			}
			payload := localRebasePayload{localRebaseRefs: refs, RebasedHead: head}
			return deps.Ledger.Stage(session, in.Project, rebaseLocalMR, payload, deps.Effective.Revision, refs.approvalState())
		})
	registerSession(server, deps, "execute_local_rebase",
		"Publish the approved exact rebased commit to the MR source branch. Both heads must still match the preview, and a lease protects the source branch against a competing update.",
		func(ctx context.Context, deps Deps, session string, in executeWriteInput) (*writeResult, error) {
			if in.Operation != string(rebaseLocalMR) {
				return nil, errors.New("expected a rebase_local_mr preview")
			}
			var payload localRebasePayload
			if err := decodePayload(in.Payload, &payload); err != nil {
				return nil, err
			}
			refs, err := readLocalRebaseRefs(ctx, deps, prefix, in.Project, payload.MRIID)
			if err != nil {
				return nil, err
			}
			if refs != payload.localRebaseRefs {
				return nil, approval.ErrStateStale
			}
			if err := deps.Ledger.Consume(in.RequestID, session, in.Project, rebaseLocalMR, in.Payload, deps.Effective.Revision, refs.approvalState()); err != nil {
				return nil, err
			}
			if err := publisher.PushRebase(ctx, refs.SourceBranch, refs.SourceHead, payload.RebasedHead, false); err != nil {
				return nil, fmt.Errorf("approval consumed; check branch %q at %s before retrying: %w", refs.SourceBranch, payload.RebasedHead, err)
			}
			updated, err := deps.GitLab.Branch(ctx, in.Project, refs.SourceBranch)
			if err != nil || updated.Name != refs.SourceBranch || branchHead(updated) != payload.RebasedHead {
				return nil, fmt.Errorf("GitLab did not confirm the approved rebased head %s on %q; check the branch before retrying", payload.RebasedHead, refs.SourceBranch)
			}
			return &writeResult{Operation: string(rebaseLocalMR), MRIID: refs.MRIID, Branch: refs.SourceBranch, Head: payload.RebasedHead}, nil
		})
}

func readLocalRebaseRefs(ctx context.Context, deps Deps, prefix, project string, iid int) (localRebaseRefs, error) {
	mr, err := localOpenMR(ctx, deps, prefix, project, iid)
	if err != nil {
		return localRebaseRefs{}, err
	}
	if mr.TargetBranch == "" {
		return localRebaseRefs{}, errors.New("GitLab did not confirm the MR target branch")
	}
	target, err := deps.Effective.ResolveTarget(project, mr.TargetBranch)
	if err != nil {
		return localRebaseRefs{}, err
	}
	branch, err := deps.GitLab.Branch(ctx, project, target)
	if err != nil {
		return localRebaseRefs{}, userErr("target branch", project, err)
	}
	head := branchHead(branch)
	if branch.Name != target || head == "" {
		return localRebaseRefs{}, errors.New("GitLab did not confirm the current target head")
	}
	return localRebaseRefs{
		MRIID: iid, SourceBranch: mr.SourceBranch, SourceHead: mrHead(mr), TargetBranch: target, TargetHead: head,
	}, nil
}

func (refs localRebaseRefs) approvalState() string {
	return fmt.Sprintf("mr_iid=%d;source=%s@%s;target=%s@%s", refs.MRIID, refs.SourceBranch, refs.SourceHead, refs.TargetBranch, refs.TargetHead)
}
