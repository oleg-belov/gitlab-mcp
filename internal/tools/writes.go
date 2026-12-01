// Write tools (GLM-11), all routed through the single approval enforcement
// path (GLM-10). Every write is a two-step flow:
//
//  1. stage_* — capability-gated; computes the current relevant state via
//     fresh GitLab reads; returns the exact preview the operator must confirm
//     on the operator-only channel.
//  2. execute_write — re-authorizes, recomputes the state, re-presents the
//     payload (any edit fails the binding), consumes the single-use approval,
//     and only then contacts GitLab.
//
// Rejection, expiry, replay, payload edits, policy changes and stale state
// all fail with zero GitLab writes.
package tools

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/gitlab-mcp/gitlab-mcp/internal/approval"
	"github.com/gitlab-mcp/gitlab-mcp/internal/config"
	"github.com/gitlab-mcp/gitlab-mcp/internal/gitlab"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// policyOp maps a write operation to the policy operation that must permit it.
func policyOp(op approval.Operation) config.Operation {
	switch op {
	case approval.OpCreateMR, approval.OpUpdateMR:
		return config.OpCreateMR
	case approval.OpAddDiscussion, approval.OpReply, approval.OpResolveThread:
		return config.OpComment
	case approval.OpRebasePublish:
		return config.OpWriteBranch
	default:
		return config.OpRead
	}
}

// ---- payload shapes: identical serialization at stage and execute ----

type createMRPayload struct {
	SourceBranch       string `json:"source_branch"`
	TargetBranch       string `json:"target_branch"`
	Title              string `json:"title"`
	Description        string `json:"description"`
	RemoveSourceBranch bool   `json:"remove_source_branch"`
}

type updateMRPayload struct {
	MRIID       int     `json:"mr_iid"`
	Title       *string `json:"title,omitempty"`
	Description *string `json:"description,omitempty"`
}

type discussionPayload struct {
	MRIID     int    `json:"mr_iid"`
	Body      string `json:"body"`
	VersionID int    `json:"version_id"`
	NewPath   string `json:"new_path,omitempty"`
	OldPath   string `json:"old_path,omitempty"`
	NewLine   *int   `json:"new_line,omitempty"`
	OldLine   *int   `json:"old_line,omitempty"`
}

type replyPayload struct {
	MRIID        int    `json:"mr_iid"`
	DiscussionID string `json:"discussion_id"`
	Body         string `json:"body"`
}

type resolvePayload struct {
	MRIID        int    `json:"mr_iid"`
	DiscussionID string `json:"discussion_id"`
	Resolve      bool   `json:"resolve"`
}

type rebasePublishPayload struct {
	SourceBranch string `json:"source_branch"`
	TargetBranch string `json:"target_branch"`
	SourceHead   string `json:"source_head"`
	TargetHead   string `json:"target_head"`
	RebasedHead  string `json:"rebased_head"`
}

// ---- stage/execute input structs (shared between both steps) ----

type stageCreateMRInput struct {
	Project            string `json:"project" jsonschema:"GitLab project path"`
	SourceBranch       string `json:"source_branch" jsonschema:"Already-pushed source branch (remote-only handoff)"`
	TargetBranch       string `json:"target,omitempty" jsonschema:"Target branch; defaults to the policy-resolved work target and must be policy-permitted"`
	Title              string `json:"title" jsonschema:"Merge request title"`
	Description        string `json:"description,omitempty" jsonschema:"Merge request description"`
	RemoveSourceBranch bool   `json:"remove_source_branch,omitempty" jsonschema:"Ask GitLab to delete the source branch on merge"`
}

type stageUpdateMRInput struct {
	Project     string  `json:"project" jsonschema:"GitLab project path"`
	MRIID       int     `json:"mr_iid" jsonschema:"Merge request IID"`
	Title       *string `json:"title,omitempty" jsonschema:"New title"`
	Description *string `json:"description,omitempty" jsonschema:"New description"`
}

