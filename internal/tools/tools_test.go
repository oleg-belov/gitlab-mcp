package tools

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oleg-belov/gitlab-mcp/internal/capabilities"
	"github.com/oleg-belov/gitlab-mcp/internal/config"
	"github.com/oleg-belov/gitlab-mcp/internal/gitlab"
)

const testToken = "glpat-tools-test"

// fakeGitLab fakes the endpoints the read tools touch.
type fakeGitLab struct {
	t          *testing.T
	introOK    bool
	branches   map[string]fakeBranch
	compare    map[string]fakeCompare // "from..to"
	mrs        map[int]fakeMR
	versions   map[int][]fakeVersion
	versDetail map[int]fakeVersionDetail
	discs      []fakeDiscussion
	files      map[string]fakeFile // "ref:path"
	projects   map[string]int      // path → access level
	apiCalls   atomic.Int64        // authenticated GitLab API requests served
}

// calls reports how many authenticated GitLab API requests the fake has
// served, so denial paths can prove they never reached GitLab.
func (f *fakeGitLab) calls() int64 { return f.apiCalls.Load() }

type fakeBranch struct {
	name      string
	merged    bool
	protected bool
	head      string
}

type fakeCompare struct {
	commits []string
	diffs   []gitlab.Diff
	head    string
}

type fakeMR struct {
	iid         int
	title       string
	description string
	source      string
	target      string
	base        string
	head        string
	state       string
}

type fakeVersion struct {
	id    int
	head  string
	base  string
	diffs []gitlab.Diff
}

type fakeVersionDetail struct {
	fakeVersion
}

type fakeDiscussion struct {
	id         string
	resolvable bool
	resolved   bool
	body       string
	newPath    string
	newLine    int
}

type fakeFile struct {
	content  string // base64
	sha      string
	commitID string
}

func (f *fakeGitLab) handler() http.Handler {
	mux := http.NewServeMux()

	auth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+testToken {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			f.apiCalls.Add(1)
			next(w, r)
		}
	}

	mux.HandleFunc("/api/v4/personal_access_tokens/self", auth(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": 1, "name": "gitlab-mcp", "revoked": false,
			"expires_at": "", "scopes": []string{"api"},
		})
	}))

	mux.HandleFunc("/api/v4/projects/", auth(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case strings.HasSuffix(p, "/repository/branches") && r.Method == http.MethodGet:
			proj := decode(p, "/api/v4/projects/", "/repository/branches")
			var names []map[string]any
			for _, b := range f.branches {
				names = append(names, map[string]any{
					"name": b.name, "merged": b.merged, "protected": b.protected,
					"commit": map[string]any{"id": b.head, "short_id": b.head[:7], "title": "commit " + b.head[:7]},
				})
			}
			_ = proj
			_ = json.NewEncoder(w).Encode(names)
		case strings.Contains(p, "/repository/branches/"):
			name := p[strings.LastIndex(p, "/")+1:]
			name = r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			b, ok := f.branches[name]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "404 Branch Not Found"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"name": b.name, "merged": b.merged, "protected": b.protected,
				"commit": map[string]any{"id": b.head, "short_id": b.head[:7], "title": "commit " + b.head[:7]},
			})
		case strings.Contains(p, "/repository/compare"):
			q := r.URL.Query()
			key := q.Get("from") + ".." + q.Get("to")
			c, ok := f.compare[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "404 Compare Not Found"})
				return
			}
			commits := []map[string]any{}
			for _, cID := range c.commits {
				commits = append(commits, map[string]any{"id": cID, "short_id": cID[:7], "title": "c " + cID[:7]})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"commit":  map[string]any{"id": c.head, "short_id": c.head[:7], "title": "c " + c.head[:7]},
				"commits": commits, "diffs": c.diffs,
			})
		case strings.Contains(p, "/merge_requests/") && strings.HasSuffix(p, "/discussions"):
			var out []map[string]any
			for _, d := range f.discs {
				note := map[string]any{
					"id": 1, "body": d.body, "author": map[string]any{"username": "reviewer", "id": 5},
					"resolvable": d.resolvable, "resolved": d.resolved,
				}
				if d.resolved {
					note["resolved_by"] = map[string]any{"username": "maintainer", "id": 6}
				}
				if d.newPath != "" {
					line := d.newLine
					note["position"] = map[string]any{
						"position_type": "text", "new_path": d.newPath, "old_path": d.newPath,
						"new_line": line, "head_sha": "headsha", "base_sha": "basesha",
					}
				}
				out = append(out, map[string]any{"id": d.id, "notes": []any{note}})
			}
			_ = json.NewEncoder(w).Encode(out)
		case strings.Contains(p, "/merge_requests/") && strings.HasSuffix(p, "/versions") && len(f.versions) > 0 && isListVersions(p):
			mr := mrIID(p, "/versions")
			var out []map[string]any
			for _, v := range f.versions[mr] {
				out = append(out, map[string]any{
					"id": v.id, "head_commit_sha": v.head, "base_commit_sha": v.base,
					"start_commit_sha": v.head,
				})
			}
			_ = json.NewEncoder(w).Encode(out)
		case strings.Contains(p, "/merge_requests/") && strings.Contains(p, "/versions/"):
			mr := mrIID(p, "/versions/")
			vid := atoi(p[strings.LastIndex(p, "/")+1:])
			for _, v := range f.versions[mr] {
				if v.id == vid {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"id": v.id, "head_commit_sha": v.head, "base_commit_sha": v.base,
						"start_commit_sha": v.head, "diffs": v.diffs,
					})
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "404 Version Not Found"})
		case strings.Contains(p, "/merge_requests/"):
			mr := mrIID(p, "")
			m, ok := f.mrs[mr]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "404 Merge Request Not Found"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"iid": m.iid, "title": m.title, "description": m.description, "state": m.state,
				"source_branch": m.source, "target_branch": m.target,
				"diff_refs": map[string]any{"base_sha": m.base, "head_sha": m.head, "start_sha": m.base},
				"web_url":   "https://gitlab.example.internal/platform/sandbox/-/merge_requests/" + itoa(m.iid),
			})
		case strings.Contains(p, "/repository/files/"):
			// path after /repository/files/ before ?ref=
			fp := decode(p[strings.Index(p, "/repository/files/")+len("/repository/files/"):], "", "")
			ref := r.URL.Query().Get("ref")
			file, ok := f.files[ref+":"+fp]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "404 File Not Found"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"file_name": "template.md", "file_path": fp, "size": len(file.content),
				"encoding": "base64", "content": file.content,
				"content_sha256": file.sha, "ref": ref, "last_commit_id": file.commitID,
			})
		default:
			// project lookup: /api/v4/projects/<id>
			proj := decode(p, "/api/v4/projects/", "")
			level, ok := f.projects[proj]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"message": "404 Project Not Found"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": 7, "path_with_namespace": proj, "default_branch": "main",
				"permissions": map[string]any{"project_access": map[string]any{"access_level": level}},
			})
		}
	}))

	return mux
}

