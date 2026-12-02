package tools

import (
	"context"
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

	"github.com/gitlab-mcp/gitlab-mcp/internal/approval"
	"github.com/gitlab-mcp/gitlab-mcp/internal/capabilities"
	"github.com/gitlab-mcp/gitlab-mcp/internal/config"
	"github.com/gitlab-mcp/gitlab-mcp/internal/gitlab"
	"github.com/gitlab-mcp/gitlab-mcp/internal/gitwork"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestLocalPublishThroughMCP(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("native Git required")
	}
	const token = "synthetic-publish-fixture"
	const project = "platform/sandbox"
	const branch = "feature/fixture"
	const patch = "diff --git a/fixture.txt b/fixture.txt\n--- a/fixture.txt\n+++ b/fixture.txt\n@@ -1 +1 @@\n-before\n+after\n"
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

	var created atomic.Int64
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
			_ = json.NewEncoder(w).Encode(map[string]any{"name": ref, "commit": map[string]string{"id": strings.TrimSpace(string(head))}})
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
	policy := strings.NewReplacer(
		"  tokenEnv: GITLAB_MCP_TOKEN\n", "",
		"[read, comment, write_branch, create_mr]", "[read, write_branch, create_mr]",
		"permitted: [main, release/18.5]", "default: master\n      permitted: [master, release/18.5]",
	).Replace(writesPolicy)
	eff, err := config.Parse([]byte(policy))
	if err != nil {
		t.Fatal(err)
	}
	ledger, err := approval.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{Effective: eff, GitLab: client, Ledger: ledger, Gate: capabilities.NewLocalReviewGate(eff, client)}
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
	stage := func(destination string) previewBinding {
		t.Helper()
		result := call("stage_local_patch", localPublishInput{
			Project: project, Branch: destination, Patch: patch,
			Message: "fixture commit", Title: "Fixture MR",
		}, false)
		raw, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		var preview previewBinding
		if err := json.Unmarshal(raw, &preview); err != nil || preview.Payload["base"] != base {
			t.Fatalf("wrong prepared base: %s (%v)", raw, err)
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

}