type stageDiscussionInput struct {
	Project   string `json:"project" jsonschema:"GitLab project path"`
	MRIID     int    `json:"mr_iid" jsonschema:"Merge request IID"`
	Body      string `json:"body" jsonschema:"Comment body (Markdown)"`
	VersionID int    `json:"version_id" jsonschema:"Diff version id to anchor against (from list_mr_versions)"`
	NewPath   string `json:"new_path,omitempty" jsonschema:"File path on the new side (for inline anchoring)"`
	OldPath   string `json:"old_path,omitempty" jsonschema:"File path on the old side"`
	NewLine   *int   `json:"new_line,omitempty" jsonschema:"Line on the new side"`
	OldLine   *int   `json:"old_line,omitempty" jsonschema:"Line on the old side"`
}

type stageReplyInput struct {
	Project      string `json:"project" jsonschema:"GitLab project path"`
	MRIID        int    `json:"mr_iid" jsonschema:"Merge request IID"`
	DiscussionID string `json:"discussion_id" jsonschema:"Discussion to reply to"`
	Body         string `json:"body" jsonschema:"Reply body (Markdown)"`
}

type stageResolveInput struct {
	Project      string `json:"project" jsonschema:"GitLab project path"`
	MRIID        int    `json:"mr_iid" jsonschema:"Merge request IID"`
	DiscussionID string `json:"discussion_id" jsonschema:"Discussion to resolve or unresolve"`
	Resolve      bool   `json:"resolve" jsonschema:"true to resolve, false to unresolve"`
}

type stageRebaseInput struct {
	Project      string `json:"project" jsonschema:"GitLab project path"`
	SourceBranch string `json:"source_branch" jsonschema:"Already-pushed source branch to rebase and publish"`
	TargetBranch string `json:"target,omitempty" jsonschema:"Target branch; defaults to the policy-resolved work target and must be policy-permitted"`
}

// executeWriteInput re-presents the staged payload in full: any difference
// from the approved preview fails the binding with zero writes.
type executeWriteInput struct {
	RequestID string         `json:"request_id" jsonschema:"Request id from the staged preview"`
	Project   string         `json:"project" jsonschema:"GitLab project path (must match the preview)"`
	Operation string         `json:"operation" jsonschema:"Operation from the preview (create_mr, update_mr, add_discussion, reply, resolve_thread)"`
	Payload   map[string]any `json:"payload" jsonschema:"The exact payload from the preview"`
}

// RegisterWrites adds the staged-write tools. Reads and writes share the Deps.
// Rebase publication is registered only when a managed git workspace is
// attached (Deps.Git): an advertised tool that cannot run would mislead the
// operator and the client.
func RegisterWrites(s *mcp.Server, deps Deps) {
	registerSession[stageCreateMRInput](s, deps, "stage_create_mr",
		"Stage a merge-request creation for operator approval. Returns the exact preview to show the operator; nothing is written until approved and executed.",
		stageCreateMR)
	registerSession[stageUpdateMRInput](s, deps, "stage_update_mr",
		"Stage a merge-request edit (title/description) for operator approval.", stageUpdateMR)
	registerSession[stageDiscussionInput](s, deps, "stage_add_discussion",
		"Stage an MR comment, optionally anchored to a diff version and file/line, for operator approval.", stageAddDiscussion)
	registerSession[stageReplyInput](s, deps, "stage_reply",
		"Stage a reply to an MR discussion for operator approval. Resolution of the thread is a separate, explicitly chosen operation.", stageReply)
	registerSession[stageResolveInput](s, deps, "stage_resolve_thread",
		"Stage a thread resolution change (resolve or unresolve) for operator approval.", stageResolveThread)
	if deps.Git != nil {
		registerSession[stageRebaseInput](s, deps, "stage_rebase_publish",
			"Stage a rebase of an already-pushed source branch onto its policy-resolved target, for operator approval. The preview binds the exact source, target and rebased commits; publication happens only after approval and is lease-guarded against the approved source head.", stageRebasePublish)
	}
	registerSession[executeWriteInput](s, deps, "execute_write",
		"Execute an approved staged write exactly once. Re-presents the payload from the preview verbatim; any difference, expired or replayed request performs zero writes.", executeWrite)
}

// registerSession is registerRead plus the MCP session identity, which binds
// approvals to the session that staged them.
func registerSession[In any, Out any](s *mcp.Server, deps Deps, name, desc string, h func(ctx context.Context, deps Deps, sessionID string, args In) (Out, error)) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: desc},
		func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
			var zero Out
			sessionID := "unknown-session"
			if req.Session != nil && req.Session.ID() != "" {
				sessionID = req.Session.ID()
			}
			out, err := h(ctx, deps, sessionID, in)
			if err != nil {
				return nil, zero, err
			}
			return nil, out, nil
		})
}

