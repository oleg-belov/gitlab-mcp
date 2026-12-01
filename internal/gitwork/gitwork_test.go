package gitwork

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// localRemote builds a bare repository acting as the GitLab remote, with a
// `main` integration branch and an already-pushed `feature` branch.
func localRemote(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	bare := filepath.Join(dir, "remote.git")
	run(t, "", "git", "init", "-q", "--bare", "-b", "main", bare)

	work := filepath.Join(dir, "seed")
	run(t, "", "git", "init", "-q", "-b", "main", work)
	cfg(t, work)
	run(t, work, "git", "commit", "--allow-empty", "-q", "-m", "base")
	run(t, work, "git", "remote", "add", "origin", bare)
	run(t, work, "git", "push", "-q", "origin", "main")

	// feature: two commits ahead of main
	run(t, work, "git", "checkout", "-q", "-b", "feature")
	run(t, work, "git", "commit", "--allow-empty", "-q", "-m", "feature one")
	run(t, work, "git", "commit", "--allow-empty", "-q", "-m", "feature two")
	run(t, work, "git", "push", "-q", "origin", "feature")

	// advance main by one commit (the rebase target moves)
	run(t, work, "git", "checkout", "-q", "main")
	run(t, work, "git", "commit", "--allow-empty", "-q", "-m", "main advanced")
	run(t, work, "git", "push", "-q", "origin", "main")
	return bare
}

func run(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...) //nolint:gosec // test helper
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s: %v: %s", name, strings.Join(args, " "), err, out)
	}
	return strings.TrimRight(string(out), "\n")
}

func cfg(t *testing.T, dir string) {
	t.Helper()
	run(t, dir, "git", "config", "user.email", "test@invalid")
	run(t, dir, "git", "config", "user.name", "test")
}

