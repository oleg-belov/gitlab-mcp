package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oleg-belov/gitlab-mcp/internal/gitlab"
)

// TestClientDiscoversToolsAndResource: a real MCP client (the SDK's own)
// discovers the review-read tools and the template resource template.
func TestClientDiscoversToolsAndResource(t *testing.T) {
	h := newDefaultHarness(t)

	list, err := h.client.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	want := map[string]bool{
		"get_branch": false, "list_branches": false, "compare": false,
		"get_merge_request": false, "list_mr_versions": false, "get_mr_diff": false,
		"list_mr_discussions": false, "get_mr_template": false, "get_capabilities": false,
	}
	for _, tl := range list.Tools {
		if _, ok := want[tl.Name]; ok {
			if tl.Annotations == nil || !tl.Annotations.ReadOnlyHint {
				t.Errorf("read tool %q lacks a read-only annotation", tl.Name)
			}
			want[tl.Name] = true
		}
	}
	for name, found := range want {
		if !found {
			t.Fatalf("tool %q not discovered", name)
		}
	}

	lr, err := h.client.ListResources(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListResources: %v", err)
	}
	_ = lr // templates may not be listed without instantiation; template read is covered below
}

// TestCompareResolvesPolicyTarget: the compare tool resolves the default
// target from policy and echoes it; a non-permitted target is refused.
func TestCompareResolvesPolicyTarget(t *testing.T) {
	h := newDefaultHarness(t)

	out := call(t, h, "compare", map[string]any{"project": "platform/sandbox", "from": "feature"})
	if out["to"] != "main" || out["resolved_target"] != true {
		t.Fatalf("default target not resolved: %v", out)
	}
	if out["head_sha"] != nil {
		t.Fatalf("unexpected head_sha key: %v", out)
	}
	head, ok := out["head"].(map[string]any)
	if !ok || head["id"] != "cccccccccccccccccccccccccccccccccccccccc" {
		t.Fatalf("compare head missing: %v", out)
	}

	out = call(t, h, "compare", map[string]any{"project": "platform/sandbox", "from": "fix", "to": "release/18.5"})
	if out["to"] != "release/18.5" {
		t.Fatalf("permitted explicit target refused: %v", out)
	}

	msg := callErr(t, h, "compare", map[string]any{"project": "platform/sandbox", "from": "fix", "to": "release/99.9"})
	if !strings.Contains(msg, "not permitted") {
		t.Fatalf("non-permitted target not refused: %q", msg)
	}
}

// TestMergeRequestShowsExactBaseHead: the reviewer can identify the exact
// base/head under review.
func TestMergeRequestShowsExactBaseHead(t *testing.T) {
	h := newDefaultHarness(t)
	out := call(t, h, "get_merge_request", map[string]any{"project": "platform/sandbox", "mr_iid": 1})
	if out["base_sha"] != "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" ||
		out["head_sha"] != "cccccccccccccccccccccccccccccccccccccccc" ||
		out["target_branch"] != "main" {
		t.Fatalf("MR base/head not surfaced: %v", out)
	}
	if out["description"] != "Explain the change and the test evidence." || out["description_truncated"] != nil {
		t.Fatalf("unexpected MR description: %v", out)
	}
	long := call(t, h, "get_merge_request", map[string]any{"project": "platform/sandbox", "mr_iid": 2})
	description, _ := long["description"].(string)
	if len(description) != maxTextBytes || long["description_truncated"] != true {
		t.Fatalf("MR description length = %d, truncated = %v", len(description), long["description_truncated"])
	}

	msg := callErr(t, h, "get_merge_request", map[string]any{"project": "platform/sandbox", "mr_iid": 99})
	if !strings.Contains(msg, "not found") {
		t.Fatalf("stale MR should be distinguishable: %q", msg)
	}
}

// TestMRDiffVersionsAndNewestDefault: versions list + default-to-newest diff.
func TestMRDiffVersionsAndNewestDefault(t *testing.T) {
	h := newDefaultHarness(t)

	versions := call(t, h, "list_mr_versions", map[string]any{"project": "platform/sandbox", "mr_iid": 1})
	vs, _ := versions["versions"].([]any)
	if len(vs) != 2 {
		t.Fatalf("expected 2 versions: %v", versions)
	}

	diff := call(t, h, "get_mr_diff", map[string]any{"project": "platform/sandbox", "mr_iid": 1})
	if diff["version_id"] != float64(101) || diff["head_sha"] != "cccccccccccccccccccccccccccccccccccccccc" {
		t.Fatalf("newest version not defaulted: %v", diff)
	}

	diff100 := call(t, h, "get_mr_diff", map[string]any{"project": "platform/sandbox", "mr_iid": 1, "version_id": 100})
	if diff100["version_id"] != float64(100) {
		t.Fatalf("explicit version ignored: %v", diff100)
	}
}