// ---- stage handlers ----

func stageCreateMR(ctx context.Context, deps Deps, sessionID string, in stageCreateMRInput) (*approval.Preview, error) {
	const op = approval.OpCreateMR
	if err := deps.Gate.Authorize(ctx, in.Project, policyOp(op)); err != nil {
		return nil, err
	}
	target, err := deps.Effective.ResolveTarget(in.Project, in.TargetBranch)
	if err != nil {
		return nil, err
	}
	// Fresh state: both branches must exist at staging time, and the preview
	// binds their exact commit IDs — a moved branch requires a fresh preview,
	// because GitLab creates the MR from whatever the branch points at.
	source, err := deps.GitLab.Branch(ctx, in.Project, in.SourceBranch)
	if err != nil {
		return nil, userErr("source branch", in.Project, err)
	}
	targetBranch, err := deps.GitLab.Branch(ctx, in.Project, target)
	if err != nil {
		return nil, userErr("target branch", in.Project, err)
	}
	payload := createMRPayload{
		SourceBranch:       in.SourceBranch,
		TargetBranch:       target,
		Title:              in.Title,
		Description:        in.Description,
		RemoveSourceBranch: in.RemoveSourceBranch,
	}
	state := fmt.Sprintf("source=%s@%s;target=%s@%s",
		in.SourceBranch, branchHead(source), target, branchHead(targetBranch))
	return deps.Ledger.Stage(sessionID, in.Project, op, payload, deps.Effective.Revision, state)
}

func stageUpdateMR(ctx context.Context, deps Deps, sessionID string, in stageUpdateMRInput) (*approval.Preview, error) {
	const op = approval.OpUpdateMR
	if err := deps.Gate.Authorize(ctx, in.Project, policyOp(op)); err != nil {
		return nil, err
	}
	// Fresh state: current MR head; a moved MR invalidates the binding.
	mr, err := deps.GitLab.MergeRequest(ctx, in.Project, in.MRIID)
	if err != nil {
		return nil, userErr("merge request", in.Project, err)
	}
	payload := updateMRPayload{MRIID: in.MRIID, Title: in.Title, Description: in.Description}
	state := fmt.Sprintf("mr_iid=%d;head=%s", in.MRIID, mrHead(mr))
	return deps.Ledger.Stage(sessionID, in.Project, op, payload, deps.Effective.Revision, state)
}

func stageAddDiscussion(ctx context.Context, deps Deps, sessionID string, in stageDiscussionInput) (*approval.Preview, error) {
	const op = approval.OpAddDiscussion
	if err := deps.Gate.Authorize(ctx, in.Project, policyOp(op)); err != nil {
		return nil, err
	}
	// Fresh state: the MR's current head plus the anchoring version. GitLab
	// refuses positions anchored to a stale head, so a moved MR invalidates
	// the binding before any write is attempted.
	if _, err := deps.GitLab.MRVersionDiff(ctx, in.Project, in.MRIID, in.VersionID); err != nil {
		return nil, userErr("MR diff version", in.Project, err)
	}
	mr, err := deps.GitLab.MergeRequest(ctx, in.Project, in.MRIID)
	if err != nil {
		return nil, userErr("merge request", in.Project, err)
	}
	if (in.NewLine == nil) == (in.OldLine == nil) && (in.NewPath != "" || in.OldPath != "") {
		return nil, fmt.Errorf("inline anchoring requires exactly one of new_line or old_line")
	}
	payload := discussionPayload{
		MRIID: in.MRIID, Body: in.Body, VersionID: in.VersionID,
		NewPath: in.NewPath, OldPath: in.OldPath, NewLine: in.NewLine, OldLine: in.OldLine,
	}
	state := fmt.Sprintf("mr_iid=%d;version=%d;head=%s", in.MRIID, in.VersionID, mrHead(mr))
	return deps.Ledger.Stage(sessionID, in.Project, op, payload, deps.Effective.Revision, state)
}

