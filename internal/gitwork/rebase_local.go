package gitwork

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// PrepareRebase fetches exactly the two named branches and replays the linear
// source history in the bare repository. It returns the one commit that can be
// published after approval. The caller supplies the two heads read from GitLab.
func (p *LocalPublisher) PrepareRebase(ctx context.Context, source, target, sourceHead, targetHead string) (string, error) {
	const sourceRef = "refs/heads/gitlab-mcp-rebase-source"
	const targetRef = "refs/heads/gitlab-mcp-rebase-target"
	for _, branch := range []string{source, target} {
		if err := ValidateRef(branch); err != nil {
			return "", err
		}
	}
	if source == target || !objectID.MatchString(sourceHead) || !objectID.MatchString(targetHead) {
		return "", errors.New("rebase requires distinct branches with exact GitLab commit IDs")
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	shallow, err := p.git(ctx, "", "", false, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return "", err
	}
	fetch := []string{"fetch", "--quiet", "--atomic", "--no-write-fetch-head", "--no-tags", "--no-recurse-submodules", "--filter=blob:none"}
	// Patch preparation uses a depth-one fetch. Rebase needs the actual merge
	// base, so remove any shallow boundaries before examining the history.
	if shallow == "true" {
		fetch = append(fetch, "--unshallow")
	}
	fetch = append(fetch, "origin", "+refs/heads/"+source+":"+sourceRef, "+refs/heads/"+target+":"+targetRef)
	if _, err := p.git(ctx, "", "", true, fetch...); err != nil {
		return "", fmt.Errorf("fetch source and target for rebase: %w", err)
	}
	fetchedHeads, err := p.git(ctx, "", "", false, "rev-parse", sourceRef, targetRef)
	if err != nil {
		return "", err
	}
	if fetchedHeads != sourceHead+"\n"+targetHead {
		return "", errors.New("source or target moved while fetching; stage a fresh rebase")
	}
	base, err := p.git(ctx, "", "", false, "merge-base", "--all", sourceHead, targetHead)
	if err != nil || !objectID.MatchString(base) {
		return "", errors.New("could not establish one common ancestor for the two branches")
	}
	if base == targetHead {
		return "", errors.New("source branch already contains the target head")
	}
	if base == sourceHead {
		return "", errors.New("source has no commits to rebase onto the target")
	}
	commits := targetHead + ".." + sourceRef
	merge, err := p.git(ctx, "", "", false, "rev-list", "--max-count=1", "--merges", commits)
	if err != nil {
		return "", err
	}
	if merge != "" {
		return "", errors.New("source-only history contains a merge commit; local publishing requires a linear feature branch")
	}
	result, err := p.git(ctx, "", "", true, "replay", "--onto="+targetHead, commits)
	if err != nil {
		// Git replay reports a conflict with status 1, even when it emits
		// no diagnostic. Other failures keep the redacted Git error.
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return "", ErrConflict
		}
		return "", fmt.Errorf("prepare rebase: %w", err)
	}
	// Git prints the ref transaction. Accept exactly one update to the
	// temporary source ref, with the fetched source head as its old value.
	fields := strings.Fields(result)
	if len(fields) != 4 || fields[0] != "update" || fields[1] != sourceRef ||
		!objectID.MatchString(fields[2]) || fields[3] != sourceHead {
		return "", errors.New("Git did not report exactly one rebased source head")
	}
	if _, err := p.git(ctx, "", "", false, "merge-base", "--is-ancestor", targetHead, fields[2]); err != nil {
		return "", errors.New("the prepared rebase does not contain the fetched target head")
	}
	return fields[2], nil
}
