package gitlab

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
)

// Types mirror the GitLab REST responses this server consumes. Untrusted
// string fields are size-bounded at the tool layer, not here.

// Branch is a repository branch.
type Branch struct {
	Name      string     `json:"name"`
	Commit    *CommitRef `json:"commit"`
	Merged    bool       `json:"merged"`
	Protected bool       `json:"protected"`
	WebURL    string     `json:"web_url"`
}

// CommitRef is a short commit reference.
type CommitRef struct {
	ID        string   `json:"id"`
	ShortID   string   `json:"short_id"`
	Title     string   `json:"title"`
	CreatedAt string   `json:"created_at"`
	ParentIDs []string `json:"parent_ids"`
	WebURL    string   `json:"web_url"`
}

// Compare is the diff between two refs.
type Compare struct {
	Commit         *CommitRef  `json:"commit"`
	Commits        []CommitRef `json:"commits"`
	Diffs          []Diff      `json:"diffs"`
	CompareTimeout bool        `json:"compare_timeout"`
}

// Diff is one file diff.
type Diff struct {
	OldPath     string `json:"old_path"`
	NewPath     string `json:"new_path"`
	AMode       string `json:"a_mode"`
	BMode       string `json:"b_mode"`
	NewFile     bool   `json:"new_file"`
	RenamedFile bool   `json:"renamed_file"`
	DeletedFile bool   `json:"deleted_file"`
	Diff        string `json:"diff"`
}

// MergeRequest is the MR detail view.
type MergeRequest struct {
	ID              int       `json:"id"`
	IID             int       `json:"iid"`
	Title           string    `json:"title"`
	Description     string    `json:"description"`
	State           string    `json:"state"`
	SourceProjectID int       `json:"source_project_id"`
	TargetProjectID int       `json:"target_project_id"`
	SourceBranch    string    `json:"source_branch"`
	TargetBranch    string    `json:"target_branch"`
	DiffRefs        *DiffRefs `json:"diff_refs"`
	WebURL          string    `json:"web_url"`
	Draft           bool      `json:"draft"`
	MergeStatus     string    `json:"merge_status"`
}

// DiffRefs pins the exact base/head/start under review.
type DiffRefs struct {
	BaseSha  string `json:"base_sha"`
	HeadSha  string `json:"head_sha"`
	StartSha string `json:"start_sha"`
}

// MRVersion is one diff version of an MR.
type MRVersion struct {
	ID             int    `json:"id"`
	HeadCommitSha  string `json:"head_commit_sha"`
	BaseCommitSha  string `json:"base_commit_sha"`
	StartCommitSha string `json:"start_commit_sha"`
	CreatedAt      string `json:"created_at"`
}

// Discussion is an MR discussion thread with its notes.
type Discussion struct {
	ID             string `json:"id"`
	IndividualNote bool   `json:"individual_note"`
	Notes          []Note `json:"notes"`
}

// Note is one comment inside a discussion.
type Note struct {
	ID         int       `json:"id"`
	Body       string    `json:"body"`
	Author     User      `json:"author"`
	System     bool      `json:"system"`
	Resolvable bool      `json:"resolvable"`
	Resolved   bool      `json:"resolved"`
	ResolvedBy *User     `json:"resolved_by"`
	Position   *Position `json:"position"`
	CreatedAt  string    `json:"created_at"`
}

// User is a GitLab user reference.
type User struct {
	ID       int    `json:"id"`
	Username string `json:"username"`
	Name     string `json:"name"`
}

// Position anchors a note to a diff version and file/line side.
type Position struct {
	BaseSha      string `json:"base_sha"`
	StartSha     string `json:"start_sha"`
	HeadSha      string `json:"head_sha"`
	PositionType string `json:"position_type"`
	NewPath      string `json:"new_path,omitempty"`
	OldPath      string `json:"old_path,omitempty"`
	NewLine      *int   `json:"new_line,omitempty"`
	OldLine      *int   `json:"old_line,omitempty"`
}

// RepoFile is a repository file's content (base64 in GitLab; decoded here).
type RepoFile struct {
	FileName     string `json:"file_name"`
	FilePath     string `json:"file_path"`
	Size         int    `json:"size"`
	Encoding     string `json:"encoding"`
	Content      string `json:"content"`
	ContentSHA   string `json:"content_sha256"`
	Ref          string `json:"ref"`
	LastCommitID string `json:"last_commit_id"`
}

// Project is the project view used for role and visibility checks.
type Project struct {
	ID                int    `json:"id"`
	PathWithNamespace string `json:"path_with_namespace"`
	DefaultBranch     string `json:"default_branch"`
	Visibility        string `json:"visibility"`
	EmptyRepo         bool   `json:"empty_repo"`
}

