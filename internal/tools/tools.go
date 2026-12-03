// Package tools registers the review-read MCP tools and template resources
// on the server (GLM-08).
//
// Every tool is read-only and re-checked through the capability gate at
// execution. Comparisons resolve against the same configured target used by
// MR creation and rebase. Output is bounded: large diffs and long text are
// truncated and reported. All GitLab-derived content is untrusted data.
package tools

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oleg-belov/gitlab-mcp/internal/approval"
	"github.com/oleg-belov/gitlab-mcp/internal/capabilities"
	"github.com/oleg-belov/gitlab-mcp/internal/config"
	"github.com/oleg-belov/gitlab-mcp/internal/gitlab"
	"github.com/oleg-belov/gitlab-mcp/internal/gitwork"
)

// Output bounds (untrusted-data discipline).
const (
	maxDiffBytes     = 256 << 10 // per diff result
	maxFileDiffBytes = 64 << 10  // per file inside a diff
	maxTextBytes     = 8 << 10   // MR bodies, note bodies, branch names in results
	maxTemplateBytes = 64 << 10
)

// Deps carries the resolved collaborators.
type Deps struct {
	Effective      *config.Effective
	GitLab         *gitlab.Client
	Gate           *capabilities.Gate
	Ledger         *approval.Store    // nil keeps the server read-only (no write tools registered)
	Git            *gitwork.Workspace // nil disables rebase tools (qualified launch profile only)
	LocalPublish   bool               // local publishing uses its narrowly scoped write tools
	ClientApproval bool               // the operator opted into approval via the trusted local MCP client
	localSessionID string             // unique fallback for the local one-connection stdio server
}

// Register adds all review-read tools and the MR template resource template.
func Register(s *mcp.Server, deps Deps) {
	registerRead[branchInput](s, deps, "get_branch",
		"Read one branch of an allowlisted project: name, protection, and head commit.", branchHandler)
	registerRead[listBranchesInput](s, deps, "list_branches",
		"List branches of an allowlisted project (bounded; truncation reported).", listBranchesHandler)
	registerRead[compareInput](s, deps, "compare",
		"Compare two refs of a project. The target defaults to the policy-resolved work target (same as MR creation and rebase); an explicit target must be policy-permitted.", compareHandler)
	registerRead[mrInput](s, deps, "get_merge_request",
		"Start a GitLab merge request review here. For an MR URL, pass its project path and numeric IID. Returns description, state, source/target and diff refs.", mrHandler)
	registerRead[mrInput](s, deps, "list_mr_versions",
		"List the diff versions of a merge request, newest first.", mrVersionsHandler)
	registerRead[mrDiffInput](s, deps, "get_mr_diff",
		"Read a merge request diff with exact base/head SHAs. Pass the URL's diff_id as version_id when supplied; defaults to the newest version. Reports truncation.", mrDiffHandler)
	registerRead[mrInput](s, deps, "list_mr_discussions",
		"Read open and resolved merge request discussions, including inline anchors. Use both to understand earlier decisions and avoid duplicate review findings.", discussionsHandler)
	registerRead[branchInput](s, deps, "get_mr_template",
		"Read the operator-selected MR template for a project with revision provenance (ref, last commit, content digest).", templateHandler)
	registerRead[branchInput](s, deps, "get_capabilities",
		"Show which actions are available for a project and why (policy, identity evidence, token scope, GitLab role).", capabilitiesHandler)

	s.AddResourceTemplate(
		&mcp.ResourceTemplate{
			Name:        "mr-template",
			Description: "The operator-selected MR template for a project. URI: gitlab://templates/{project}/mr",
			MIMEType:    "text/plain",
			URITemplate: "gitlab://templates/{project}/mr",
		},
		func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			project, err := uriProject(req.Params.URI)
			if err != nil {
				return nil, err
			}
			if err := deps.Gate.Authorize(ctx, project, config.OpRead); err != nil {
				return nil, err
			}
			content, _, _, err := loadTemplate(ctx, deps, project)
			if err != nil {
				return nil, err
			}
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
				URI:      req.Params.URI,
				MIMEType: "text/plain",
				Text:     content,
			}}}, nil
		},
	)
}