func decode(path, prefix, suffix string) string {
	p := strings.TrimPrefix(path, prefix)
	p = strings.TrimSuffix(p, suffix)
	// Go server already decoded %2F; re-encode nothing here.
	return p
}

func mrIID(path, suffix string) int {
	seg := path[strings.Index(path, "/merge_requests/")+len("/merge_requests/"):]
	seg = strings.TrimSuffix(seg, suffix)
	if i := strings.Index(seg, "/"); i >= 0 {
		seg = seg[:i]
	}
	return atoi(seg)
}

func isListVersions(p string) bool {
	return strings.HasSuffix(p, "/versions")
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return n
		}
		n = n*10 + int(r-'0')
	}
	return n
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// harness wires a fake GitLab + policy into a real MCP server and client.
type harness struct {
	srv    *httptest.Server
	client *mcp.ClientSession
	deps   Deps
}

func newHarness(t *testing.T, fake *fakeGitLab, handler http.Handler, policy string) *harness {
	t.Helper()
	fake.t = t
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)

	ca := pemOf(srv)
	gl, err := gitlab.New(gitlab.Options{Origin: srv.URL, CACert: ca, Token: testToken, MaxPages: 2, PerPage: 5})
	if err != nil {
		t.Fatalf("gitlab.New: %v", err)
	}
	eff, err := config.Parse([]byte(policy))
	if err != nil {
		t.Fatalf("config.Parse: %v", err)
	}
	gate := capabilities.NewGate(eff, gl)
	deps := Deps{Effective: eff, GitLab: gl, Gate: gate}

	server := mcp.NewServer(&mcp.Implementation{Name: "gitlab-mcp-test", Version: "test"}, nil)
	Register(server, deps)

	st, ct := mcp.NewInMemoryTransports()
	go func() { _ = server.Run(context.Background(), st) }()

	mc := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := mc.Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return &harness{srv: srv, client: session, deps: deps}
}