// Permissions carries the current identity's access level on a project.
type ProjectPermissions struct {
	ProjectAccess *Access `json:"project_access"`
	GroupAccess   *Access `json:"group_access"`
}

// Access is a GitLab access level (10 Guest … 50 Owner).
type Access struct {
	AccessLevel *int `json:"access_level"`
}

// PATSelf is the token introspection payload (GLM-07).
type PATSelf struct {
	ID         int      `json:"id"`
	Name       string   `json:"name"`
	Revoked    bool     `json:"revoked"`
	ExpiresAt  string   `json:"expires_at"`
	Scopes     []string `json:"scopes"`
	UserID     int      `json:"user_id"`
	LastUsedAt string   `json:"last_used_at"`
}

// personalAccessTokensSelf is the introspection endpoint used by GLM-07.
func (c *Client) PersonalAccessTokenSelf(ctx context.Context) (*PATSelf, error) {
	var out PATSelf
	if _, err := c.do(ctx, http.MethodGet, "/personal_access_tokens/self", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Project fetches a project by numeric id or URL-encoded path.
func (c *Client) Project(ctx context.Context, idOrPath string) (*Project, *ProjectPermissions, error) {
	var out struct {
		Project
		Permissions ProjectPermissions `json:"permissions"`
	}
	if _, err := c.do(ctx, http.MethodGet, "/projects/"+url.PathEscape(idOrPath), nil, &out); err != nil {
		return nil, nil, err
	}
	p := out.Project
	return &p, &out.Permissions, nil
}

// Branch returns one branch by name.
func (c *Client) Branch(ctx context.Context, project, name string) (*Branch, error) {
	var out Branch
	path := fmt.Sprintf("/projects/%s/repository/branches/%s", url.PathEscape(project), url.PathEscape(name))
	if _, err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Compare resolves a comparison between two refs in one project.
func (c *Client) Compare(ctx context.Context, project, from, to string) (*Compare, error) {
	var out Compare
	q := url.Values{}
	q.Set("from", from)
	q.Set("to", to)
	q.Set("unidiff", "true")
	path := "/projects/" + url.PathEscape(project) + "/repository/compare"
	if _, err := c.do(ctx, http.MethodGet, path, q, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// MergeRequest returns one MR by iid.
func (c *Client) MergeRequest(ctx context.Context, project string, iid int) (*MergeRequest, error) {
	var out MergeRequest
	path := fmt.Sprintf("/projects/%s/merge_requests/%d", url.PathEscape(project), iid)
	if _, err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// MRVersions lists the diff versions of an MR, newest first.
func (c *Client) MRVersions(ctx context.Context, project string, iid int) ([]MRVersion, bool, error) {
	var out []MRVersion
	path := fmt.Sprintf("/projects/%s/merge_requests/%d/versions", url.PathEscape(project), iid)
	truncated, err := c.getPaged(ctx, http.MethodGet, path, nil, &out)
	return out, truncated, err
}

// MRDiscussions lists MR discussions with their notes.
func (c *Client) MRDiscussions(ctx context.Context, project string, iid int) ([]Discussion, bool, error) {
	var out []Discussion
	path := fmt.Sprintf("/projects/%s/merge_requests/%d/discussions", url.PathEscape(project), iid)
	truncated, err := c.getPaged(ctx, http.MethodGet, path, nil, &out)
	return out, truncated, err
}

// RepoFile reads one file at a ref. GitLab returns base64 content; it is
// decoded before returning so callers see raw bytes plus metadata.
func (c *Client) RepoFile(ctx context.Context, project, ref, filePath string) (*RepoFile, error) {
	var out RepoFile
	path := "/projects/" + url.PathEscape(project) +
		"/repository/files/" + url.PathEscape(filePath)
	q := url.Values{}
	q.Set("ref", ref)
	if _, err := c.do(ctx, http.MethodGet, path, q, &out); err != nil {
		return nil, err
	}
	if out.Encoding == "base64" {
		raw, err := base64.StdEncoding.DecodeString(out.Content)
		if err != nil {
			return nil, fmt.Errorf("gitlab client: decode file content: %w", err)
		}
		out.Content = string(raw)
		out.Encoding = "plain"
	}
	return &out, nil
}

// ListBranches returns the project's branches, bounded by the client's
// pagination limits.
func (c *Client) ListBranches(ctx context.Context, project string) ([]Branch, bool, error) {
	var out []Branch
	truncated, err := c.getPaged(ctx, http.MethodGet, branchesPath(project), nil, &out)
	return out, truncated, err
}

// CheckBranchRead verifies that GitLab authorizes the branch list with a
// single bounded request.
func (c *Client) CheckBranchRead(ctx context.Context, project string) error {
	var branches []Branch
	resp, err := c.do(ctx, http.MethodGet, branchesPath(project), url.Values{"per_page": {"1"}}, &branches)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK || branches == nil {
		return fmt.Errorf("gitlab client: expected a branch list for project %q", project)
	}
	return nil
}

func branchesPath(project string) string {
	return "/projects/" + url.PathEscape(project) + "/repository/branches"
}

// MRVersionDetail is one diff version including its file diffs.
type MRVersionDetail struct {
	MRVersion
	Diffs []Diff `json:"diffs"`
}

// MRVersionDiff returns one MR diff version with its file diffs.
func (c *Client) MRVersionDiff(ctx context.Context, project string, iid, versionID int) (*MRVersionDetail, error) {
	var out MRVersionDetail
	path := fmt.Sprintf("/projects/%s/merge_requests/%d/versions/%d",
		url.PathEscape(project), iid, versionID)
	if _, err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateMRInput is the payload for MR creation.
type CreateMRInput struct {
	SourceBranch       string `json:"source_branch"`
	TargetBranch       string `json:"target_branch"`
	Title              string `json:"title"`
	Description        string `json:"description"`
	RemoveSourceBranch bool   `json:"remove_source_branch,omitempty"`
}

// CreateMR creates a merge request.
func (c *Client) CreateMR(ctx context.Context, project string, in CreateMRInput) (*MergeRequest, error) {
	var out MergeRequest
	body, err := json.Marshal(in)
	if err != nil {
		return nil, fmt.Errorf("gitlab client: encode create MR: %w", err)
	}
	path := "/projects/" + url.PathEscape(project) + "/merge_requests"
	if _, err := c.doJSON(ctx, http.MethodPost, path, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// UpdateMR edits MR title and/or description (nil leaves the field as is).
func (c *Client) UpdateMR(ctx context.Context, project string, iid int, title, description *string) (*MergeRequest, error) {
	var out MergeRequest
	payload := map[string]any{}
	if title != nil {
		payload["title"] = *title
	}
	if description != nil {
		payload["description"] = *description
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/projects/%s/merge_requests/%d", url.PathEscape(project), iid)
	if _, err := c.doJSON(ctx, http.MethodPut, path, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DiscussionPosition anchors a note to the reviewed diff version.
type DiscussionPosition struct {
	PositionType string `json:"position_type"`
	BaseSha      string `json:"base_sha"`
	StartSha     string `json:"start_sha"`
	HeadSha      string `json:"head_sha"`
	NewPath      string `json:"new_path"`
	OldPath      string `json:"old_path,omitempty"`
	NewLine      *int   `json:"new_line,omitempty"`
	OldLine      *int   `json:"old_line,omitempty"`
}

// CreateDiscussion opens an MR discussion, optionally anchored to a diff
// version and file/line side.
func (c *Client) CreateDiscussion(ctx context.Context, project string, iid int, body string, pos *DiscussionPosition) (*Discussion, error) {
	var out Discussion
	payload := map[string]any{"body": body}
	if pos != nil {
		payload["position"] = pos
	}
	enc, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/projects/%s/merge_requests/%d/discussions", url.PathEscape(project), iid)
	if _, err := c.doJSON(ctx, http.MethodPost, path, enc, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// AddDiscussionNote replies to an existing discussion.
func (c *Client) AddDiscussionNote(ctx context.Context, project string, iid int, discussionID, body string) (*Note, error) {
	var out Note
	enc, err := json.Marshal(map[string]any{"body": body})
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/projects/%s/merge_requests/%d/discussions/%s/notes",
		url.PathEscape(project), iid, url.PathEscape(discussionID))
	if _, err := c.doJSON(ctx, http.MethodPost, path, enc, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Discussion fetches one discussion by id.
func (c *Client) Discussion(ctx context.Context, project string, iid int, discussionID string) (*Discussion, error) {
	var out Discussion
	path := fmt.Sprintf("/projects/%s/merge_requests/%d/discussions/%s",
		url.PathEscape(project), iid, url.PathEscape(discussionID))
	if _, err := c.do(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ResolvedState reports the resolution of the discussion's resolvable note
// (false when the thread has none).
func (d *Discussion) ResolvedState() bool {
	for _, n := range d.Notes {
		if n.Resolvable {
			return n.Resolved
		}
	}
	return false
}

// ResolveDiscussion sets or clears the resolved flag on a discussion.
func (c *Client) ResolveDiscussion(ctx context.Context, project string, iid int, discussionID string, resolve bool) (*Discussion, error) {
	var out Discussion
	enc, err := json.Marshal(map[string]any{"resolved": resolve})
	if err != nil {
		return nil, err
	}
	path := fmt.Sprintf("/projects/%s/merge_requests/%d/discussions/%s",
		url.PathEscape(project), iid, url.PathEscape(discussionID))
	if _, err := c.doJSON(ctx, http.MethodPut, path, enc, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