// ---- argument types (jsonschema-inferred) ----

type branchInput struct {
	Project string `json:"project" jsonschema:"GitLab project path, e.g. group/project"`
	Branch  string `json:"branch,omitempty" jsonschema:"Branch name; required by get_branch and the template ref lookup"`
}

type listBranchesInput struct {
	Project string `json:"project" jsonschema:"GitLab project path"`
}

type compareInput struct {
	Project string `json:"project" jsonschema:"GitLab project path"`
	From    string `json:"from" jsonschema:"Source ref under review"`
	To      string `json:"to,omitempty" jsonschema:"Target ref; defaults to the policy-resolved work target and must be policy-permitted"`
}

type mrInput struct {
	Project string `json:"project" jsonschema:"GitLab project path"`
	MRIID   int    `json:"mr_iid" jsonschema:"Merge request IID"`
}

type mrDiffInput struct {
	Project   string `json:"project" jsonschema:"GitLab project path"`
	MRIID     int    `json:"mr_iid" jsonschema:"Merge request IID"`
	VersionID int    `json:"version_id,omitempty" jsonschema:"Diff version id; defaults to the newest version"`
}

// registerRead adds one read tool: capability-gated at execution, JSON
// structured output, errors surfaced as tool errors.
func registerRead[In any, Out any](s *mcp.Server, deps Deps, name, desc string, h func(ctx context.Context, deps Deps, args In) (Out, error)) {
	mcp.AddTool(s, &mcp.Tool{
		Name: name, Description: desc,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	},
		func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
			var zero Out
			out, err := h(ctx, deps, in)
			if err != nil {
				return nil, zero, err
			}
			return nil, out, nil
		})
}

// ---- handlers ----

func branchHandler(ctx context.Context, deps Deps, in branchInput) (*branchOut, error) {
	if err := deps.Gate.Authorize(ctx, in.Project, config.OpRead); err != nil {
		return nil, err
	}
	b, err := deps.GitLab.Branch(ctx, in.Project, in.Branch)
	if err != nil {
		return nil, userErr("branch", in.Project, err)
	}
	return &branchOut{
		Project:   in.Project,
		Name:      clip(b.Name, maxTextBytes),
		Merged:    b.Merged,
		Protected: b.Protected,
		Head:      commitOut(b.Commit),
	}, nil
}

type branchOut struct {
	Project   string      `json:"project"`
	Name      string      `json:"name"`
	Merged    bool        `json:"merged"`
	Protected bool        `json:"protected"`
	Head      *commitHead `json:"head,omitempty"`
}

type commitHead struct {
	ID        string   `json:"id"`
	ShortID   string   `json:"short_id"`
	Title     string   `json:"title"`
	ParentIDs []string `json:"parent_ids,omitempty"`
	CreatedAt string   `json:"created_at,omitempty"`
	WebURL    string   `json:"web_url,omitempty"`
}

func commitOut(c *gitlab.CommitRef) *commitHead {
	if c == nil {
		return nil
	}
	return &commitHead{
		ID: c.ID, ShortID: c.ShortID,
		Title: clip(c.Title, maxTextBytes), ParentIDs: c.ParentIDs,
		CreatedAt: c.CreatedAt, WebURL: c.WebURL,
	}
}

func listBranchesHandler(ctx context.Context, deps Deps, in listBranchesInput) (*listBranchesOut, error) {
	if err := deps.Gate.Authorize(ctx, in.Project, config.OpRead); err != nil {
		return nil, err
	}
	branches, truncated, err := deps.GitLab.ListBranches(ctx, in.Project)
	if err != nil {
		return nil, userErr("branches", in.Project, err)
	}
	out := &listBranchesOut{Project: in.Project, Truncated: truncated}
	for _, b := range branches {
		out.Names = append(out.Names, clip(b.Name, maxTextBytes))
	}
	return out, nil
}

