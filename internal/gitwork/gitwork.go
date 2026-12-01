// Package gitwork implements bounded native-Git operations in the managed
// workspace (GLM-12): fetch already-pushed branches, rebase the source onto
// its policy-resolved target, and publish with a lease against the approved
// source head.
//
// Safety properties:
//   - the workspace is the only writable location; nothing else is touched
//   - fixed argument shapes: refs are validated with `git check-ref-format`,
//     the remote URL is fixed at construction, refspecs are derived from
//     validated refs only
//   - credentials travel exclusively through a credential helper reading the
//     token from an environment variable; tokens never appear in arguments,
//     URLs or logs
//   - repository content is untrusted: hooks are disabled for all operations
package gitwork

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Remote describes the fixed GitLab HTTPS remote.
type Remote struct {
	// URL is the operator-configured https origin for Git operations,
	// e.g. https://gitlab.example.internal.
	URL string
	// TokenEnv names the environment variable carrying the token read by the
	// credential helper. The variable must be set in the server process.
	TokenEnv string
	// AllowFileProtocol enables local-path remotes. Tests only: production
	// remotes are https and the file protocol stays blocked.
	AllowFileProtocol bool
}

// Workspace is the managed scratch workspace for git operations.
type Workspace struct {
	Root   string
	remote Remote
}

// NewWorkspace initializes (or reuses) the workspace at root.
func NewWorkspace(root string, remote Remote) (*Workspace, error) {
	if root == "" {
		return nil, errors.New("gitwork: empty workspace root")
	}
	if remote.URL == "" {
		return nil, errors.New("gitwork: empty remote URL")
	}
	if !remote.AllowFileProtocol && !strings.HasPrefix(remote.URL, "https://") {
		return nil, fmt.Errorf("gitwork: remote URL must be https (got %q)", remote.URL)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, fmt.Errorf("gitwork: workspace: %w", err)
	}
	w := &Workspace{Root: root, remote: remote}
	if err := w.gitE(context.Background(), "init", "-q", "."); err != nil {
		return nil, fmt.Errorf("gitwork: init: %w", err)
	}
	if err := w.writeCredentialHelper(); err != nil {
		return nil, err
	}
	// Pin the remote once: origin never changes for the process lifetime.
	if err := w.ensureRemote(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *Workspace) ensureRemote() error {
	out, err := w.git(context.Background(), "remote")
	if err != nil {
		return err
	}
	if strings.Contains(out, "origin") {
		return nil
	}
	return w.gitE(context.Background(),
		"remote", "add", "origin", w.remote.URL)
}

// writeCredentialHelper installs the helper script that reads the token from
// the configured environment variable at git-invocation time.
func (w *Workspace) writeCredentialHelper() error {
	script := "#!/bin/sh\necho \"username=oauth2\"\necho \"password=$" + w.remote.TokenEnv + "\"\n"
	path := filepath.Join(w.Root, ".credential-helper")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		return fmt.Errorf("gitwork: credential helper: %w", err)
	}
	return nil
}

// gitOpts assembles the fixed per-invocation config: hooks disabled
// (untrusted repository content never executes), credential helper, and — for
// tests — the file protocol allowance.
func (w *Workspace) gitOpts() []string {
	opts := []string{
		"-c", "core.hooksPath=", // hooks come from untrusted fetched content: never run them
		"-c", "user.name=gitlab-mcp",
		"-c", "user.email=gitlab-mcp@invalid",
		"-c", "credential.helper=" + filepath.Join(w.Root, ".credential-helper"),
	}
	if w.remote.AllowFileProtocol {
		opts = append(opts, "-c", "protocol.file.allow=always")
	}
	return opts
}

func (w *Workspace) git(ctx context.Context, args ...string) (string, error) {
	return w.gitIn(ctx, w.Root, args...)
}

func (w *Workspace) gitE(ctx context.Context, args ...string) error {
	_, err := w.git(ctx, args...)
	return err
}

func (w *Workspace) gitIn(ctx context.Context, dir string, args ...string) (string, error) {
	full := append(append([]string{}, w.gitOpts()...), args...)
	cmd := exec.CommandContext(ctx, "git", full...) //nolint:gosec // fixed binary, validated args
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("git %s: %w: %s",
			strings.Join(args, " "), err, clipOut(out))
	}
	return strings.TrimRight(string(out), "\n"), nil
}

func clipOut(b []byte) string {
	s := strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, string(b))
	if len(s) > 512 {
		return s[:512] + "…"
	}
	return s
}