const toolsPolicy = `
schemaVersion: 2
profile: stdio
connection:
  gitlabUrl: https://gitlab.example.internal
  tokenEnv: GITLAB_MCP_TOKEN
policy:
  defaults:
    operations: [read]
  projects:
    platform/sandbox:
      targets:
        allowed: [main, release/18.5]
        releaseTarget: release/18.5
    platform/notemplate: {}
workflow:
  projects:
    platform/sandbox:
      mrTemplate: .gitlab/merge_request_templates/Default.md
      mrTemplateRef: main
`

func newDefaultHarness(t *testing.T) *harness {
	f := &fakeGitLab{
		projects: map[string]int{"platform/sandbox": 30, "platform/notemplate": 30},
		branches: map[string]fakeBranch{
			"main":         {name: "main", head: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
			"release/18.5": {name: "release/18.5", protected: true, head: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},
		},
		compare: map[string]fakeCompare{
			"feature..main": {commits: []string{"cccccccccccccccccccccccccccccccccccccccc"}, head: "cccccccccccccccccccccccccccccccccccccccc",
				diffs: []gitlab.Diff{{OldPath: "a.go", NewPath: "a.go", Diff: "@@ -1 +1 @@\n-old\n+new\n"}}},
			"fix..release/18.5": {commits: []string{"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"}, head: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee",
				diffs: []gitlab.Diff{{OldPath: "fix.go", NewPath: "fix.go", Diff: "@@ -1 +1 @@\n-bug\n+fixed\n"}}},
		},
		mrs: map[int]fakeMR{
			1: {iid: 1, title: "Add feature", description: "Explain the change and the test evidence.", source: "feature", target: "main",
				base: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", head: "cccccccccccccccccccccccccccccccccccccccc", state: "opened"},
			2: {iid: 2, title: "Long description", description: strings.Repeat("a", maxTextBytes+1)},
		},
		versions: map[int][]fakeVersion{
			1: {
				{id: 101, head: "cccccccccccccccccccccccccccccccccccccccc", base: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
					diffs: []gitlab.Diff{{OldPath: "a.go", NewPath: "a.go", Diff: "@@ -1 +1 @@\n-old\n+new\n"}}},
				{id: 100, head: "dddddddddddddddddddddddddddddddddddddddd", base: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
					diffs: []gitlab.Diff{{OldPath: "a.go", NewPath: "a.go", Diff: "@@ -1 +1 @@\n-old\n+older\n"}}},
			},
		},
		discs: []fakeDiscussion{
			{id: "d1", body: "Please fix naming", resolvable: true},
			{id: "d2", body: strings.Repeat("a", maxTextBytes+1), resolvable: true, resolved: true},
			{id: "d3", body: "Inline note", newPath: "a.go", newLine: 3},
		},
		files: map[string]fakeFile{
			"main:.gitlab/merge_request_templates/Default.md": {
				content: "IyBEZXNjcmlwdGlvbgpEZWZhdWx0IHRlbXBsYXRl", // base64 of "# Description\nDefault template"
				sha:     "abc123", commitID: "deadbeef",
			},
		},
	}
	return newHarness(t, f, f.handler(), toolsPolicy)
}

func call(t *testing.T, h *harness, name string, args map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	res, err := h.client.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      name,
		Arguments: json.RawMessage(raw),
	})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if res.IsError {
		t.Fatalf("%s returned tool error: %s", name, string(res.Content[0].(*mcp.TextContent).Text))
	}
	var out map[string]any
	if res.StructuredContent == nil {
		t.Fatalf("%s: no structured content", name)
	}
	buf, _ := json.Marshal(res.StructuredContent)
	if err := json.Unmarshal(buf, &out); err != nil {
		t.Fatalf("%s: structured content not object: %v", name, err)
	}
	return out
}

func callErr(t *testing.T, h *harness, name string, args map[string]any) string {
	t.Helper()
	raw, _ := json.Marshal(args)
	res, err := h.client.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      name,
		Arguments: json.RawMessage(raw),
	})
	if err != nil {
		return err.Error()
	}
	if !res.IsError {
		t.Fatalf("%s: expected tool error, got success", name)
	}
	if len(res.Content) == 0 {
		return ""
	}
	tc, _ := res.Content[0].(*mcp.TextContent)
	if tc == nil {
		return ""
	}
	return tc.Text
}

func pemOf(srv *httptest.Server) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
}