func newTestWorkspace(t *testing.T) (*Workspace, string) {
	t.Helper()
	bare := localRemote(t)
	w, err := NewWorkspace(t.TempDir(), Remote{
		URL:               bare, // local-path remote for hermetic tests
		TokenEnv:          "GITLAB_MCP_TOKEN",
		AllowFileProtocol: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	return w, bare
}

func bareHead(t *testing.T, bare, branch string) string {
	t.Helper()
	return run(t, bare, "git", "rev-parse", "refs/heads/"+branch)
}

// TestFetchBindsExactHeads: fetch returns the exact source/target heads.
func TestFetchBindsExactHeads(t *testing.T) {
	w, bare := newTestWorkspace(t)
	res, err := w.Fetch(context.Background(), "feature", "main")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if res.SourceHead != bareHead(t, bare, "feature") {
		t.Fatal("source head not bound exactly")
	}
	if res.Target != "main" || res.TargetHead != bareHead(t, bare, "main") {
		t.Fatalf("target binding wrong: %+v", res)
	}
}

// TestMissingRemoteSourceExplainsPushFirst: the remote-only handoff message.
func TestMissingRemoteSourceExplainsPushFirst(t *testing.T) {
	w, _ := newTestWorkspace(t)
	_, err := w.Fetch(context.Background(), "never-pushed", "main")
	if err == nil || !strings.Contains(err.Error(), "push the branch with your own Git tooling first") {
		t.Fatalf("missing source must explain the handoff: %v", err)
	}
}

// TestCleanRebaseAndLeasePush: rebase onto the advanced target succeeds and
// the lease-guarded push publishes the rebased commits.
func TestCleanRebaseAndLeasePush(t *testing.T) {
	w, bare := newTestWorkspace(t)
	ctx := context.Background()

	res, err := w.Fetch(ctx, "feature", "main")
	if err != nil {
		t.Fatal(err)
	}
	head, err := w.Rebase(ctx, "feature", "main")
	if err != nil {
		t.Fatalf("Rebase: %v", err)
	}
	if head == res.SourceHead {
		t.Fatal("rebased head must differ from source head")
	}
	// The rebased branch must contain both target and source commits.
	log := run(t, w.Root, "git", "log", "--format=%s", "gitlab-mcp-rebase-work")
	for _, want := range []string{"main advanced", "feature one", "feature two"} {
		if !strings.Contains(log, want) {
			t.Fatalf("rebased history missing %q: %s", want, log)
		}
	}

	approvedSource := res.SourceHead
	if err := w.PushLease(ctx, "feature", approvedSource, "gitlab-mcp-rebase-work"); err != nil {
		t.Fatalf("PushLease: %v", err)
	}
	if bareHead(t, bare, "feature") != head {
		t.Fatal("remote feature branch does not carry the rebased head")
	}
}

// TestRebaseConflictAbortsAndLeavesRemoteUnchanged.
func TestRebaseConflictAbortsAndLeavesRemoteUnchanged(t *testing.T) {
	w, bare := newTestWorkspace(t)
	ctx := context.Background()

	// Create a conflicting change on a second branch pushed to the remote.
	seed := filepath.Join(t.TempDir(), "conflict")
	run(t, "", "git", "clone", "-q", bare, seed)
	cfg(t, seed)
	run(t, seed, "git", "checkout", "-q", "-b", "conflicter", "origin/main")
	if err := os.WriteFile(filepath.Join(seed, "file.txt"), []byte("conflict\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, seed, "git", "add", "-A")
	run(t, seed, "git", "commit", "-q", "-m", "conflicting change")
	run(t, seed, "git", "push", "-q", "origin", "conflicter")

	// A source branch touching the same path.
	run(t, seed, "git", "checkout", "-q", "-b", "conflictee", "origin/feature")
	if err := os.WriteFile(filepath.Join(seed, "file.txt"), []byte("other change\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, seed, "git", "add", "-A")
	run(t, seed, "git", "commit", "-q", "-m", "competing change")
	run(t, seed, "git", "push", "-q", "origin", "conflictee")

	if _, err := w.Fetch(ctx, "conflictee", "conflicter"); err != nil {
		t.Fatal(err)
	}
	_, err := w.Rebase(ctx, "conflictee", "conflicter")
	if err == nil || !strings.Contains(err.Error(), ErrConflict.Error()) {
		t.Fatalf("conflict must surface as ErrConflict: %v", err)
	}
	// Remote branches unchanged.
	if got := bareHead(t, bare, "conflictee"); !strings.Contains(run(t, bare, "git", "log", "--format=%s", "conflictee"), "competing change") {
		t.Fatalf("remote conflictee altered: %s", got)
	}
}

// TestLeaseFailsOnCompetingUpdate: the remote source branch moves after the
// head was approved; the push must fail and leave the remote unchanged.
func TestLeaseFailsOnCompetingUpdate(t *testing.T) {
	w, bare := newTestWorkspace(t)
	ctx := context.Background()

	res, err := w.Fetch(ctx, "feature", "main")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Rebase(ctx, "feature", "main"); err != nil {
		t.Fatal(err)
	}

	// Competing update: the remote feature branch advances beyond the
	// approved head (someone else pushed).
	seed := filepath.Join(t.TempDir(), "compete")
	run(t, "", "git", "clone", "-q", bare, seed)
	cfg(t, seed)
	run(t, seed, "git", "checkout", "-q", "-b", "feature", "origin/feature")
	run(t, seed, "git", "commit", "--allow-empty", "-q", "-m", "competing push")
	run(t, seed, "git", "push", "-q", "origin", "feature")

	approved := res.SourceHead
	err = w.PushLease(ctx, "feature", approved, "gitlab-mcp-rebase-work")
	if err == nil || !strings.Contains(err.Error(), "lease failed") {
		t.Fatalf("competing update must fail the lease: %v", err)
	}
	// The competing commit must be what the remote still carries.
	log := run(t, bare, "git", "log", "--format=%s", "feature")
	if strings.Contains(log, "feature two") && !strings.Contains(log, "competing push") {
		t.Fatalf("remote feature branch changed unexpectedly: %s", log)
	}
	if !strings.Contains(log, "competing push") {
		t.Fatalf("remote lost the competing commit: %s", log)
	}
}

// TestProtectedBranchDenial: pushing to a branch the remote refuses (simulated
// with a pre-receive hook, standing in for GitLab's protected-branch denial)
// surfaces as a denial with the remote unchanged.
func TestProtectedBranchDenial(t *testing.T) {
	w, bare := newTestWorkspace(t)
	ctx := context.Background()

	// Install a pre-receive hook that refuses main (a stand-in for GitLab
	// protected-branch enforcement).
	hooks := filepath.Join(bare, "hooks")
	if err := os.WriteFile(filepath.Join(hooks, "pre-receive"), []byte(
		"#!/bin/sh\nwhile read -r _old _new ref; do case \"$ref\" in refs/heads/main) echo 'protected branch' >&2; exit 1;; esac; done\nexit 0\n",
	), 0o755); err != nil {
		t.Fatal(err)
	}

	res, err := w.Fetch(ctx, "feature", "main")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Rebase(ctx, "feature", "main"); err != nil {
		t.Fatal(err)
	}
	// Publishing to the target branch leases against the approved target head.
	err = w.PushLease(ctx, "main", res.TargetHead, "gitlab-mcp-rebase-work")
	if err == nil || !strings.Contains(err.Error(), "GitLab denied the push") {
		t.Fatalf("protected-branch denial must surface: %v", err)
	}
}

// TestInvalidRefsRejected: fixed argument shapes — invalid ref names never
// reach git.
func TestInvalidRefsRejected(t *testing.T) {
	w, _ := newTestWorkspace(t)
	for _, bad := range []string{"", "bad name", "..", "-rf", "head@{x}"} {
		if _, err := w.Fetch(context.Background(), bad, "main"); err == nil {
			t.Fatalf("invalid source ref %q accepted", bad)
		}
		if err := ValidateRef(bad); bad != "" && err == nil {
			t.Fatalf("ValidateRef accepted %q", bad)
		}
	}
}

// TestHooksNeverRun pins the untrusted-content invariant: every git
// invocation disables hooks (fetched repository content must never execute).
func TestHooksNeverRun(t *testing.T) {
	w, _ := newTestWorkspace(t)
	opts := w.gitOpts()
	found := false
	for i, o := range opts {
		if o == "-c" && i+1 < len(opts) && opts[i+1] == "core.hooksPath=" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("core.hooksPath must be forced empty for every git invocation: %v", opts)
	}
}
