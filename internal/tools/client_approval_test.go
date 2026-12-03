package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oleg-belov/gitlab-mcp/internal/approval"
	"github.com/oleg-belov/gitlab-mcp/internal/capabilities"
)

func TestClientApprovalForLocalInlineDiscussion(t *testing.T) {
	const project = "platform/sandbox"
	const body = "Keep the existing record in this branch."
	f := newWriteFake()
	current := f.mrs[1]
	var posted, confirmations atomic.Int64
	var staleVersion atomic.Bool
	mux := f.handler()
	mux.HandleFunc("GET /api/v4/projects/platform%2Fsandbox/merge_requests/1/versions/101", func(w http.ResponseWriter, _ *http.Request) {
		start := current.base
		if staleVersion.Load() {
			start = strings.Repeat("e", 40)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": 101, "base_commit_sha": current.base, "start_commit_sha": start, "head_commit_sha": current.head,
		})
	})
	mux.HandleFunc("POST /api/v4/projects/platform%2Fsandbox/merge_requests/1/discussions", func(w http.ResponseWriter, r *http.Request) {
		posted.Add(1)
		var got map[string]any
		want := map[string]any{
			"body": body,
			"position": map[string]any{
				"position_type": "text", "base_sha": current.base, "start_sha": current.base, "head_sha": current.head,
				"new_path": "new.go", "old_path": "old.go", "new_line": float64(3),
			},
		}
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("unexpected GitLab discussion request: %+v (%v)", got, err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "inline-thread"})
	})

	h := newHarness(t, &f.fakeGitLab, mux, writesPolicy)
	deps := h.deps
	deps.Gate = capabilities.NewLocalReviewGate(deps.Effective, deps.GitLab)
	deps.LocalPublish = true
	deps.ClientApproval = true
	var err error
	deps.Ledger, err = approval.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	server := mcp.NewServer(&mcp.Implementation{Name: "workday-test", Version: "1"}, nil)
	RegisterLocalPublish(server, deps, nil, "feature/")
	st, ct := mcp.NewInMemoryTransports()
	ctx := t.Context()
	go func() { _ = server.Run(ctx, st) }()
	opts := &mcp.ClientOptions{ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		for _, want := range []string{body, project, "add_discussion", current.head, "new.go", "old.go", `"new_line": 3`} {
			if !strings.Contains(req.Params.Message, want) {
				t.Errorf("approval preview missing %q: %s", want, req.Params.Message)
			}
		}
		if posted.Load() != 0 {
			t.Error("GitLab received a discussion before approval was executed")
		}
		if confirmations.Add(1) == 1 {
			return &mcp.ElicitResult{Action: "decline"}, nil
		}
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "Approve"}}, nil
	}}
	client, err := mcp.NewClient(&mcp.Implementation{Name: "operator-client", Version: "1"}, opts).Connect(ctx, ct,
		&mcp.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	args := map[string]any{"project": project, "mr_iid": 1, "body": "/merge", "version_id": 101,
		"new_path": "new.go", "old_path": "old.go", "new_line": 3}
	if msg := callErrOn(t, client, "stage_add_discussion", args); !strings.Contains(msg, "quick actions") {
		t.Fatalf("expected the quick action to be rejected: %s", msg)
	}
	args["body"] = body
	if msg := callErrOn(t, client, "stage_add_discussion", args); !strings.Contains(msg, "not approved") {
		t.Fatalf("expected the declined preview to fail: %s", msg)
	}
	if confirmations.Load() != 1 || posted.Load() != 0 {
		t.Fatal("invalid or declined input reached GitLab or requested extra approvals")
	}

	preview := callOn(t, client, "stage_add_discussion", args)
	if posted.Load() != 0 {
		t.Fatal("staging an approved discussion must not post it")
	}
	execute := map[string]any{
		"request_id": preview["request_id"], "project": project,
		"operation": "add_discussion", "payload": preview["payload"],
	}
	staleVersion.Store(true)
	if msg := callErrOn(t, client, "execute_write", execute); !strings.Contains(msg, "current MR diff") {
		t.Fatalf("expected execution to reject changed diff refs: %s", msg)
	}
	if posted.Load() != 0 {
		t.Fatal("an outdated diff position reached GitLab")
	}
	staleVersion.Store(false)
	result := callOn(t, client, "execute_write", execute)
	if result["discussion_id"] != "inline-thread" {
		t.Fatalf("missing GitLab discussion ID: %+v", result)
	}
	callErrOn(t, client, "execute_write", execute)
	if posted.Load() != 1 {
		t.Fatalf("expected one approved discussion, got %d", posted.Load())
	}
}

