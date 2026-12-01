package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gitlab-mcp/gitlab-mcp/internal/approval"
	"github.com/gitlab-mcp/gitlab-mcp/internal/gitlab"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const writesPolicy = `
schemaVersion: 1
gitlab:
  origin: https://gitlab.example.internal
  tokenEnv: GITLAB_MCP_TOKEN
defaults:
  permittedOperations: [read, comment, create_mr]
  requiredApprovals: 1
projects:
  - id: platform/sandbox
    targets:
      permitted: [main, release/18.5]
      releaseTarget: release/18.5
`

// writeFake extends the read fake with stateful write endpoints.
type writeFake struct {
	fakeGitLab
	mrSeq        int
	createdMRs   atomic.Int64
	updatedMRs   atomic.Int64
	notesCreated atomic.Int64
	resolves     atomic.Int64
	resolveFail  atomic.Bool           // simulate a resolve that fails at GitLab
	notes        map[string][]fakeNote // discussion id -> notes
	discussions  map[string]*fakeThread
}

type fakeThread struct {
	id       string
	resolved bool
}

type fakeNote struct {
	id   int
	body string
}

func newWriteFake() *writeFake {
	w := &writeFake{
		notes:       map[string][]fakeNote{},
		discussions: map[string]*fakeThread{},
	}
	w.projects = map[string]int{"platform/sandbox": 30}
	w.branches = map[string]fakeBranch{
		"main":    {name: "main", head: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
		"feature": {name: "feature", head: "cccccccccccccccccccccccccccccccccccccccc"},
	}
	w.mrs = map[int]fakeMR{
		1: {iid: 1, title: "Existing MR", source: "feature", target: "main",
			base: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			head: "cccccccccccccccccccccccccccccccccccccccc", state: "opened"},
	}
	w.versions = map[int][]fakeVersion{
		1: {{id: 101, head: "cccccccccccccccccccccccccccccccccccccccc", base: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}},
	}
	w.discussions["d1"] = &fakeThread{id: "d1"}
	return w
}

func (w *writeFake) handler() *http.ServeMux {
	mux := w.fakeGitLab.handler().(*http.ServeMux)

	register := func(pattern string, h http.HandlerFunc) {
		mux.Handle(pattern, h)
	}

	register("/api/v4/projects/platform%2Fsandbox/merge_requests", func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			rw.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var in gitlab.CreateMRInput
		_ = json.NewDecoder(r.Body).Decode(&in)
		if in.SourceBranch == "missing" {
			rw.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(rw).Encode(map[string]any{"message": "source branch does not exist"})
			return
		}
		w.createdMRs.Add(1)
		w.mrSeq++
		iid := 10 + w.mrSeq
		w.mrs[iid] = fakeMR{iid: iid, title: in.Title, source: in.SourceBranch, target: in.TargetBranch, state: "opened"}
		_ = json.NewEncoder(rw).Encode(map[string]any{
			"iid": iid, "title": in.Title, "state": "opened",
			"source_branch": in.SourceBranch, "target_branch": in.TargetBranch,
			"web_url": "https://gitlab.example.internal/platform/sandbox/-/merge_requests/" + itoa(iid),
		})
	})

	register("/api/v4/projects/platform%2Fsandbox/merge_requests/1", func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			m := w.mrs[1]
			_ = json.NewEncoder(rw).Encode(map[string]any{
				"iid": m.iid, "title": m.title, "state": m.state,
				"source_branch": m.source, "target_branch": m.target,
				"diff_refs": map[string]any{"base_sha": m.base, "head_sha": m.head, "start_sha": m.base},
			})
			return
		}
		if r.Method != http.MethodPut {
			rw.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		w.updatedMRs.Add(1)
		title := "Existing MR"
		if v, ok := in["title"].(string); ok {
			title = v
		}
		_ = json.NewEncoder(rw).Encode(map[string]any{"iid": 1, "title": title, "state": "opened"})
	})

	register("/api/v4/projects/platform%2Fsandbox/merge_requests/1/discussions", func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			rw.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var in struct {
			Body     string         `json:"body"`
			Position map[string]any `json:"position"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		id := "d-new-" + itoa(len(w.discussions)+10)
		w.discussions[id] = &fakeThread{id: id}
		w.notes[id] = append(w.notes[id], fakeNote{id: len(w.notes[id]) + 1, body: in.Body})
		note := map[string]any{"id": 1, "body": in.Body, "resolvable": false,
			"author": map[string]any{"username": "gitlab-mcp", "id": 9}}
		out := map[string]any{"id": id, "notes": []any{note}}
		if in.Position != nil {
			note["position"] = in.Position
		}
		_ = json.NewEncoder(rw).Encode(out)
	})

	register("/api/v4/projects/platform%2Fsandbox/merge_requests/1/discussions/d1", func(rw http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(rw).Encode(w.threadOut("d1"))
		case http.MethodPut:
			if w.resolveFail.Load() {
				rw.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(rw).Encode(map[string]any{"message": "internal error"})
				return
			}
			var in map[string]any
			_ = json.NewDecoder(r.Body).Decode(&in)
			w.resolves.Add(1)
			resolved, _ := in["resolved"].(bool)
			w.discussions["d1"].resolved = resolved
			_ = json.NewEncoder(rw).Encode(w.threadOut("d1"))
		default:
			rw.WriteHeader(http.StatusMethodNotAllowed)
		}
	})

	register("/api/v4/projects/platform%2Fsandbox/merge_requests/1/discussions/d1/notes", func(rw http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			rw.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		w.notesCreated.Add(1)
		body, _ := in["body"].(string)
		w.notes["d1"] = append(w.notes["d1"], fakeNote{id: len(w.notes["d1"]) + 1, body: body})
		_ = json.NewEncoder(rw).Encode(map[string]any{
			"id":    "d1",
			"notes": []any{map[string]any{"id": len(w.notes["d1"]), "body": body}},
		})
	})

	return mux
}

func (w *writeFake) threadOut(id string) map[string]any {
	thr := w.discussions[id]
	notes := []any{}
	for _, n := range w.notes[id] {
		notes = append(notes, map[string]any{"id": n.id, "body": n.body,
			"resolvable": true, "resolved": thr.resolved,
			"author": map[string]any{"username": "reviewer", "id": 5}})
	}
	if len(notes) == 0 {
		notes = append(notes, map[string]any{"id": 1, "body": "Please fix",
			"resolvable": true, "resolved": thr.resolved,
			"author":      map[string]any{"username": "reviewer", "id": 5},
			"resolved_by": map[string]any{"username": "gitlab-mcp", "id": 9}})
	}
	return map[string]any{"id": id, "notes": notes}
}

// writeHarness wires the fake with an approval ledger and a policy that
// permits writes.
func newWriteHarness(t *testing.T) (*writeFake, *harness, *approval.Store) {
	t.Helper()
	w := newWriteFake()
	h := newHarness(t, &w.fakeGitLab, w.handler(), writesPolicy)

	store, err := approval.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	h.deps.Ledger = store

	// Re-register the server with writes enabled: build a fresh server with
	// the same deps plus the ledger.
	server := mcp.NewServer(&mcp.Implementation{Name: "gitlab-mcp-test", Version: "test"}, nil)
	registerWithLedger(server, h.deps)

	st, ct := mcp.NewInMemoryTransports()
	go func() { _ = server.Run(context.Background(), st) }()
	mc := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := mc.Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	h.client = session
	return w, h, store
}

// callOn is call() against an explicit session.
func callOn(t *testing.T, sess *mcp.ClientSession, name string, args map[string]any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(args)
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: name, Arguments: json.RawMessage(raw),
	})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res.IsError {
		t.Fatalf("%s returned tool error: %s", name, textOf(res))
	}
	var out map[string]any
	buf, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(buf, &out); err != nil {
		t.Fatalf("%s: bad structured content: %v", name, err)
	}
	return out
}

func textOf(res *mcp.CallToolResult) string {
	if len(res.Content) == 0 {
		return ""
	}
	tc, _ := res.Content[0].(*mcp.TextContent)
	if tc == nil {
		return ""
	}
	return tc.Text
}

func callErrOn(t *testing.T, sess *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(args)
	res, err := sess.CallTool(context.Background(), &mcp.CallToolParams{
		Name: name, Arguments: json.RawMessage(raw),
	})
	if err != nil {
		return err.Error()
	}
	if !res.IsError {
		t.Fatalf("%s: expected tool error, got success", name)
	}
	return textOf(res)
}

const (
	sessID = "sess-1"
)

// TestApprovedMRCreateFlow: stage → operator approve → execute → exactly one
// MR created with the approved payload.
func TestApprovedMRCreateFlow(t *testing.T) {
	w, h, store := newWriteHarness(t)

	preview := callOn(t, h.client, "stage_create_mr", map[string]any{
		"project": "platform/sandbox", "source_branch": "feature",
		"title": "Add feature", "description": "Adds the feature.",
	})
	if preview["request_id"] == nil || preview["operation"] != "create_mr" {
		t.Fatalf("preview incomplete: %v", preview)
	}
	if preview["payload"].(map[string]any)["target_branch"] != "main" {
		t.Fatalf("target not policy-resolved into preview: %v", preview)
	}
	if w.createdMRs.Load() != 0 {
		t.Fatal("staging must not write")
	}

	// Operator-only channel: approve through a fresh store handle (the CLI path).
	reqID := preview["request_id"].(string)
	if err := store.Approve(reqID, "operator-a", h.deps.Effective.Revision); err != nil {
		t.Fatalf("approve: %v", err)
	}

	payload := preview["payload"].(map[string]any)
	out := callOn(t, h.client, "execute_write", map[string]any{
		"request_id": reqID, "project": "platform/sandbox",
		"operation": "create_mr", "payload": payload,
	})
	if out["mr_iid"] == nil || out["web_url"] == nil {
		t.Fatalf("write result incomplete: %v", out)
	}
	if w.createdMRs.Load() != 1 {
		t.Fatalf("expected exactly 1 created MR, got %d", w.createdMRs.Load())
	}

	// Replay: same execute again → zero additional writes.
	msg := callErrOn(t, h.client, "execute_write", map[string]any{
		"request_id": reqID, "project": "platform/sandbox",
		"operation": "create_mr", "payload": payload,
	})
	if !strings.Contains(msg, "already executed") {
		t.Fatalf("replayed execute must fail: %q", msg)
	}
	if w.createdMRs.Load() != 1 {
		t.Fatalf("replay must not write again: %d", w.createdMRs.Load())
	}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// TestWriteDeniedWithoutApproval: executing an unapproved staged request and
// executing an unknown request both perform zero writes.
func TestWriteDeniedWithoutApproval(t *testing.T) {
	w, h, _ := newWriteHarness(t)

	preview := callOn(t, h.client, "stage_update_mr", map[string]any{
		"project": "platform/sandbox", "mr_iid": 1, "title": "Renamed",
	})
	reqID := preview["request_id"].(string)
	payload := preview["payload"].(map[string]any)

	msg := callErrOn(t, h.client, "execute_write", map[string]any{
		"request_id": reqID, "project": "platform/sandbox",
		"operation": "update_mr", "payload": payload,
	})
	if !strings.Contains(msg, "not approved") {
		t.Fatalf("unapproved execute must be refused: %q", msg)
	}
	if w.updatedMRs.Load() != 0 {
		t.Fatal("unapproved execute must not write")
	}

	msg = callErrOn(t, h.client, "execute_write", map[string]any{
		"request_id": "req_missing", "project": "platform/sandbox",
		"operation": "update_mr", "payload": payload,
	})
	if !strings.Contains(msg, "not found") {
		t.Fatalf("unknown request must be refused: %q", msg)
	}
}

// TestPayloadEditDetected: tampering with the payload between approval and
// execution performs zero writes.
func TestPayloadEditDetected(t *testing.T) {
	w, h, store := newWriteHarness(t)

	preview := callOn(t, h.client, "stage_create_mr", map[string]any{
		"project": "platform/sandbox", "source_branch": "feature", "title": "Safe title",
	})
	reqID := preview["request_id"].(string)
	if err := store.Approve(reqID, "operator-a", h.deps.Effective.Revision); err != nil {
		t.Fatal(err)
	}

	payload := preview["payload"].(map[string]any)
	tampered := map[string]any{}
	for k, v := range payload {
		tampered[k] = v
	}
	tampered["title"] = "Injected title"

	msg := callErrOn(t, h.client, "execute_write", map[string]any{
		"request_id": reqID, "project": "platform/sandbox",
		"operation": "create_mr", "payload": tampered,
	})
	if !strings.Contains(msg, "payload does not match") {
		t.Fatalf("payload edit must be detected: %q", msg)
	}
	if w.createdMRs.Load() != 0 {
		t.Fatal("edited payload must not write")
	}
}

// TestStaleStateDetected: the MR head moving between staging and execution
// fails the binding with zero writes.
func TestStaleStateDetected(t *testing.T) {
	w, h, store := newWriteHarness(t)

	preview := callOn(t, h.client, "stage_add_discussion", map[string]any{
		"project": "platform/sandbox", "mr_iid": 1, "body": "Inline note",
		"version_id": 101, "new_path": "a.go", "new_line": 3,
	})
	reqID := preview["request_id"].(string)
	if err := store.Approve(reqID, "operator-a", h.deps.Effective.Revision); err != nil {
		t.Fatal(err)
	}

	// The MR advances before execution: the anchored head is stale.
	w.mrs[1] = fakeMR{iid: 1, title: "Existing MR", source: "feature", target: "main",
		base: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		head: "ffffffffffffffffffffffffffffffffffffffff", state: "opened"}

	payload := preview["payload"].(map[string]any)
	msg := callErrOn(t, h.client, "execute_write", map[string]any{
		"request_id": reqID, "project": "platform/sandbox",
		"operation": "add_discussion", "payload": payload,
	})
	if !strings.Contains(msg, "state changed") {
		t.Fatalf("stale state must be detected: %q", msg)
	}
	if w.notesCreated.Load() != 0 {
		t.Fatal("stale anchoring must not write")
	}
}

// TestReplyAndResolveRecovery: a reply that lands followed by a resolve that
// fails at GitLab is reported honestly; re-staging the resolve succeeds
// without a duplicate reply.
func TestReplyAndResolveRecovery(t *testing.T) {
	w, h, store := newWriteHarness(t)

	// Stage + approve + execute the reply.
	reply := callOn(t, h.client, "stage_reply", map[string]any{
		"project": "platform/sandbox", "mr_iid": 1, "discussion_id": "d1",
		"body": "Verified against the current head.",
	})
	reqID := reply["request_id"].(string)
	if err := store.Approve(reqID, "operator-a", h.deps.Effective.Revision); err != nil {
		t.Fatal(err)
	}
	out := callOn(t, h.client, "execute_write", map[string]any{
		"request_id": reqID, "project": "platform/sandbox",
		"operation": "reply", "payload": reply["payload"],
	})
	if out["discussion_id"] != "d1" {
		t.Fatalf("reply result wrong: %v", out)
	}
	if w.notesCreated.Load() != 1 {
		t.Fatalf("expected exactly one reply, got %d", w.notesCreated.Load())
	}

	// Resolution fails at GitLab on the first attempt.
	w.resolveFail.Store(true)
	resolve := callOn(t, h.client, "stage_resolve_thread", map[string]any{
		"project": "platform/sandbox", "mr_iid": 1, "discussion_id": "d1", "resolve": true,
	})
	reqID2 := resolve["request_id"].(string)
	if err := store.Approve(reqID2, "operator-a", h.deps.Effective.Revision); err != nil {
		t.Fatal(err)
	}
	errMsg := callErrOn(t, h.client, "execute_write", map[string]any{
		"request_id": reqID2, "project": "platform/sandbox",
		"operation": "resolve_thread", "payload": resolve["payload"],
	})
	if !strings.Contains(errMsg, "failed after approval") {
		t.Fatalf("failed resolution must be reported: %q", errMsg)
	}

	// Recovery: re-stage the resolve (fresh state) and execute; the reply is
	// not duplicated.
	w.resolveFail.Store(false)
	resolve2 := callOn(t, h.client, "stage_resolve_thread", map[string]any{
		"project": "platform/sandbox", "mr_iid": 1, "discussion_id": "d1", "resolve": true,
	})
	reqID3 := resolve2["request_id"].(string)
	if err := store.Approve(reqID3, "operator-a", h.deps.Effective.Revision); err != nil {
		t.Fatal(err)
	}
	out2 := callOn(t, h.client, "execute_write", map[string]any{
		"request_id": reqID3, "project": "platform/sandbox",
		"operation": "resolve_thread", "payload": resolve2["payload"],
	})
	if out2["resolved"] != true {
		t.Fatalf("recovery resolution failed: %v", out2)
	}
	if w.notesCreated.Load() != 1 {
		t.Fatalf("recovery must not duplicate the reply: %d", w.notesCreated.Load())
	}
}

// TestWriteOpsRequirePolicyPermission: a reads-only project cannot stage
// writes at all.
func TestWriteOpsRequirePolicyPermission(t *testing.T) {
	_, h, _ := newWriteHarness(t)
	msg := callErrOn(t, h.client, "stage_create_mr", map[string]any{
		"project": "platform/restricted", "source_branch": "feature", "title": "x",
	})
	if !strings.Contains(msg, "allowlist") {
		t.Fatalf("out-of-allowlist staging must fail: %q", msg)
	}
}

// registerWithLedger registers reads + writes with the ledger attached.
func registerWithLedger(s *mcp.Server, deps Deps) {
	Register(s, deps)
	RegisterWrites(s, deps)
}