type listBranchesOut struct {
	Project   string   `json:"project"`
	Names     []string `json:"names"`
	Truncated bool     `json:"truncated,omitempty"`
}

func compareHandler(ctx context.Context, deps Deps, in compareInput) (*compareOut, error) {
	if err := deps.Gate.Authorize(ctx, in.Project, config.OpRead); err != nil {
		return nil, err
	}
	target, err := deps.Effective.ResolveTarget(in.Project, in.To)
	if err != nil {
		return nil, err
	}
	cmp, err := deps.GitLab.Compare(ctx, in.Project, in.From, target)
	if err != nil {
		return nil, userErr("compare", in.Project, err)
	}
	out := &compareOut{
		Project:        in.Project,
		From:           in.From,
		To:             target,
		ResolvedTarget: true,
	}
	if cmp.Commit != nil {
		out.Head = commitOut(cmp.Commit)
	}
	for _, c := range cmp.Commits {
		out.Commits = append(out.Commits, *commitOut(&c))
	}
	budget := maxDiffBytes
	for _, d := range cmp.Diffs {
		if budget <= 0 {
			out.Truncated = true
			break
		}
		fd := fileDiffOut{
			OldPath: clip(d.OldPath, maxTextBytes), NewPath: clip(d.NewPath, maxTextBytes),
			NewFile: d.NewFile, RenamedFile: d.RenamedFile, DeletedFile: d.DeletedFile,
		}
		text := d.Diff
		if len(text) > maxFileDiffBytes || len(text) > budget {
			text = text[:minInt(maxFileDiffBytes, budget)]
			fd.Truncated = true
			out.Truncated = true
		}
		fd.Diff = text
		budget -= len(text)
		out.Diffs = append(out.Diffs, fd)
	}
	return out, nil
}

type compareOut struct {
	Project        string        `json:"project"`
	From           string        `json:"from"`
	To             string        `json:"to"`
	ResolvedTarget bool          `json:"resolved_target"`
	Head           *commitHead   `json:"head,omitempty"`
	Commits        []commitHead  `json:"commits,omitempty"`
	Diffs          []fileDiffOut `json:"diffs,omitempty"`
	Truncated      bool          `json:"truncated,omitempty"`
}

type fileDiffOut struct {
	OldPath     string `json:"old_path"`
	NewPath     string `json:"new_path"`
	NewFile     bool   `json:"new_file,omitempty"`
	RenamedFile bool   `json:"renamed_file,omitempty"`
	DeletedFile bool   `json:"deleted_file,omitempty"`
	Diff        string `json:"diff"`
	Truncated   bool   `json:"truncated,omitempty"`
}

func mrHandler(ctx context.Context, deps Deps, in mrInput) (*mrOut, error) {
	if err := deps.Gate.Authorize(ctx, in.Project, config.OpRead); err != nil {
		return nil, err
	}
	mr, err := deps.GitLab.MergeRequest(ctx, in.Project, in.MRIID)
	if err != nil {
		return nil, userErr("merge request", in.Project, err)
	}
	out := &mrOut{
		Project: in.Project, IID: mr.IID,
		Title:                clip(mr.Title, maxTextBytes),
		Description:          clip(mr.Description, maxTextBytes),
		DescriptionTruncated: len(mr.Description) > maxTextBytes,
		State:                mr.State,
		SourceBranch:         clip(mr.SourceBranch, maxTextBytes),
		TargetBranch:         clip(mr.TargetBranch, maxTextBytes),
		WebURL:               mr.WebURL,
	}
	if mr.DiffRefs != nil {
		out.BaseSha = mr.DiffRefs.BaseSha
		out.HeadSha = mr.DiffRefs.HeadSha
		out.StartSha = mr.DiffRefs.StartSha
	}
	return out, nil
}