func TestClientApprovalForLocalReply(t *testing.T) {
	const body = "The approved test reset is present."
	for _, test := range []struct {
		name     string
		response *mcp.ElicitResult
		approved bool
	}{
		{name: "unsupported"},
		{name: "decline", response: &mcp.ElicitResult{Action: "decline"}},
		{name: "cancel", response: &mcp.ElicitResult{Action: "cancel"}},
		{name: "empty acceptance", response: &mcp.ElicitResult{Action: "accept", Content: map[string]any{}}},
		{name: "accept with decline selected", response: &mcp.ElicitResult{
			Action: "accept", Content: map[string]any{"decision": "Decline"},
		}},
		{name: "accept with approve selected", approved: true, response: &mcp.ElicitResult{
			Action: "accept", Content: map[string]any{"decision": "Approve"},
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newWriteFake()
			h := newHarness(t, &f.fakeGitLab, f.handler(), writesPolicy)
			deps := h.deps
			deps.LocalPublish = true
			deps.ClientApproval = true
			ledger, err := approval.Open(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			deps.Ledger = ledger

			server := mcp.NewServer(&mcp.Implementation{Name: "approval-test", Version: "1"}, nil)
			RegisterLocalPublish(server, deps, nil, "feature/")
			st, ct := mcp.NewInMemoryTransports()
			ctx := t.Context()
			go func() { _ = server.Run(ctx, st) }()
			opts := &mcp.ClientOptions{}
			if test.response != nil {
				opts.ElicitationHandler = func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
					for _, want := range []string{body, "platform/sandbox", "d1", "head="} {
						if !strings.Contains(req.Params.Message, want) {
							t.Errorf("approval preview missing %q: %s", want, req.Params.Message)
						}
					}
					if f.notesCreated.Load() != 0 {
						t.Error("GitLab received a write before the confirmation")
					}
					return test.response, nil
				}
			}
			client, err := mcp.NewClient(&mcp.Implementation{Name: "operator-client", Version: "1"}, opts).Connect(ctx, ct,
				&mcp.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			args := map[string]any{"project": "platform/sandbox", "mr_iid": 1, "discussion_id": "d1", "body": body}
			if !test.approved {
				if msg := callErrOn(t, client, "stage_reply", args); !strings.Contains(msg, "approv") {
					t.Fatalf("expected an approval failure: %s", msg)
				}
				if f.notesCreated.Load() != 0 {
					t.Fatal("the write reached GitLab without client approval")
				}
				return
			}
			preview := callOn(t, client, "stage_reply", args)
			if !strings.Contains(preview["approve_hint"].(string), "Approved in the MCP client") {
				t.Fatalf("approved preview: %+v", preview)
			}
			payload := preview["payload"].(map[string]any)
			if binding, ok := ledger.Get(preview["request_id"].(string)); !ok || binding.SessionID == "unknown-session" {
				t.Fatalf("preview is missing its local session binding: %+v", binding)
			}
			execute := map[string]any{
				"request_id": preview["request_id"], "project": "platform/sandbox",
				"operation": "reply", "payload": payload,
			}
			otherServer := mcp.NewServer(&mcp.Implementation{Name: "second-session", Version: "1"}, nil)
			RegisterLocalPublish(otherServer, deps, nil, "feature/")
			otherST, otherCT := mcp.NewInMemoryTransports()
			go func() { _ = otherServer.Run(ctx, otherST) }()
			otherClient, err := mcp.NewClient(&mcp.Implementation{Name: "second-client", Version: "1"}, nil).Connect(ctx, otherCT, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer otherClient.Close()
			if msg := callErrOn(t, otherClient, "execute_write", execute); !strings.Contains(msg, "different session") {
				t.Fatalf("unexpected cross-session error: %s", msg)
			}
			payload["body"] = "Edited after confirmation."
			callErrOn(t, client, "execute_write", execute)
			payload["body"] = body
			callOn(t, client, "execute_write", execute)
			callErrOn(t, client, "execute_write", execute)
			if f.notesCreated.Load() != 1 {
				t.Fatalf("expected one approved reply, got %d", f.notesCreated.Load())
			}
		})
	}
}

func TestClientApprovalContinuation(t *testing.T) {
	f := newWriteFake()
	h := newHarness(t, &f.fakeGitLab, f.handler(), writesPolicy)
	deps := h.deps
	deps.LocalPublish = true
	deps.ClientApproval = true
	ledger, err := approval.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	deps.Ledger = ledger
	server := mcp.NewServer(&mcp.Implementation{Name: "approval-test", Version: "1"}, nil)
	RegisterLocalPublish(server, deps, nil, "feature/")
	ctx := t.Context()
	connect := func() *mcp.ClientSession {
		t.Helper()
		st, ct := mcp.NewInMemoryTransports()
		if _, err := server.Connect(ctx, st, nil); err != nil {
			t.Fatal(err)
		}
		client, err := mcp.NewClient(&mcp.Implementation{Name: "operator-client", Version: "1"}, &mcp.ClientOptions{
			MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
			Capabilities: &mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{
				Form: &mcp.FormElicitationCapabilities{},
			}},
		}).Connect(ctx, ct, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = client.Close() })
		return client
	}
	first, second := connect(), connect()
	args := stageReplyInput{Project: "platform/sandbox", MRIID: 1, DiscussionID: "d1", Body: "Fixture reply."}
	stage := func(client *mcp.ClientSession, params *mcp.CallToolParams) *mcp.CallToolResult {
		t.Helper()
		res, err := client.CallTool(ctx, params)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	initial := stage(first, &mcp.CallToolParams{Name: "stage_reply", Arguments: args})
	if !initial.NeedsInput() || len(initial.InputRequests) != 1 || initial.RequestState == "" {
		t.Fatalf("stage_reply did not request approval: %+v", initial)
	}
	var inputID string
	for id := range initial.InputRequests {
		inputID = id
	}
	retry := mcp.CallToolParams{
		Name: "stage_reply", Arguments: args, RequestState: initial.RequestState,
		InputResponses: mcp.InputResponseMap{inputID: &mcp.ElicitResult{
			Action: "accept", Content: map[string]any{"decision": "Approve"},
		}},
	}
	edited := retry
	changed := args
	changed.Body = "Changed reply."
	edited.Arguments = changed
	for _, test := range []struct {
		name   string
		client *mcp.ClientSession
		params mcp.CallToolParams
	}{{"different connection", second, retry}, {"different arguments", first, edited}} {
		res := stage(test.client, &test.params)
		if !res.IsError || !strings.Contains(textOf(res), "no matching client approval") {
			t.Fatalf("%s: expected an approval mismatch, got %+v", test.name, res)
		}
	}
	retry.InputResponses[inputID] = &mcp.ElicitResult{Action: "accept", Content: map[string]any{}}
	if res := stage(first, &retry); !res.IsError || !strings.Contains(textOf(res), "not approved") {
		t.Fatalf("empty client acceptance was not rejected: %+v", res)
	}
	retry.InputResponses[inputID] = &mcp.ElicitResult{Action: "accept", Content: map[string]any{"decision": "Approve"}}
	if res := stage(first, &retry); !res.IsError || !strings.Contains(textOf(res), "no matching client approval") {
		t.Fatalf("expected the rejected continuation to be single-use, got %+v", res)
	}
}
