package tools

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oleg-belov/gitlab-mcp/internal/approval"
	"github.com/oleg-belov/gitlab-mcp/internal/gitlab"
	"github.com/oleg-belov/gitlab-mcp/internal/gitwork"
)

const writesPolicy = `
schemaVersion: 2
profile: stdio
connection:
  gitlabUrl: https://gitlab.example.internal
  tokenEnv: GITLAB_MCP_TOKEN
policy:
  defaults:
    operations: [read, comment, write_branch, create_mr]
    requiredApprovals: 1
  projects:
    platform/sandbox:
      targets:
        allowed: [main, release/18.5]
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
		rw.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(rw).Encode(map[string]any{"id": len(w.notes["d1"]), "body": body})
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

// newWriteHarness wires the fake with an approval ledger and a policy that
// permits writes. It returns the ledger directory: tests approve through a
// handle opened separately from the server's, like the approve CLI process.
func newWriteHarness(t *testing.T) (*writeFake, *harness, string) {
	t.Helper()
	w := newWriteFake()
	h := newHarness(t, &w.fakeGitLab, w.handler(), writesPolicy)

	storeDir := t.TempDir()
	store, err := approval.Open(storeDir)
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
	return w, h, storeDir
}

// approveAsCLI approves a staged request through a store handle opened
// separately from the server's ledger handle, exercising the cross-process
// topology of the operator approve CLI.
func approveAsCLI(t *testing.T, dir, reqID, operator, policyRev string) {
	t.Helper()
	cli, err := approval.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.Approve(reqID, operator, "operator-shell (uid=501)", policyRev); err != nil {
		t.Fatalf("approve %s: %v", reqID, err)
	}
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
	w, h, storeDir := newWriteHarness(t)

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

	// Operator-only channel: approve through a store handle opened separately
	// from the server's, like the approve CLI process.
	reqID := preview["request_id"].(string)
	approveAsCLI(t, storeDir, reqID, "operator-a", h.deps.Effective.Revision)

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
	w, h, storeDir := newWriteHarness(t)

	preview := callOn(t, h.client, "stage_create_mr", map[string]any{
		"project": "platform/sandbox", "source_branch": "feature", "title": "Safe title",
	})
	reqID := preview["request_id"].(string)
	approveAsCLI(t, storeDir, reqID, "operator-a", h.deps.Effective.Revision)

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
	w, h, storeDir := newWriteHarness(t)

	preview := callOn(t, h.client, "stage_add_discussion", map[string]any{
		"project": "platform/sandbox", "mr_iid": 1, "body": "Inline note",
		"version_id": 101, "new_path": "a.go", "new_line": 3,
	})
	reqID := preview["request_id"].(string)
	approveAsCLI(t, storeDir, reqID, "operator-a", h.deps.Effective.Revision)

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

// TestCreateMRSourceMovedAfterApproval: the source branch advancing between
// approval and execution fails the binding with zero writes — the MR must be
// created from the commits the operator approved.
func TestCreateMRSourceMovedAfterApproval(t *testing.T) {
	w, h, storeDir := newWriteHarness(t)

	preview := callOn(t, h.client, "stage_create_mr", map[string]any{
		"project": "platform/sandbox", "source_branch": "feature", "title": "Add feature",
	})
	reqID := preview["request_id"].(string)
	if st, _ := preview["state"].(string); !strings.Contains(st, "@cccccccccccccccccccccccccccccccccccccccc") {
		t.Fatalf("preview must bind the exact source commit: %q", st)
	}
	approveAsCLI(t, storeDir, reqID, "operator-a", h.deps.Effective.Revision)

	// The source branch advances after approval.
	b := w.branches["feature"]
	b.head = "dddddddddddddddddddddddddddddddddddddddd"
	w.branches["feature"] = b

	payload := preview["payload"].(map[string]any)
	msg := callErrOn(t, h.client, "execute_write", map[string]any{
		"request_id": reqID, "project": "platform/sandbox",
		"operation": "create_mr", "payload": payload,
	})
	if !strings.Contains(msg, "state changed") {
		t.Fatalf("moved source branch must be detected: %q", msg)
	}
	if w.createdMRs.Load() != 0 {
		t.Fatal("moved source must not create the MR")
	}
}

// TestCreateMRTargetMovedAfterApproval: a target branch that moves between
// approval and execution fails the binding the same way.
func TestCreateMRTargetMovedAfterApproval(t *testing.T) {
	w, h, storeDir := newWriteHarness(t)

	preview := callOn(t, h.client, "stage_create_mr", map[string]any{
		"project": "platform/sandbox", "source_branch": "feature", "title": "Add feature",
	})
	reqID := preview["request_id"].(string)
	approveAsCLI(t, storeDir, reqID, "operator-a", h.deps.Effective.Revision)

	// The integration branch advances after approval.
	b := w.branches["main"]
	b.head = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	w.branches["main"] = b

	payload := preview["payload"].(map[string]any)
	msg := callErrOn(t, h.client, "execute_write", map[string]any{
		"request_id": reqID, "project": "platform/sandbox",
		"operation": "create_mr", "payload": payload,
	})
	if !strings.Contains(msg, "state changed") {
		t.Fatalf("moved target branch must be detected: %q", msg)
	}
	if w.createdMRs.Load() != 0 {
		t.Fatal("moved target must not create the MR")
	}
}

// TestReplyAndResolveRecovery: a reply that lands followed by a resolve that
// fails at GitLab is reported honestly; re-staging the resolve succeeds
// without a duplicate reply.
func TestReplyAndResolveRecovery(t *testing.T) {
	w, h, storeDir := newWriteHarness(t)

	// Stage + approve + execute the reply.
	reply := callOn(t, h.client, "stage_reply", map[string]any{
		"project": "platform/sandbox", "mr_iid": 1, "discussion_id": "d1",
		"body": "Verified against the current head.",
	})
	reqID := reply["request_id"].(string)
	approveAsCLI(t, storeDir, reqID, "operator-a", h.deps.Effective.Revision)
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
	approveAsCLI(t, storeDir, reqID2, "operator-a", h.deps.Effective.Revision)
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
	approveAsCLI(t, storeDir, reqID3, "operator-a", h.deps.Effective.Revision)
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

// rebaseHarness wires the fake GitLab (capability checks only) with a real
// local git remote + managed workspace for the rebase publish flow.
func rebaseHarness(t *testing.T) (*writeFake, *harness, string, string) {
	t.Helper()
	w := newWriteFake()
	h := newHarness(t, &w.fakeGitLab, w.handler(), writesPolicy)

	storeDir := t.TempDir()
	store, err := approval.Open(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	h.deps.Ledger = store

	// Local bare remote acting as GitLab with main + feature branches.
	bare := filepath.Join(t.TempDir(), "remote.git")
	runGit(t, "", "git", "init", "-q", "--bare", "-b", "main", bare)
	seed := filepath.Join(t.TempDir(), "seed")
	runGit(t, "", "git", "init", "-q", "-b", "main", seed)
	runGit(t, seed, "git", "config", "user.email", "t@invalid")
	runGit(t, seed, "git", "config", "user.name", "t")
	runGit(t, seed, "git", "commit", "--allow-empty", "-q", "-m", "base")
	runGit(t, seed, "git", "remote", "add", "origin", bare)
	runGit(t, seed, "git", "push", "-q", "origin", "main")
	runGit(t, seed, "git", "checkout", "-q", "-b", "feature")
	runGit(t, seed, "git", "commit", "--allow-empty", "-q", "-m", "feature work")
	runGit(t, seed, "git", "push", "-q", "origin", "feature")
	runGit(t, seed, "git", "checkout", "-q", "main")
	runGit(t, seed, "git", "commit", "--allow-empty", "-q", "-m", "main advanced")
	runGit(t, seed, "git", "push", "-q", "origin", "main")

	ws, err := gitwork.NewWorkspace(filepath.Join(t.TempDir(), "workspace"), gitwork.Remote{
		URL:               bare,
		TokenEnv:          "GITLAB_MCP_TOKEN",
		AllowFileProtocol: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	h.deps.Git = ws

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
	return w, h, storeDir, bare
}

func runGit(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...) //nolint:gosec // test helper
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v: %s", name, strings.Join(args, " "), err, out)
	}
	return strings.TrimRight(string(out), "\n")
}

func bareRef(t *testing.T, bare, ref string) string {
	t.Helper()
	return runGit(t, bare, "git", "rev-parse", ref)
}

// TestApprovedRebasePublishFlow: the rebased branch lands on the approved
// source head's branch, exactly once, after operator approval.
func TestApprovedRebasePublishFlow(t *testing.T) {
	_, h, storeDir, bare := rebaseHarness(t)

	preview := callOn(t, h.client, "stage_rebase_publish", map[string]any{
		"project": "platform/sandbox", "source_branch": "feature",
	})
	p := preview["payload"].(map[string]any)
	if p["source_branch"] != "feature" || p["target_branch"] != "main" {
		t.Fatalf("rebase preview wrong: %v", preview)
	}
	approvedSource := p["source_head"].(string)
	rebased := p["rebased_head"].(string)
	if approvedSource == rebased {
		t.Fatal("rebased head must differ from source head")
	}

	reqID := preview["request_id"].(string)
	approveAsCLI(t, storeDir, reqID, "operator-a", h.deps.Effective.Revision)
	out := callOn(t, h.client, "execute_write", map[string]any{
		"request_id": reqID, "project": "platform/sandbox",
		"operation": "rebase_publish", "payload": p,
	})
	if out["branch"] != "feature" || out["head"] == nil {
		t.Fatalf("publish result incomplete: %v", out)
	}
	if got := bareRef(t, bare, "refs/heads/feature"); got != out["head"].(string) {
		t.Fatalf("remote feature head %s != published %s", got, out["head"])
	}
	// The published history carries both target and source commits.
	log := runGit(t, bare, "git", "log", "--format=%s", "feature")
	for _, want := range []string{"main advanced", "feature work"} {
		if !strings.Contains(log, want) {
			t.Fatalf("published history missing %q: %s", want, log)
		}
	}
}

// TestRebasePublishCompetingUpdate: the source branch moves after approval;
// execution must fail with zero publication.
func TestRebasePublishCompetingUpdate(t *testing.T) {
	_, h, storeDir, bare := rebaseHarness(t)

	preview := callOn(t, h.client, "stage_rebase_publish", map[string]any{
		"project": "platform/sandbox", "source_branch": "feature",
	})
	reqID := preview["request_id"].(string)
	p := preview["payload"].(map[string]any)
	approveAsCLI(t, storeDir, reqID, "operator-a", h.deps.Effective.Revision)

	// Competing push advances feature beyond the approved head.
	seed := filepath.Join(t.TempDir(), "compete")
	runGit(t, "", "git", "clone", "-q", bare, seed)
	runGit(t, seed, "git", "config", "user.email", "t@invalid")
	runGit(t, seed, "git", "config", "user.name", "t")
	runGit(t, seed, "git", "checkout", "-q", "-b", "feature", "origin/feature")
	runGit(t, seed, "git", "commit", "--allow-empty", "-q", "-m", "competing commit")
	runGit(t, seed, "git", "push", "-q", "origin", "feature")

	msg := callErrOn(t, h.client, "execute_write", map[string]any{
		"request_id": reqID, "project": "platform/sandbox",
		"operation": "rebase_publish", "payload": p,
	})
	if !strings.Contains(msg, "state changed") && !strings.Contains(msg, "lease failed") {
		t.Fatalf("competing update must fail the publish: %q", msg)
	}
	// The remote tip must still be the competing commit: the rebased publish
	// must not have landed on top.
	tip := runGit(t, bare, "git", "log", "--format=%s", "-1", "feature")
	if tip != "competing commit" {
		t.Fatalf("publish landed despite the stale approval; remote tip = %q", tip)
	}
}

// TestRebaseConflictRefusesToStage: conflicting rebase surfaces at staging;
// nothing is staged or written.
func TestRebaseConflictRefusesToStage(t *testing.T) {
	_, h, _, bare := rebaseHarness(t)

	// Make feature conflict with main's tip.
	seed := filepath.Join(t.TempDir(), "conflict")
	runGit(t, "", "git", "clone", "-q", bare, seed)
	runGit(t, seed, "git", "config", "user.email", "t@invalid")
	runGit(t, seed, "git", "config", "user.name", "t")
	runGit(t, seed, "git", "checkout", "-q", "-b", "feature", "origin/feature")
	if err := osWriteFile(filepath.Join(seed, "shared.txt"), "feature side\n"); err != nil {
		t.Fatal(err)
	}
	runGit(t, seed, "git", "add", "-A")
	runGit(t, seed, "git", "commit", "-q", "-m", "feature touches shared")
	runGit(t, seed, "git", "push", "-q", "origin", "feature")
	runGit(t, seed, "git", "checkout", "-q", "main")
	if err := osWriteFile(filepath.Join(seed, "shared.txt"), "main side\n"); err != nil {
		t.Fatal(err)
	}
	runGit(t, seed, "git", "add", "-A")
	runGit(t, seed, "git", "commit", "-q", "-m", "main touches shared")
	runGit(t, seed, "git", "push", "-q", "origin", "main")

	msg := callErrOn(t, h.client, "stage_rebase_publish", map[string]any{
		"project": "platform/sandbox", "source_branch": "feature",
	})
	if !strings.Contains(msg, "conflict") {
		t.Fatalf("conflict must surface at staging: %q", msg)
	}
}

func osWriteFile(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o600)
}