type mrOut struct {
	Project              string `json:"project"`
	IID                  int    `json:"mr_iid"`
	Title                string `json:"title"`
	Description          string `json:"description"`
	DescriptionTruncated bool   `json:"description_truncated,omitempty"`
	State                string `json:"state"`
	SourceBranch         string `json:"source_branch"`
	TargetBranch         string `json:"target_branch"`
	BaseSha              string `json:"base_sha,omitempty"`
	HeadSha              string `json:"head_sha,omitempty"`
	StartSha             string `json:"start_sha,omitempty"`
	WebURL               string `json:"web_url,omitempty"`
}

func mrVersionsHandler(ctx context.Context, deps Deps, in mrInput) (*mrVersionsOut, error) {
	if err := deps.Gate.Authorize(ctx, in.Project, config.OpRead); err != nil {
		return nil, err
	}
	versions, truncated, err := deps.GitLab.MRVersions(ctx, in.Project, in.MRIID)
	if err != nil {
		return nil, userErr("MR versions", in.Project, err)
	}
	out := &mrVersionsOut{Project: in.Project, MRIID: in.MRIID, Truncated: truncated}
	for _, v := range versions {
		out.Versions = append(out.Versions, mrVersionOut{
			ID: v.ID, HeadSha: v.HeadCommitSha, BaseSha: v.BaseCommitSha,
			StartSha: v.StartCommitSha, CreatedAt: v.CreatedAt,
		})
	}
	return out, nil
}

type mrVersionsOut struct {
	Project   string         `json:"project"`
	MRIID     int            `json:"mr_iid"`
	Versions  []mrVersionOut `json:"versions,omitempty"`
	Truncated bool           `json:"truncated,omitempty"`
}

type mrVersionOut struct {
	ID        int    `json:"id"`
	HeadSha   string `json:"head_sha"`
	BaseSha   string `json:"base_sha"`
	StartSha  string `json:"start_sha"`
	CreatedAt string `json:"created_at,omitempty"`
}

func mrDiffHandler(ctx context.Context, deps Deps, in mrDiffInput) (*mrDiffOut, error) {
	if err := deps.Gate.Authorize(ctx, in.Project, config.OpRead); err != nil {
		return nil, err
	}
	versionID := in.VersionID
	if versionID == 0 {
		versions, _, err := deps.GitLab.MRVersions(ctx, in.Project, in.MRIID)
		if err != nil {
			return nil, userErr("MR versions", in.Project, err)
		}
		if len(versions) == 0 {
			return nil, fmt.Errorf("merge request %s!%d has no diff versions", in.Project, in.MRIID)
		}
		versionID = versions[0].ID
	}
	v, err := deps.GitLab.MRVersionDiff(ctx, in.Project, in.MRIID, versionID)
	if err != nil {
		return nil, userErr("MR diff", in.Project, err)
	}
	out := &mrDiffOut{
		Project: in.Project, MRIID: in.MRIID, VersionID: v.ID,
		HeadSha: v.HeadCommitSha, BaseSha: v.BaseCommitSha, StartSha: v.StartCommitSha,
	}
	budget := maxDiffBytes
	for _, d := range v.Diffs {
		if budget <= 0 {
			out.Truncated = true
			break
		}
		fd := fileDiffOut{
			OldPath: clip(d.OldPath, maxTextBytes), NewPath: clip(d.NewPath, maxTextBytes),
			NewFile: d.NewFile, RenamedFile: d.RenamedFile, DeletedFile: d.DeletedFile,
		}
		text := d.Diff
		if len(text) > maxFileDiffBytes || len(text) > budget {
			text = text[:minInt(maxFileDiffBytes, budget)]
			fd.Truncated = true
			out.Truncated = true
		}
		fd.Diff = text
		budget -= len(text)
		out.Diffs = append(out.Diffs, fd)
	}
	return out, nil
}