func stageReply(ctx context.Context, deps Deps, sessionID string, in stageReplyInput) (*approval.Preview, error) {
	const op = approval.OpReply
	if err := deps.Gate.Authorize(ctx, in.Project, policyOp(op)); err != nil {
		return nil, err
	}
	mr, err := deps.GitLab.MergeRequest(ctx, in.Project, in.MRIID)
	if err != nil {
		return nil, userErr("merge request", in.Project, err)
	}
	payload := replyPayload{MRIID: in.MRIID, DiscussionID: in.DiscussionID, Body: in.Body}
	state := fmt.Sprintf("mr_iid=%d;head=%s;discussion=%s", in.MRIID, mrHead(mr), in.DiscussionID)
	return deps.Ledger.Stage(sessionID, in.Project, op, payload, deps.Effective.Revision, state)
}

func stageResolveThread(ctx context.Context, deps Deps, sessionID string, in stageResolveInput) (*approval.Preview, error) {
	const op = approval.OpResolveThread
	if err := deps.Gate.Authorize(ctx, in.Project, policyOp(op)); err != nil {
		return nil, err
	}
	// Fresh state: the discussion's current resolution. Resolving an already
	// resolved thread is refused at staging so the operator confirms real intent.
	d, err := deps.GitLab.Discussion(ctx, in.Project, in.MRIID, in.DiscussionID)
	if err != nil {
		return nil, userErr("discussion", in.Project, err)
	}
	if d.ResolvedState() == in.Resolve {
		return nil, fmt.Errorf("discussion %s is already resolved=%v", in.DiscussionID, in.Resolve)
	}
	payload := resolvePayload{MRIID: in.MRIID, DiscussionID: in.DiscussionID, Resolve: in.Resolve}
	state := fmt.Sprintf("mr_iid=%d;discussion=%s;resolved=%v", in.MRIID, in.DiscussionID, d.ResolvedState())
	return deps.Ledger.Stage(sessionID, in.Project, op, payload, deps.Effective.Revision, state)
}

func stageRebasePublish(ctx context.Context, deps Deps, sessionID string, in stageRebaseInput) (*approval.Preview, error) {
	const op = approval.OpRebasePublish
	if err := deps.Gate.Authorize(ctx, in.Project, policyOp(op)); err != nil {
		return nil, err
	}
	if deps.Git == nil {
		return nil, fmt.Errorf("no git workspace configured: rebase requires a managed workspace (qualified launch profile)")
	}
	target, err := deps.Effective.ResolveTarget(in.Project, in.TargetBranch)
	if err != nil {
		return nil, err
	}
	fetch, err := deps.Git.Fetch(ctx, in.SourceBranch, target)
	if err != nil {
		return nil, err
	}
	rebasedHead, err := deps.Git.Rebase(ctx, in.SourceBranch, target)
	if err != nil {
		return nil, err // conflicts surface here: nothing staged, nothing written
	}
	payload := rebasePublishPayload{
		SourceBranch: in.SourceBranch,
		TargetBranch: target,
		SourceHead:   fetch.SourceHead,
		TargetHead:   fetch.TargetHead,
		RebasedHead:  rebasedHead,
	}
	state := fmt.Sprintf("source=%s@%s;target=%s@%s", in.SourceBranch, fetch.SourceHead, target, fetch.TargetHead)
	return deps.Ledger.Stage(sessionID, in.Project, op, payload, deps.Effective.Revision, state)
}

// ---- execute ----