// ValidateRef checks a ref name with Git's own rules (fixed argument shape).
func ValidateRef(name string) error {
	if name == "" {
		return errors.New("gitwork: empty ref name")
	}
	if err := exec.Command("git", "check-ref-format", "--branch", name).Run(); err != nil {
		return fmt.Errorf("gitwork: invalid branch name %q", name)
	}
	return nil
}

// FetchResult reports the fetched heads.
type FetchResult struct {
	SourceHead string
	Target     string
	TargetHead string
}

// Fetch retrieves the source branch and its resolved target from the fixed
// remote into the workspace. Missing remote sources are reported with the
// operator action (push first) per the remote-only handoff contract.
func (w *Workspace) Fetch(ctx context.Context, source, target string) (*FetchResult, error) {
	for _, ref := range []string{source, target} {
		if err := ValidateRef(ref); err != nil {
			return nil, err
		}
	}
	fetchRefs := []string{
		"+refs/heads/" + source + ":refs/remotes/origin/" + source,
		"+refs/heads/" + target + ":refs/remotes/origin/" + target,
	}
	if err := w.gitE(ctx, append([]string{"fetch", "--no-tags", "origin"}, fetchRefs...)...); err != nil {
		if strings.Contains(err.Error(), "couldn't find remote ref") {
			return nil, fmt.Errorf(
				"remote branch not found on %s: push the branch with your own Git tooling first (remote-only handoff), then retry: %w",
				w.remote.URL, err)
		}
		return nil, err
	}
	sourceHead, err := w.git(ctx, "rev-parse", "refs/remotes/origin/"+source)
	if err != nil {
		return nil, err
	}
	targetHead, err := w.git(ctx, "rev-parse", "refs/remotes/origin/"+target)
	if err != nil {
		return nil, err
	}
	return &FetchResult{SourceHead: sourceHead, Target: target, TargetHead: targetHead}, nil
}

// Rebase rebases the fetched source onto the fetched target in the workspace.
// On conflict the rebase is aborted and ErrConflict is returned with the git
// output; the remote and the workspace branch stay untouched.
var ErrConflict = errors.New("gitwork: rebase conflict")

func (w *Workspace) Rebase(ctx context.Context, source, target string) (string, error) {
	for _, ref := range []string{source, target} {
		if err := ValidateRef(ref); err != nil {
			return "", err
		}
	}
	work := "gitlab-mcp-rebase-work"
	if err := w.gitE(ctx, "checkout", "-q", "-B", work, "refs/remotes/origin/"+source); err != nil {
		return "", err
	}
	out, err := w.git(ctx, "rebase", "refs/remotes/origin/"+target)
	if err != nil {
		// Abort unconditionally: leave nothing half-applied.
		_, _ = w.git(ctx, "rebase", "--abort")
		_, _ = w.git(ctx, "checkout", "-q", "--detach", "refs/remotes/origin/"+source)
		if strings.Contains(out, "Resolve all conflicts manually") ||
			strings.Contains(out, "could not apply") {
			return "", fmt.Errorf("%w: surface conflicts to the operator: %s", ErrConflict, clipOut([]byte(out)))
		}
		return "", err
	}
	head, err := w.git(ctx, "rev-parse", work)
	if err != nil {
		return "", err
	}
	return head, nil
}

// PushLease publishes the rebased work branch to the remote branch, guarded
// by a lease on the branch's approved expected head: when publishing back to
// the feature branch the caller passes the approved source head, when
// publishing a stabilized target the approved target head. If the remote
// branch moved since approval, the push fails and the remote stays unchanged.
// Protected-branch denials come from GitLab itself and surface as push
// failures.
func (w *Workspace) PushLease(ctx context.Context, branch, expectedRemoteHead, workBranch string) error {
	if err := ValidateRef(branch); err != nil {
		return err
	}
	if err := ValidateRef(workBranch); err != nil {
		return err
	}
	refspec := workBranch + ":refs/heads/" + branch
	lease := "refs/heads/" + branch + ":" + expectedRemoteHead
	err := w.gitE(ctx, "push", "--force-with-lease="+lease, "origin", refspec)
	if err != nil {
		switch {
		case strings.Contains(err.Error(), "stale info"):
			return fmt.Errorf("gitwork: lease failed: %s moved since approval (competing update); re-stage the rebase: %w", branch, err)
		case strings.Contains(err.Error(), "protected branch hook declined"),
			strings.Contains(err.Error(), "pre-receive hook declined"):
			return fmt.Errorf("gitwork: GitLab denied the push (protected branch or role): %w", err)
		default:
			return fmt.Errorf("gitwork: push denied: %w", err)
		}
	}
	return nil
}