// TestDiscussionsExposeResolutionStatus: unresolved threads and resolution
// provenance are visible.
func TestDiscussionsExposeResolutionStatus(t *testing.T) {
	h := newDefaultHarness(t)
	out := call(t, h, "list_mr_discussions", map[string]any{"project": "platform/sandbox", "mr_iid": 1})
	buf, _ := json.Marshal(out["discussions"])
	var disc []struct {
		ID    string `json:"id"`
		Notes []struct {
			Body          string `json:"body"`
			BodyTruncated bool   `json:"body_truncated"`
			Resolvable    bool   `json:"resolvable"`
			Resolved      bool   `json:"resolved"`
			ResolvedBy    string `json:"resolved_by"`
			Position      *struct {
				NewPath string `json:"new_path"`
				NewLine *int   `json:"new_line"`
			} `json:"position"`
		} `json:"notes"`
	}
	if err := json.Unmarshal(buf, &disc); err != nil {
		t.Fatalf("discussions decode: %v", err)
	}
	if len(disc) != 3 {
		t.Fatalf("expected 3 discussions: %s", buf)
	}
	if !disc[0].Notes[0].Resolvable || disc[0].Notes[0].Resolved {
		t.Fatal("d1 must be unresolved")
	}
	if !disc[1].Notes[0].Resolved || disc[1].Notes[0].ResolvedBy != "maintainer" {
		t.Fatalf("d2 resolution provenance missing: %s", buf)
	}
	if note := disc[1].Notes[0]; !note.BodyTruncated || len(note.Body) != maxTextBytes {
		t.Fatalf("d2 note body length = %d, truncated = %v", len(note.Body), note.BodyTruncated)
	}
	if disc[2].Notes[0].Position == nil || disc[2].Notes[0].Position.NewPath != "a.go" || disc[2].Notes[0].Position.NewLine == nil {
		t.Fatalf("inline anchor missing: %s", buf)
	}
}

// TestTemplateToolAndResource: the template is readable as a tool (with
// provenance) and as a resource; a project without one is distinguishable.
func TestTemplateToolAndResource(t *testing.T) {
	h := newDefaultHarness(t)

	out := call(t, h, "get_mr_template", map[string]any{"project": "platform/sandbox"})
	if out["ref"] != "main" || out["content_sha256"] != "abc123" {
		t.Fatalf("template provenance missing: %v", out)
	}
	if content, _ := out["content"].(string); !strings.Contains(content, "Default template") {
		t.Fatalf("template content wrong: %v", out)
	}

	msg := callErr(t, h, "get_mr_template", map[string]any{"project": "platform/notemplate"})
	if !strings.Contains(msg, "no MR template configured") {
		t.Fatalf("missing template should be distinguishable: %q", msg)
	}

	// Resource read path.
	res, err := h.client.ReadResource(context.Background(), &mcp.ReadResourceParams{
		URI: "gitlab://templates/platform%2Fsandbox/mr",
	})
	if err != nil {
		t.Fatalf("ReadResource: %v", err)
	}
	if len(res.Contents) != 1 || !strings.Contains(res.Contents[0].Text, "Default template") {
		t.Fatalf("resource content wrong: %+v", res)
	}
}

// TestUnreadableProjectDistinguishable: GitLab read denials surface as
// distinct tool errors, not as empty results.
func TestUnreadableProjectDistinguishable(t *testing.T) {
	f := &fakeGitLab{
		projects: map[string]int{}, // project lookup denied
		branches: map[string]fakeBranch{},
	}
	h := newHarness(t, f, f.handler(), toolsPolicy)
	msg := callErr(t, h, "get_branch", map[string]any{"project": "platform/sandbox", "branch": "main"})
	if !strings.Contains(msg, "cannot verify project access") {
		t.Fatalf("unreadable project not distinguishable: %q", msg)
	}
}

// TestTruncationReportedOnLargeDiff: oversized diffs are truncated and the
// result says so.
func TestTruncationReportedOnLargeDiff(t *testing.T) {
	big := strings.Repeat("x", 200<<10)
	f := &fakeGitLab{
		projects: map[string]int{"platform/sandbox": 30},
		branches: map[string]fakeBranch{},
		compare: map[string]fakeCompare{
			"feature..main": {head: "cccccccccccccccccccccccccccccccccccccccc", diffs: []gitlab.Diff{
				{OldPath: "big.txt", NewPath: "big.txt", Diff: big},
				{OldPath: "b.txt", NewPath: "b.txt", Diff: "second file"},
			}},
		},
	}
	h := newHarness(t, f, f.handler(), toolsPolicy)
	out := call(t, h, "compare", map[string]any{"project": "platform/sandbox", "from": "feature"})
	if out["truncated"] != true {
		t.Fatalf("truncation not reported: %v", out)
	}
	diffs, _ := out["diffs"].([]any)
	if len(diffs) != 2 { // both files fit the total budget, first is clipped
		t.Fatalf("unexpected diff count: %d", len(diffs))
	}
	first, _ := diffs[0].(map[string]any)
	if first["truncated"] != true {
		t.Fatalf("file-level truncation not reported: %v", first)
	}
	if len(first["diff"].(string)) != maxFileDiffBytes {
		t.Fatalf("file diff not clipped to %d bytes: %d", maxFileDiffBytes, len(first["diff"].(string)))
	}
	second, _ := diffs[1].(map[string]any)
	if second["truncated"] == true {
		t.Fatal("second file should not be truncated within budget")
	}
}

// TestGetCapabilitiesReport: the operator-facing "what is available and why".
func TestGetCapabilitiesReport(t *testing.T) {
	h := newDefaultHarness(t)
	out := call(t, h, "get_capabilities", map[string]any{"project": "platform/sandbox"})
	if out["project"] != "platform/sandbox" || out["defaultTarget"] != "main" {
		t.Fatalf("capabilities report incomplete: %v", out)
	}
	actions, _ := out["actions"].([]any)
	if len(actions) != 4 {
		t.Fatalf("expected 4 actions: %v", out)
	}
	msg := callErr(t, h, "get_capabilities", map[string]any{"project": "hidden/project"})
	if !strings.Contains(msg, "allowlist") {
		t.Fatalf("out-of-allowlist not refused: %q", msg)
	}
}