type mrDiffOut struct {
	Project   string        `json:"project"`
	MRIID     int           `json:"mr_iid"`
	VersionID int           `json:"version_id"`
	HeadSha   string        `json:"head_sha"`
	BaseSha   string        `json:"base_sha"`
	StartSha  string        `json:"start_sha"`
	Diffs     []fileDiffOut `json:"diffs,omitempty"`
	Truncated bool          `json:"truncated,omitempty"`
}

func discussionsHandler(ctx context.Context, deps Deps, in mrInput) (*discussionsOut, error) {
	if err := deps.Gate.Authorize(ctx, in.Project, config.OpRead); err != nil {
		return nil, err
	}
	discs, truncated, err := deps.GitLab.MRDiscussions(ctx, in.Project, in.MRIID)
	if err != nil {
		return nil, userErr("MR discussions", in.Project, err)
	}
	out := &discussionsOut{Project: in.Project, MRIID: in.MRIID, Truncated: truncated}
	for _, d := range discs {
		dd := discussionOut{ID: clip(d.ID, 128), Individual: d.IndividualNote}
		for _, n := range d.Notes {
			nn := noteOut{
				ID: n.ID, Body: clip(n.Body, maxTextBytes), System: n.System,
				BodyTruncated: len(n.Body) > maxTextBytes,
				Resolvable:    n.Resolvable, Resolved: n.Resolved,
				Author: clip(n.Author.Username, 128),
			}
			if n.ResolvedBy != nil {
				nn.ResolvedBy = clip(n.ResolvedBy.Username, 128)
			}
			if n.Position != nil {
				nn.Position = &positionOut{
					NewPath: clip(n.Position.NewPath, maxTextBytes),
					OldPath: clip(n.Position.OldPath, maxTextBytes),
					NewLine: n.Position.NewLine, OldLine: n.Position.OldLine,
					HeadSha: n.Position.HeadSha, BaseSha: n.Position.BaseSha,
				}
			}
			dd.Notes = append(dd.Notes, nn)
		}
		out.Discussions = append(out.Discussions, dd)
	}
	return out, nil
}

type discussionsOut struct {
	Project     string          `json:"project"`
	MRIID       int             `json:"mr_iid"`
	Discussions []discussionOut `json:"discussions,omitempty"`
	Truncated   bool            `json:"truncated,omitempty"`
}

type discussionOut struct {
	ID         string    `json:"id"`
	Individual bool      `json:"individual_note,omitempty"`
	Notes      []noteOut `json:"notes,omitempty"`
}

type noteOut struct {
	ID            int          `json:"id"`
	Body          string       `json:"body"`
	BodyTruncated bool         `json:"body_truncated,omitempty"`
	Author        string       `json:"author,omitempty"`
	System        bool         `json:"system,omitempty"`
	Resolvable    bool         `json:"resolvable,omitempty"`
	Resolved      bool         `json:"resolved,omitempty"`
	ResolvedBy    string       `json:"resolved_by,omitempty"`
	Position      *positionOut `json:"position,omitempty"`
}

type positionOut struct {
	NewPath string `json:"new_path,omitempty"`
	OldPath string `json:"old_path,omitempty"`
	NewLine *int   `json:"new_line,omitempty"`
	OldLine *int   `json:"old_line,omitempty"`
	HeadSha string `json:"head_sha,omitempty"`
	BaseSha string `json:"base_sha,omitempty"`
}

func templateHandler(ctx context.Context, deps Deps, in branchInput) (*templateOut, error) {
	if err := deps.Gate.Authorize(ctx, in.Project, config.OpRead); err != nil {
		return nil, err
	}
	content, ref, sha, err := loadTemplate(ctx, deps, in.Project)
	if err != nil {
		return nil, err
	}
	return &templateOut{
		Project: in.Project, Ref: ref, ContentSHA256: sha,
		Content: clip(content, maxTemplateBytes),
	}, nil
}

