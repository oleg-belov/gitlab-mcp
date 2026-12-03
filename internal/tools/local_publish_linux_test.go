package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oleg-belov/gitlab-mcp/internal/approval"
	"github.com/oleg-belov/gitlab-mcp/internal/capabilities"
	"github.com/oleg-belov/gitlab-mcp/internal/config"
	"github.com/oleg-belov/gitlab-mcp/internal/gitlab"
	"github.com/oleg-belov/gitlab-mcp/internal/gitwork"
)

// localPublishPolicy is a dedicated schema-2 fixture for this Linux-only
// publish flow. The default target is pinned to master, the fixture remote's
// only branch; the parse assertion below fails the test instead of letting a
// schema drift silently retarget publishes to the builtin default.
const localPublishPolicy = `
schemaVersion: 2
profile: stdio
connection:
  gitlabUrl: https://gitlab.example.internal
policy:
  defaults:
    operations: [read, comment, write_branch, create_mr]
    requiredApprovals: 1
  projects:
    platform/sandbox:
      targets:
        default: master
        allowed: [master, release/18.5]
        releaseTarget: release/18.5
`

func TestLocalPublishThroughMCP(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("native Git required")
	}
	const token = "synthetic-publish-fixture"
	const project = "platform/sandbox"
	const branch = "feature/fixture"
	const patch = "diff --git a/fixture.txt b/fixture.txt\n--- a/fixture.txt\n+++ b/fixture.txt\n@@ -1 +1 @@\n-before\n+after\n"
	const reply = "Verified the fixture change."
	root := t.TempDir()
	remote := filepath.Join(root, project+".git")
	source := t.TempDir()
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("fixture git %v: %s (%v)", args, out, err)
		}
		return strings.TrimSpace(string(out))
	}
	git(root, "init", "--bare", "--initial-branch=master", remote)
	git(remote, "config", "uploadpack.allowFilter", "true")
	git(remote, "config", "uploadpack.allowAnySHA1InWant", "true")
	git(source, "init", "--initial-branch=master", ".")
	if err := os.WriteFile(filepath.Join(source, "fixture.txt"), []byte("before\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(source, "add", "fixture.txt")
	git(source, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "base")
	base := git(source, "rev-parse", "HEAD")
	git(source, "push", remote, "master")

	var created, replies atomic.Int64
	var branchProtected atomic.Bool
	var moveSourceDuringPush atomic.Bool
	path := filepath.Join(git(root, "--exec-path"), "git-http-backend")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		t.Skip("git-http-backend required (Alpine git-daemon package)")
	}
	backend := &cgi.Handler{
		Path: path,
		Env:  []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=oauth2"},
	}
	apiPath := "/api/v4/projects/" + project
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/"+project+".git/") {
			user, pass, ok := r.BasicAuth()
			if !ok || user != "oauth2" || pass != token {
				w.Header().Set("WWW-Authenticate", `Basic realm="Fixture"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.URL.Query().Get("service") == "git-receive-pack" && moveSourceDuringPush.Swap(false) {
				cmd := exec.Command("git", "update-ref", "refs/heads/"+branch, "refs/heads/master")
				cmd.Dir = remote
				if err := cmd.Run(); err != nil {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
			}
			backend.ServeHTTP(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v4/personal_access_tokens/self":
			w.WriteHeader(http.StatusForbidden)
		case apiPath:
			_, _ = w.Write([]byte(`{"id":1,"visibility":"private","permissions":{}}`))
		case apiPath + "/repository/branches":
			_, _ = w.Write([]byte(`[]`))
		case apiPath + "/repository/branches/master", apiPath + "/repository/branches/" + branch:
			ref := strings.TrimPrefix(r.URL.Path, apiPath+"/repository/branches/")
			cmd := exec.Command("git", "rev-parse", "--verify", "refs/heads/"+ref)
			cmd.Dir = remote
			head, err := cmd.Output()
			if err != nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": ref, "protected": branchProtected.Load(),
				"commit": map[string]string{"id": strings.TrimSpace(string(head))},
			})
		case apiPath + "/merge_requests/7":
			cmd := exec.Command("git", "rev-parse", "--verify", "refs/heads/"+branch)
			cmd.Dir = remote
			head, err := cmd.Output()
			if err != nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(gitlab.MergeRequest{
				IID: 7, State: "opened", SourceProjectID: 1, TargetProjectID: 1, SourceBranch: branch, TargetBranch: "master",
				DiffRefs: &gitlab.DiffRefs{HeadSha: strings.TrimSpace(string(head))},
			})
		case apiPath + "/merge_requests/7/discussions/thread":
			notes := []gitlab.Note{{ID: 1, Body: "Review request", Resolvable: true}}
			if replies.Load() > 0 {
				notes = append(notes, gitlab.Note{ID: 2, Body: reply})
			}
			_ = json.NewEncoder(w).Encode(gitlab.Discussion{ID: "thread", Notes: notes})
		case apiPath + "/merge_requests/7/discussions/thread/notes":
			var body map[string]string
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil || body["body"] != reply {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			replies.Add(1)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(gitlab.Note{ID: 2, Body: reply})
		case apiPath + "/merge_requests":
			var request gitlab.CreateMRInput
			if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&request) != nil ||
				request.SourceBranch != branch || request.TargetBranch != "master" || request.Title != "Fixture MR" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			created.Add(1)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"iid":7,"source_branch":"feature/fixture","target_branch":"master","state":"opened"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	caPath := filepath.Join(root, "fixture.pem")
	if err := os.WriteFile(caPath, ca, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	origin := srv.URL
	client, err := gitlab.New(gitlab.Options{Origin: origin, CACert: ca, Token: token})
	if err != nil {
		t.Fatal(err)
	}
	eff, err := config.Parse([]byte(localPublishPolicy))
	if err != nil {
		t.Fatal(err)
	}
	if rules := eff.ProjectRules(project); rules == nil || rules.Targets.Default != "master" {
		t.Fatalf("fixture policy must resolve the default target to master for %s, got %+v", project, rules)
	}
	ledger, err := approval.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{Effective: eff, GitLab: client, Ledger: ledger, Gate: capabilities.NewLocalReviewGate(eff, client), LocalPublish: true}
	publisher, err := gitwork.NewLocalPublisher(ctx, t.TempDir(), origin+"/"+project+".git", token,
		"Fixture", "fixture@example.invalid", caPath)
	if err != nil {
		t.Fatal(err)
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "fixture", Version: "1"}, nil)
	RegisterLocalPublish(server, deps, publisher, "feature/")
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	go func() { _ = server.Run(ctx, serverTransport) }()
	session, err := mcp.NewClient(&mcp.Implementation{Name: "fixture-client", Version: "1"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	call := func(name string, arguments any, deny bool) *mcp.CallToolResult {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: arguments})
		if err != nil || result.IsError != deny {
			if result != nil {
				for _, block := range result.Content {
					if text, ok := block.(*mcp.TextContent); ok {
						t.Log(text.Text)
					}
				}
			}
			t.Fatalf("%s: want denial %t, got %+v (%v)", name, deny, result, err)
		}
		return result
	}
	call("stage_local_patch", localPublishInput{
		Project: project, Branch: branch, Patch: patch, Message: "fixture commit",
		Title: "Fixture MR", Description: "Please review.\n  /merge",
	}, true)
	type previewBinding struct {
		RequestID string         `json:"request_id"`
		Payload   map[string]any `json:"payload"`
	}
	readPreview := func(name string, args any) previewBinding {
		t.Helper()
		result := call(name, args, false)
		raw, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var preview previewBinding
		if err := json.Unmarshal(raw, &preview); err != nil {
			t.Fatal(err)
		}
		return preview
	}
	stage := func(destination string) previewBinding {
		t.Helper()
		preview := readPreview("stage_local_patch", localPublishInput{
			Project: project, Branch: destination, Patch: patch,
			Message: "fixture commit", Title: "Fixture MR",
		})
		if preview.Payload["base"] != base {
			t.Fatalf("wrong prepared base: %+v", preview.Payload)
		}
		return preview
	}
	preview := stage(branch)
	execute := executeWriteInput{RequestID: preview.RequestID, Project: project, Operation: string(publishLocalPatch), Payload: preview.Payload}
	call("execute_local_patch", execute, true)
	if created.Load() != 0 || exec.Command("git", "-C", remote, "show-ref", "--verify", "refs/heads/"+branch).Run() == nil {
		t.Fatal("unapproved write changed the remote")
	}
	if err := ledger.Approve(preview.RequestID, "operator", "fixture", eff.Revision); err != nil {
		t.Fatal(err)
	}
	execute.Payload["title"] = "Changed after approval"
	call("execute_local_patch", execute, true)
	execute.Payload["title"] = "Fixture MR"
	call("execute_local_patch", execute, false)
	call("execute_local_patch", execute, true)
	if head := git(remote, "rev-parse", "refs/heads/"+branch); head != preview.Payload["head"] {
		t.Fatalf("pushed head %s differs from the preview %v", head, preview.Payload["head"])
	}
	if content := git(remote, "show", "refs/heads/"+branch+":fixture.txt"); content != "after" || created.Load() != 1 {
		t.Fatalf("expected one approved MR and the patched file, got %d and %q", created.Load(), content)
	}
	const competingBranch = "feature/competing"
	racing := stage(competingBranch)
	if err := ledger.Approve(racing.RequestID, "operator", "fixture", eff.Revision); err != nil {
		t.Fatal(err)
	}
	git(remote, "update-ref", "refs/heads/"+competingBranch, base)
	call("execute_local_patch", executeWriteInput{
		RequestID: racing.RequestID, Project: project, Operation: string(publishLocalPatch), Payload: racing.Payload,
	}, true)
	if head := git(remote, "rev-parse", "refs/heads/"+competingBranch); head != base || created.Load() != 1 {
		t.Fatalf("competing branch must stay at %s with one MR, got head %s and %d MRs", base, head, created.Load())
	}

	git(source, "fetch", remote, branch)
	git(source, "checkout", "--detach", "FETCH_HEAD")
	if err := os.WriteFile(filepath.Join(source, "fixture.txt"), []byte("updated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(source, "-c", "user.name=Local author", "-c", "user.email=local@example.invalid", "commit", "-am", "exact local commit")
	localHead := git(source, "rev-parse", "HEAD")
	input := localUpdateInput{
		Project: project, MRIID: 7, Head: localHead,
		CommitObject: base64.StdEncoding.EncodeToString([]byte(git(source, "cat-file", "commit", "HEAD") + "\n")),
		Patch:        git(source, "diff", "--binary", "--full-index", "HEAD^", "HEAD") + "\n",
	}
	branchProtected.Store(true)
	call("stage_local_update", input, true)
	branchProtected.Store(false)
	updated := readPreview("stage_local_update", input)
	updateExecute := executeWriteInput{RequestID: updated.RequestID, Project: project, Operation: string(publishLocalUpdate), Payload: updated.Payload}
	call("execute_local_update", updateExecute, true)
	if head := git(remote, "rev-parse", "refs/heads/"+branch); head != preview.Payload["head"] {
		t.Fatal("unapproved update changed the source branch")
	}
	if err := ledger.Approve(updated.RequestID, "operator", "fixture", eff.Revision); err != nil {
		t.Fatal(err)
	}
	git(remote, "update-ref", "refs/heads/"+branch, base)
	call("execute_local_update", updateExecute, true)
	if head := git(remote, "rev-parse", "refs/heads/"+branch); head != base {
		t.Fatalf("stale update changed the source branch to %s", head)
	}
	git(remote, "update-ref", "refs/heads/"+branch, preview.Payload["head"].(string))
	branchProtected.Store(true)
	call("execute_local_update", updateExecute, true)
	branchProtected.Store(false)
	call("execute_local_update", updateExecute, false)
	call("execute_local_update", updateExecute, true)
	if head := git(remote, "rev-parse", "refs/heads/"+branch); head != localHead || created.Load() != 1 {
		t.Fatalf("expected the original local SHA and one MR, got %s and %d MRs", head, created.Load())
	}

	replyInput := stageReplyInput{Project: project, MRIID: 7, DiscussionID: "thread", Body: reply}
	call("stage_reply", stageReplyInput{Project: project, MRIID: 7, DiscussionID: "thread", Body: "/merge"}, true)
	stagedReply := readPreview("stage_reply", replyInput)
	replyExecute := executeWriteInput{RequestID: stagedReply.RequestID, Project: project, Operation: string(approval.OpReply), Payload: stagedReply.Payload}
	call("execute_write", replyExecute, true)
	if replies.Load() != 0 {
		t.Fatal("unapproved reply reached GitLab")
	}
	if err := ledger.Approve(stagedReply.RequestID, "operator", "fixture", eff.Revision); err != nil {
		t.Fatal(err)
	}
	replyResult := call("execute_write", replyExecute, false)
	rawReply, err := json.Marshal(replyResult.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var confirmation writeResult
	if err := json.Unmarshal(rawReply, &confirmation); err != nil || confirmation.NoteID != 2 || confirmation.DiscussionID != "thread" {
		t.Fatalf("unexpected reply confirmation: %+v (%v)", confirmation, err)
	}
	call("execute_write", replyExecute, true)
	call("stage_reply", replyInput, true)
	if replies.Load() != 1 {
		t.Fatalf("expected one reply, got %d", replies.Load())
	}

	// The target advances after the feature branch exists. Both a conflict and
	// a stale target must be rejected before any source branch rewrite.
	git(source, "checkout", "master")
	if err := os.WriteFile(filepath.Join(source, "fixture.txt"), []byte("conflict\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(source, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-am", "conflicting target")
	conflictingTarget := git(source, "rev-parse", "HEAD")
	git(source, "push", remote, "master")
	rebaseInput := localRebaseInput{Project: project, MRIID: 7}
	conflict := call("stage_local_rebase", rebaseInput, true)
	if message, ok := conflict.Content[0].(*mcp.TextContent); !ok {
		t.Fatalf("expected a text error, got %T", conflict.Content[0])
	} else if !strings.Contains(message.Text, "rebase conflict") {
		t.Fatalf("expected a rebase conflict, got %q", message.Text)
	}
	git(source, "checkout", "--detach", base)
	if err := os.WriteFile(filepath.Join(source, "target.txt"), []byte("new target\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(source, "add", "target.txt")
	git(source, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "advance target")
	targetHead := git(source, "rev-parse", "HEAD")
	git(source, "push", "--force-with-lease=refs/heads/master:"+conflictingTarget, remote, "HEAD:refs/heads/master")
	rebase := readPreview("stage_local_rebase", rebaseInput)
	if rebase.Payload["source_head"] != localHead || rebase.Payload["target_head"] != targetHead {
		t.Fatalf("rebase did not bind the actual input refs: %+v", rebase.Payload)
	}
	rebaseExecute := executeWriteInput{RequestID: rebase.RequestID, Project: project, Operation: string(rebaseLocalMR), Payload: rebase.Payload}
	call("execute_local_rebase", rebaseExecute, true)
	if err := ledger.Approve(rebase.RequestID, "operator", "fixture", eff.Revision); err != nil {
		t.Fatal(err)
	}
	git(remote, "update-ref", "refs/heads/master", conflictingTarget, targetHead)
	call("execute_local_rebase", rebaseExecute, true)
	if head := git(remote, "rev-parse", "refs/heads/"+branch); head != localHead {
		t.Fatalf("staging, lack of approval or a moved target changed the source to %s", head)
	}
	git(remote, "update-ref", "refs/heads/master", targetHead, conflictingTarget)
	moveSourceDuringPush.Store(true)
	call("execute_local_rebase", rebaseExecute, true)
	if head := git(remote, "rev-parse", "refs/heads/"+branch); head != targetHead {
		t.Fatalf("the rebase overwrote a competing source update: got %s, want %s", head, targetHead)
	}
	git(remote, "update-ref", "refs/heads/"+branch, localHead, targetHead)
	rebase = readPreview("stage_local_rebase", rebaseInput)
	rebasedHead := rebase.Payload["rebased_head"]
	rebaseExecute.RequestID, rebaseExecute.Payload = rebase.RequestID, rebase.Payload
	if err := ledger.Approve(rebase.RequestID, "operator", "fixture", eff.Revision); err != nil {
		t.Fatal(err)
	}
	call("execute_local_rebase", rebaseExecute, false)
	call("execute_local_rebase", rebaseExecute, true)
	if head := git(remote, "rev-parse", "refs/heads/"+branch); head != rebasedHead {
		t.Fatalf("published head %s differs from the approved head %v", head, rebasedHead)
	}
	git(remote, "merge-base", "--is-ancestor", targetHead, "refs/heads/"+branch)
	if content := git(remote, "show", "refs/heads/"+branch+":fixture.txt"); content != "updated" {
		t.Fatalf("rebased branch lost the source changes: %q", content)
	}
}