func executeWrite(ctx context.Context, deps Deps, sessionID string, in executeWriteInput) (*writeResult, error) {
	op := approval.Operation(in.Operation)
	if err := deps.Gate.Authorize(ctx, in.Project, policyOp(op)); err != nil {
		return nil, err
	}

	// Reconstruct payload + state exactly as staged; any difference fails.
	var state string
	switch op {
	case approval.OpCreateMR:
		var p createMRPayload
		if err := decodePayload(in.Payload, &p); err != nil {
			return nil, err
		}
		if _, err := deps.Effective.ResolveTarget(in.Project, p.TargetBranch); err != nil {
			return nil, err
		}
		source, err := deps.GitLab.Branch(ctx, in.Project, p.SourceBranch)
		if err != nil {
			return nil, userErr("source branch", in.Project, err)
		}
		target, err := deps.GitLab.Branch(ctx, in.Project, p.TargetBranch)
		if err != nil {
			return nil, userErr("target branch", in.Project, err)
		}
		state = fmt.Sprintf("source=%s@%s;target=%s@%s",
			p.SourceBranch, branchHead(source), p.TargetBranch, branchHead(target))
	case approval.OpUpdateMR:
		var p updateMRPayload
		if err := decodePayload(in.Payload, &p); err != nil {
			return nil, err
		}
		mr, err := deps.GitLab.MergeRequest(ctx, in.Project, p.MRIID)
		if err != nil {
			return nil, userErr("merge request", in.Project, err)
		}
		state = fmt.Sprintf("mr_iid=%d;head=%s", p.MRIID, mrHead(mr))
	case approval.OpAddDiscussion:
		var p discussionPayload
		if err := decodePayload(in.Payload, &p); err != nil {
			return nil, err
		}
		if _, err := deps.GitLab.MRVersionDiff(ctx, in.Project, p.MRIID, p.VersionID); err != nil {
			return nil, userErr("MR diff version", in.Project, err)
		}
		mr, err := deps.GitLab.MergeRequest(ctx, in.Project, p.MRIID)
		if err != nil {
			return nil, userErr("merge request", in.Project, err)
		}
		state = fmt.Sprintf("mr_iid=%d;version=%d;head=%s", p.MRIID, p.VersionID, mrHead(mr))
	case approval.OpReply:
		var p replyPayload
		if err := decodePayload(in.Payload, &p); err != nil {
			return nil, err
		}
		mr, err := deps.GitLab.MergeRequest(ctx, in.Project, p.MRIID)
		if err != nil {
			return nil, userErr("merge request", in.Project, err)
		}
		state = fmt.Sprintf("mr_iid=%d;head=%s;discussion=%s", p.MRIID, mrHead(mr), p.DiscussionID)
	case approval.OpResolveThread:
		var p resolvePayload
		if err := decodePayload(in.Payload, &p); err != nil {
			return nil, err
		}
		d, err := deps.GitLab.Discussion(ctx, in.Project, p.MRIID, p.DiscussionID)
		if err != nil {
			return nil, userErr("discussion", in.Project, err)
		}
		state = fmt.Sprintf("mr_iid=%d;discussion=%s;resolved=%v", p.MRIID, p.DiscussionID, d.ResolvedState())
	case approval.OpRebasePublish:
		var p rebasePublishPayload
		if err := decodePayload(in.Payload, &p); err != nil {
			return nil, err
		}
		if deps.Git == nil {
			return nil, fmt.Errorf("no git workspace configured: rebase requires a managed workspace (qualified launch profile)")
		}
		fetch, err := deps.Git.Fetch(ctx, p.SourceBranch, p.TargetBranch)
		if err != nil {
			return nil, err
		}
		state = fmt.Sprintf("source=%s@%s;target=%s@%s", p.SourceBranch, fetch.SourceHead, p.TargetBranch, fetch.TargetHead)
	default:
		return nil, fmt.Errorf("unknown operation %q", in.Operation)
	}

	// Single-use consumption: from here on the write is happening exactly once
	// or a recorded failure is reported (never a silent retry).
	if err := deps.Ledger.Consume(in.RequestID, sessionID, in.Project, op, in.Payload, deps.Effective.Revision, state); err != nil {
		return nil, err
	}

	switch op {
	case approval.OpCreateMR:
		var p createMRPayload
		_ = decodePayload(in.Payload, &p) // shape verified by Consume above
		mr, err := deps.GitLab.CreateMR(ctx, in.Project, gitlab.CreateMRInput{
			SourceBranch:       p.SourceBranch,
			TargetBranch:       p.TargetBranch,
			Title:              p.Title,
			Description:        p.Description,
			RemoveSourceBranch: p.RemoveSourceBranch,
		})
		if err != nil {
			return nil, writeFailed(op, err)
		}
		return &writeResult{Operation: string(op), MRIID: mr.IID, WebURL: mr.WebURL}, nil
	case approval.OpUpdateMR:
		var p updateMRPayload
		_ = decodePayload(in.Payload, &p)
		mr, err := deps.GitLab.UpdateMR(ctx, in.Project, p.MRIID, p.Title, p.Description)
		if err != nil {
			return nil, writeFailed(op, err)
		}
		return &writeResult{Operation: string(op), MRIID: mr.IID, WebURL: mr.WebURL}, nil
	case approval.OpAddDiscussion:
		var p discussionPayload
		_ = decodePayload(in.Payload, &p)
		var pos *gitlab.DiscussionPosition
		if p.NewPath != "" || p.OldPath != "" {
			v, err := deps.GitLab.MRVersionDiff(ctx, in.Project, p.MRIID, p.VersionID)
			if err != nil {
				return nil, writeFailed(op, err)
			}
			pos = &gitlab.DiscussionPosition{
				BaseSha: v.BaseCommitSha, StartSha: v.StartCommitSha, HeadSha: v.HeadCommitSha,
				NewPath: p.NewPath, OldPath: p.OldPath, NewLine: p.NewLine, OldLine: p.OldLine,
			}
		}
		d, err := deps.GitLab.CreateDiscussion(ctx, in.Project, p.MRIID, p.Body, pos)
		if err != nil {
			return nil, writeFailed(op, err)
		}
		return &writeResult{Operation: string(op), MRIID: p.MRIID, DiscussionID: d.ID}, nil
	case approval.OpReply:
		var p replyPayload
		_ = decodePayload(in.Payload, &p)
		d, err := deps.GitLab.AddDiscussionNote(ctx, in.Project, p.MRIID, p.DiscussionID, p.Body)
		if err != nil {
			return nil, writeFailed(op, err)
		}
		return &writeResult{Operation: string(op), MRIID: p.MRIID, DiscussionID: d.ID, Notes: len(d.Notes)}, nil
	case approval.OpResolveThread:
		var p resolvePayload
		_ = decodePayload(in.Payload, &p)
		d, err := deps.GitLab.ResolveDiscussion(ctx, in.Project, p.MRIID, p.DiscussionID, p.Resolve)
		if err != nil {
			return nil, writeFailed(op, err)
		}
		return &writeResult{Operation: string(op), MRIID: p.MRIID, DiscussionID: d.ID, Resolved: d.ResolvedState()}, nil
	case approval.OpRebasePublish:
		var p rebasePublishPayload
		_ = decodePayload(in.Payload, &p)
		// Re-rebase from the re-checked heads and publish with the lease on
		// the approved source head (feature-branch publication).
		head, err := deps.Git.Rebase(ctx, p.SourceBranch, p.TargetBranch)
		if err != nil {
			return nil, writeFailed(op, err)
		}
		if err := deps.Git.PushLease(ctx, p.SourceBranch, p.SourceHead, "gitlab-mcp-rebase-work"); err != nil {
			return nil, writeFailed(op, err)
		}
		return &writeResult{Operation: string(op), Branch: p.SourceBranch, Head: head}, nil
	}
	return nil, fmt.Errorf("unknown operation %q", in.Operation)
}