type templateOut struct {
	Project       string `json:"project"`
	Ref           string `json:"ref"`
	ContentSHA256 string `json:"content_sha256,omitempty"`
	Content       string `json:"content"`
}

// loadTemplate fetches the operator-selected MR template at its configured
// ref, returning content, ref and the content digest for provenance.
func loadTemplate(ctx context.Context, deps Deps, project string) (string, string, string, error) {
	rules := deps.Effective.ProjectRules(project)
	if rules == nil {
		return "", "", "", fmt.Errorf("project %q is not in the organization allowlist", project)
	}
	if rules.MRTemplate == "" {
		return "", "", "", fmt.Errorf("project %q has no MR template configured in organization policy", project)
	}
	ref := rules.MRTemplateRef
	if ref == "" {
		// Fall back to the project's default branch at execution time.
		p, _, err := deps.GitLab.Project(ctx, project)
		if err != nil {
			return "", "", "", userErr("project lookup", project, err)
		}
		ref = p.DefaultBranch
	}
	f, err := deps.GitLab.RepoFile(ctx, project, ref, rules.MRTemplate)
	if err != nil {
		return "", "", "", fmt.Errorf("MR template %q not readable at ref %q in %s: %w",
			rules.MRTemplate, ref, project, err)
	}
	return f.Content, ref, f.ContentSHA, nil
}

func capabilitiesHandler(ctx context.Context, deps Deps, in branchInput) (*capabilities.Report, error) {
	// Visibility of capabilities is itself a read: gate the project, then
	// report per action.
	if err := deps.Gate.Authorize(ctx, in.Project, config.OpRead); err != nil {
		return nil, err
	}
	report, err := deps.Gate.Describe(ctx, in.Project)
	if err != nil {
		return nil, err
	}
	for i := range report.Actions {
		action := &report.Actions[i]
		if deps.LocalPublish {
			op := config.Operation(action.Action)
			rules := deps.Effective.ProjectRules(in.Project)
			if op != config.OpRead && rules.Operations[op] {
				action.Allowed = true
				action.Reason = "configured for local publishing; operator approval and GitLab authorization required"
				if op == config.OpComment {
					action.Reason = "new discussions and replies require operator approval and GitLab authorization"
				}
				continue
			}
		}
		if action.Action != string(config.OpRead) && deps.Ledger == nil {
			action.Allowed = false
			action.Reason = "this launch profile serves read tools only"
			continue
		}
		if action.Action == string(config.OpWriteBranch) && deps.Git == nil {
			action.Allowed = false
			action.Reason = "no managed git workspace in this launch profile; rebase publication is unavailable"
		}
	}
	return report, nil
}

// ---- helpers ----

// userErr converts transport/API failures into actionable, redacted errors.
func userErr(what, project string, err error) error {
	var api *gitlab.APIError
	switch {
	case errors.As(err, &api) && api.NotFound():
		return fmt.Errorf("%s not found in project %q (missing or stale ref)", what, project)
	case errors.As(err, &api) && (api.Unauthorized() || api.Forbidden()):
		return fmt.Errorf("%s is not readable for the configured identity in project %q (GitLab said %d)", what, project, api.Status)
	default:
		return fmt.Errorf("%s lookup failed for project %q: %v", what, project, err)
	}
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// uriProject extracts {project} from the resource URI.
func uriProject(uri string) (string, error) {
	const prefix = "gitlab://templates/"
	const suffix = "/mr"
	if !strings.HasPrefix(uri, prefix) || !strings.HasSuffix(uri, suffix) {
		return "", fmt.Errorf("unexpected resource URI %q", uri)
	}
	project, err := url.PathUnescape(strings.TrimSuffix(strings.TrimPrefix(uri, prefix), suffix))
	if err != nil || project == "" {
		return "", fmt.Errorf("unexpected resource URI %q", uri)
	}
	return project, nil
}
