package gitwork

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// MaxPublishPatch bounds a handoff to the local publishing profile.
const MaxPublishPatch = 1 << 20

var objectID = regexp.MustCompile("^[0-9a-f]{40}$")

// LocalPublisher prepares and publishes a new branch in a session-owned bare
// repository. The remote is pinned by the operator, and patches never check
// out files, run hooks, or read from a host repository.
type LocalPublisher struct {
	root, remote, token, name, email string
	caCertificate                    string
	mu                               sync.Mutex
}

func NewLocalPublisher(ctx context.Context, root, remote, token, name, email, caCertificate string) (*LocalPublisher, error) {
	parsed, err := url.Parse(remote)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
		return nil, errors.New("local publishing requires a pinned HTTPS Git remote")
	}
	if name == "" || email == "" || strings.ContainsAny(name+email, "\r\n<>\x00") {
		return nil, errors.New("local publishing requires an operator-configured author name and email")
	}
	p := &LocalPublisher{root: root, remote: remote, token: token, name: name, email: email, caCertificate: caCertificate}
	if _, err := p.git(ctx, "", "", false, "init", "--bare", "--quiet", "."); err != nil {
		return nil, err
	}
	for _, kv := range [][2]string{
		{"remote.origin.url", remote},
		{"remote.origin.promisor", "true"},
		{"remote.origin.partialclonefilter", "blob:none"},
	} {
		if _, err := p.git(ctx, "", "", false, "config", "--local", kv[0], kv[1]); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// Prepare fetches the current target and applies the submitted patch to its
// index. No remote ref is written. The exact commit is retained for approval.
func (p *LocalPublisher) Prepare(ctx context.Context, target, patch, message string) (base, head string, err error) {
	if err := ValidateRef(target); err != nil {
		return "", "", err
	}
	if patch == "" || len(patch) > MaxPublishPatch || strings.ContainsRune(patch, 0) {
		return "", "", errors.New("expected a nonempty Git patch of at most 1 MiB")
	}
	if strings.TrimSpace(message) == "" || len(message) > 4096 || strings.ContainsRune(message, 0) {
		return "", "", errors.New("expected a commit message of at most 4096 bytes")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_, err = p.git(ctx, "", "", true, "fetch", "--quiet", "--no-tags", "--no-recurse-submodules",
		"--depth=1", "--filter=blob:none", "origin", "refs/heads/"+target)
	if err != nil {
		return "", "", err
	}
	base, err = p.git(ctx, "", "", false, "rev-parse", "--verify", "FETCH_HEAD^{commit}")
	if err != nil {
		return "", "", err
	}
	index := filepath.Join(p.root, "publish-index")
	if _, err := p.git(ctx, index, "", false, "read-tree", base); err != nil {
		return "", "", err
	}
	if _, err := p.git(ctx, index, patch, true, "apply", "--cached", "--whitespace=error-all", "-"); err != nil {
		return "", "", fmt.Errorf("patch does not apply to %s at %s: %w", target, base, err)
	}
	tree, err := p.git(ctx, index, "", true, "write-tree")
	if err != nil {
		return "", "", err
	}
	baseTree, err := p.git(ctx, "", "", false, "rev-parse", "--verify", base+"^{tree}")
	if err != nil {
		return "", "", err
	}
	if tree == baseTree {
		return "", "", errors.New("patch produces no changes")
	}
	head, err = p.git(ctx, "", message, false, "commit-tree", tree, "-p", base, "-F", "-")
	return base, head, err
}

// PushNew uses a lease that requires the destination to be absent. The dry
// run authenticates to GitLab's receive-pack without updating the repository.
func (p *LocalPublisher) PushNew(ctx context.Context, branch, head string, dryRun bool) error {
	if err := ValidateRef(branch); err != nil {
		return err
	}
	if !objectID.MatchString(head) {
		return errors.New("invalid prepared commit ID")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if _, err := p.git(ctx, "", "", false, "cat-file", "-e", head+"^{commit}"); err != nil {
		return errors.New("prepared commit is unavailable in this session")
	}
	ref := "refs/heads/" + branch
	args := []string{"push", "--no-progress", "--porcelain", "--force-with-lease=" + ref + ":"}
	if dryRun {
		args = append(args, "--dry-run")
	}
	out, err := p.git(ctx, "", "", true, append(args, "origin", head+":"+ref)...)
	if err != nil {
		return err
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "*\t"+head+":"+ref+"\t") {
			return nil
		}
	}
	return errors.New("GitLab did not report creation of a new branch")
}

func (p *LocalPublisher) git(ctx context.Context, index, input string, authenticated bool, args ...string) (string, error) {
	opts := []string{"-c", "core.hooksPath=/dev/null", "-c", "credential.helper=",
		"-c", "http.sslVerify=true", "-c", "http.followRedirects=false",
		"-c", "protocol.allow=never", "-c", "protocol.https.allow=always",
		"-c", "core.fsmonitor=false"}
	if p.caCertificate != "" {
		opts = append(opts, "-c", "http.sslCAInfo="+p.caCertificate)
	}
	var auth *os.File
	if authenticated {
		var err error
		auth, err = gitAuthFile(p.remote, p.token)
		if err != nil {
			return "", err
		}
		defer auth.Close()
		opts = append(opts, "-c", "include.path=/proc/self/fd/3")
	}
	cmd := exec.CommandContext(ctx, "git", append(opts, args...)...)
	configurePublishCommand(cmd)
	cmd.WaitDelay = 2 * time.Second
	cmd.Dir = p.root
	cmd.Stdin = strings.NewReader(input)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + p.root, "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=" + p.name, "GIT_AUTHOR_EMAIL=" + p.email,
		"GIT_COMMITTER_NAME=" + p.name, "GIT_COMMITTER_EMAIL=" + p.email}
	if index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+index)
	}
	if auth != nil {
		cmd.ExtraFiles = []*os.File{auth}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		if authenticated {
			// Git output can contain an echoed HTTP header or remote content.
			if strings.Contains(string(out), "stale info") {
				return "", errors.New("destination branch already exists or changed")
			}
			return "", fmt.Errorf("git %s failed against GitLab: %w", args[0], err)
		}
		return "", fmt.Errorf("git %s failed: %w", args[0], err)
	}
	return strings.TrimSpace(string(out)), nil
}