// writeFailed reports an approved write that GitLab refused or whose outcome
// is unknown. The approval is already consumed; recovery is re-staging, never
// replaying.
func writeFailed(op approval.Operation, err error) error {
	return fmt.Errorf("approved write %q failed after approval (approval consumed; re-stage to retry): %v", op, err)
}

type writeResult struct {
	Operation    string `json:"operation"`
	MRIID        int    `json:"mr_iid,omitempty"`
	DiscussionID string `json:"discussion_id,omitempty"`
	WebURL       string `json:"web_url,omitempty"`
	Notes        int    `json:"notes,omitempty"`
	Resolved     bool   `json:"resolved,omitempty"`
	Branch       string `json:"branch,omitempty"`
	Head         string `json:"head,omitempty"`
}

func decodePayload(m map[string]any, out any) error {
	buf, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("payload: %w", err)
	}
	if err := json.Unmarshal(buf, out); err != nil {
		return fmt.Errorf("payload does not match the operation's shape: %v", err)
	}
	return nil
}

func mrHead(mr *gitlab.MergeRequest) string {
	if mr.DiffRefs == nil {
		return ""
	}
	return mr.DiffRefs.HeadSha
}

func branchHead(b *gitlab.Branch) string {
	if b.Commit == nil {
		return ""
	}
	return b.Commit.ID
}
