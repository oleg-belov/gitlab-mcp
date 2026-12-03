package tools

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oleg-belov/gitlab-mcp/internal/approval"
)

const writeApprovalInput = "approve_write"

const (
	writeApprovalDecision = "decision"
	writeApprovalAccept   = "Approve"
)

// Each stage tool owns its own pending previews. Only the client connection
// that requested a preview can resume it, with the same arguments.
type clientApprovalRequests struct {
	mu      sync.Mutex
	pending map[string]pendingClientApproval
}

type pendingClientApproval struct {
	session      *mcp.ServerSession
	argumentsSHA string
	preview      *approval.Preview
	expiry       *time.Timer
}

func registerStage[In any](s *mcp.Server, deps Deps, name, desc string, stage func(context.Context, Deps, string, In) (*approval.Preview, error)) {
	if !deps.ClientApproval {
		registerSession(s, deps, name, desc, stage)
		return
	}
	requests := clientApprovalRequests{pending: make(map[string]pendingClientApproval)}
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: desc},
		func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, *approval.Preview, error) {
			if req.Session == nil {
				return nil, nil, errors.New("write approval requires an active MCP connection")
			}
			caps := req.ClientCapabilities()
			if caps == nil || caps.Elicitation == nil || caps.Elicitation.Form == nil {
				return nil, nil, errors.New("write approval requires MCP client form elicitation")
			}
			argumentsSHA, err := approval.PayloadDigest(in)
			if err != nil {
				return nil, nil, err
			}
			if req.Params.RequestState != "" || len(req.Params.InputResponses) != 0 {
				preview, err := requests.confirm(ctx, deps.Ledger, req, argumentsSHA)
				return nil, preview, err
			}
			preview, err := stage(ctx, deps, writeSessionID(deps, req.Session), in)
			if err != nil {
				return nil, nil, err
			}
			result, err := requests.request(req.Session, argumentsSHA, preview)
			return result, nil, err
		})
}

func (r *clientApprovalRequests) request(session *mcp.ServerSession, argumentsSHA string, preview *approval.Preview) (*mcp.CallToolResult, error) {
	payload, err := json.MarshalIndent(preview.Payload, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode write preview: %w", err)
	}
	message := fmt.Sprintf("Approve GitLab write\n\nOperation: %s\nProject: %s\nRequest: %s\nState: %s\n\nExact payload:\n%s",
		preview.Operation, preview.Project, preview.RequestID, preview.State, payload)
	state := rand.Text()
	r.mu.Lock()
	r.pending[state] = pendingClientApproval{
		session: session, argumentsSHA: argumentsSHA, preview: preview,
		expiry: time.AfterFunc(time.Until(preview.ExpiresAt), func() {
			r.mu.Lock()
			delete(r.pending, state)
			r.mu.Unlock()
		}),
	}
	r.mu.Unlock()
	return &mcp.CallToolResult{
		RequestState: state,
		InputRequests: mcp.InputRequestMap{
			writeApprovalInput: &mcp.ElicitParams{
				Mode:    "form",
				Message: message,
				RequestedSchema: map[string]any{
					"type":     "object",
					"required": []string{writeApprovalDecision},
					"properties": map[string]any{
						writeApprovalDecision: map[string]any{
							"type":  "string",
							"title": "GitLab write decision",
							"enum":  []string{writeApprovalAccept, "Decline"},
						},
					},
				},
			},
		},
	}, nil
}

func (r *clientApprovalRequests) confirm(ctx context.Context, ledger *approval.Store, req *mcp.CallToolRequest, argumentsSHA string) (*approval.Preview, error) {
	preview, err := r.take(req.Params.RequestState, req.Session, argumentsSHA)
	if err != nil {
		return nil, err
	}
	result, _ := req.Params.InputResponses[writeApprovalInput].(*mcp.ElicitResult)
	if len(req.Params.InputResponses) != 1 || result == nil || result.Action != "accept" ||
		result.Content[writeApprovalDecision] != writeApprovalAccept {
		return nil, errors.New("GitLab write was not approved")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// The protocol attests to a client decision but does not supply a
	// verified person or operating-system identity.
	if err := ledger.Approve(preview.RequestID, "MCP client confirmation", "", preview.PolicyRevision); err != nil {
		return nil, err
	}
	preview.ApproveHint = "Approved in the MCP client. Execute the unchanged preview in this session."
	return preview, nil
}

func (r *clientApprovalRequests) take(state string, session *mcp.ServerSession, argumentsSHA string) (*approval.Preview, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	pending, ok := r.pending[state]
	if !ok || pending.session != session || pending.argumentsSHA != argumentsSHA {
		return nil, errors.New("no matching client approval request for this connection and arguments")
	}
	// Any decision consumes the continuation. The ledger still enforces the
	// preview deadline, exact payload, and single-use execution.
	delete(r.pending, state)
	pending.expiry.Stop()
	return pending.preview, nil
}
