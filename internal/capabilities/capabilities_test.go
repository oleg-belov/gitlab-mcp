package capabilities

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/oleg-belov/gitlab-mcp/internal/config"
	"github.com/oleg-belov/gitlab-mcp/internal/gitlab"
)

const token = "glpat-gate-test-token"

// fakeGitLab is a programmable fake for the endpoints the gate touches.
type fakeGitLab struct {
	srv      *httptest.Server
	intro    func(w http.ResponseWriter, r *http.Request) // /personal_access_tokens/self
	project  func(w http.ResponseWriter, r *http.Request) // /projects/:id
	introN   int
	introMut syncMut
}

// syncMut is a stand-in to keep the fake minimal; tests using counters are
// single-goroutine.
type syncMut struct{}

func newFake(t *testing.T, f *fakeGitLab) (*httptest.Server, *gitlab.Client) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v4/personal_access_tokens/self", func(w http.ResponseWriter, r *http.Request) {
		if f.intro != nil {
			f.introN++
			f.intro(w, r)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	mux.HandleFunc("/api/v4/projects/", func(w http.ResponseWriter, r *http.Request) {
		if f.project != nil {
			f.project(w, r)
			return
		}
		w.WriteHeader(http.StatusForbidden)
	})
	srv := httptest.NewTLSServer(mux)
	t.Cleanup(srv.Close)

	pemCA := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	c, err := gitlab.New(gitlab.Options{Origin: srv.URL, CACert: pemCA, Token: token})
	if err != nil {
		t.Fatalf("gitlab.New: %v", err)
	}
	return srv, c
}

const gatePolicy = `
schemaVersion: 2
profile: stdio
connection:
  gitlabUrl: https://gitlab.example.internal
  tokenEnv: GITLAB_MCP_TOKEN
policy:
  defaults:
    operations: [read, comment, write_branch, create_mr]
    requiredApprovals: 1
  projects:
    platform/sandbox: {}
    platform/restricted:
      operations: [read]
`

func testPolicy(t *testing.T) *config.Effective {
	t.Helper()
	e, err := config.Parse([]byte(gatePolicy))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func introOK(scopes []string, expires string, revoked bool) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": 1, "name": "gitlab-mcp", "revoked": revoked,
			"expires_at": expires, "scopes": scopes, "user_id": 42,
		})
	}
}

func projectOK(level int) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": 7, "path_with_namespace": "platform/sandbox",
			"permissions": map[string]any{
				"project_access": map[string]any{"access_level": level},
			},
		})
	}
}

// TestFullEvidenceGrantsAll covers the everything-agrees case.
func TestFullEvidenceGrantsAll(t *testing.T) {
	f := &fakeGitLab{intro: introOK([]string{"api"}, "", false), project: projectOK(levelDeveloper)}
	_, client := newFake(t, f)
	g := NewGate(testPolicy(t), client)
	ctx := context.Background()

	for _, op := range []config.Operation{config.OpRead, config.OpComment, config.OpWriteBranch, config.OpCreateMR} {
		if err := g.Authorize(ctx, "platform/sandbox", op); err != nil {
			t.Fatalf("%s should be authorized: %v", op, err)
		}
	}
}

// TestIntrospectionUnavailableKeepsReadsOnly is the acceptance core: reads
// work without introspection; writes are unavailable even by direct
// invocation.
func TestIntrospectionUnavailableKeepsReadsOnly(t *testing.T) {
	f := &fakeGitLab{
		intro: func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError) // endpoint broken/old GitLab
		},
		project: projectOK(levelDeveloper),
	}
	_, client := newFake(t, f)
	g := NewGate(testPolicy(t), client)
	ctx := context.Background()

	if err := g.Authorize(ctx, "platform/sandbox", config.OpRead); err != nil {
		t.Fatalf("read must stay available without introspection: %v", err)
	}
	for _, op := range []config.Operation{config.OpComment, config.OpWriteBranch, config.OpCreateMR} {
		err := g.Authorize(ctx, "platform/sandbox", op)
		if err == nil {
			t.Fatalf("%s must be disabled without permission evidence", op)
		}
		if !strings.Contains(err.Error(), "writes are disabled") {
			t.Fatalf("%s error should explain the writes-disabled rule: %v", op, err)
		}
	}
}

// TestRejectedCredentialDeniesEverything: 401 on introspection means GitLab
// rejected the credential outright.
func TestRejectedCredentialDeniesEverything(t *testing.T) {
	f := &fakeGitLab{
		intro: func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		},
	}
	_, client := newFake(t, f)
	g := NewGate(testPolicy(t), client)

	for _, op := range []config.Operation{config.OpRead, config.OpWriteBranch} {
		if err := g.Authorize(context.Background(), "platform/sandbox", op); err == nil {
			t.Fatalf("%s must fail when the credential is rejected", op)
		}
	}
}

// TestExpiredAndRevokedTokensFail covers the expiry/revocation denials.
func TestExpiredAndRevokedTokensFail(t *testing.T) {
	f := &fakeGitLab{
		intro:   introOK([]string{"api"}, "2020-01-01", false),
		project: projectOK(levelDeveloper),
	}
	_, client := newFake(t, f)
	g := NewGate(testPolicy(t), client)

	err := g.Authorize(context.Background(), "platform/sandbox", config.OpRead)
	if err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired token must fail with expiry reason: %v", err)
	}

	f.intro = introOK([]string{"api"}, "", true)
	g = NewGate(testPolicy(t), client)
	err = g.Authorize(context.Background(), "platform/sandbox", config.OpRead)
	if err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("revoked token must fail: %v", err)
	}
}

// TestScopeAndRoleNarrowing: read_api-only scope cannot write; a Reporter
// role cannot push branches.
func TestScopeAndRoleNarrowing(t *testing.T) {
	f := &fakeGitLab{intro: introOK([]string{"read_api"}, "", false), project: projectOK(levelDeveloper)}
	_, client := newFake(t, f)
	g := NewGate(testPolicy(t), client)
	ctx := context.Background()

	if err := g.Authorize(ctx, "platform/sandbox", config.OpRead); err != nil {
		t.Fatalf("read_api grants read: %v", err)
	}
	err := g.Authorize(ctx, "platform/sandbox", config.OpWriteBranch)
	if err == nil || !strings.Contains(err.Error(), "scope") {
		t.Fatalf("write must fail for read_api scope: %v", err)
	}

	f.intro = introOK([]string{"api"}, "", false)
	f.project = projectOK(levelReporter)
	g = NewGate(testPolicy(t), client)
	err = g.Authorize(ctx, "platform/sandbox", config.OpWriteBranch)
	if err == nil || !strings.Contains(err.Error(), "role level") {
		t.Fatalf("write must fail below Developer role: %v", err)
	}
	if err := g.Authorize(ctx, "platform/sandbox", config.OpComment); err != nil {
		t.Fatalf("Reporter may comment: %v", err)
	}
}

// TestPolicyStillNarrowing: policy denial wins over strong evidence.
func TestPolicyStillNarrowing(t *testing.T) {
	f := &fakeGitLab{intro: introOK([]string{"api"}, "", false), project: projectOK(levelMaintainer)}
	_, client := newFake(t, f)
	g := NewGate(testPolicy(t), client)

	err := g.Authorize(context.Background(), "platform/restricted", config.OpWriteBranch)
	if err == nil || !strings.Contains(err.Error(), "not permitted") {
		t.Fatalf("policy must deny: %v", err)
	}
	if err := g.Authorize(context.Background(), "hidden/project", config.OpRead); err == nil {
		t.Fatal("out-of-allowlist project must fail")
	}
}

func TestLocalReviewBranchEvidence(t *testing.T) {
	const project = "platform/sandbox"
	for _, tc := range []struct {
		name, visibility, permissions, branchBody string
		branchStatus                              int
		wantRead                                  bool
	}{
		{"authorized private branch read", "private", `{"project_access":null,"group_access":{}}`, `[]`, http.StatusOK, true},
		{"authorized internal branch read", "internal", `{}`, `[]`, http.StatusOK, true},
		{"GitLab denies branch read", "private", `{}`, `{}`, http.StatusForbidden, false},
		{"invalid branch response", "private", `{}`, `null`, http.StatusOK, false},
		{"public branches do not prove authentication", "public", `{}`, ``, 0, false},
		{"unknown visibility", "", `{}`, ``, 0, false},
		{"explicit role below minimum", "private", `{"project_access":{"access_level":0}}`, ``, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeGitLab{
				intro: introOK([]string{"api"}, "", false),
				project: func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.EscapedPath() {
					case "/api/v4/projects/platform%2Fsandbox":
						_, _ = w.Write([]byte(`{"visibility":"` + tc.visibility + `","permissions":` + tc.permissions + `}`))
					case "/api/v4/projects/platform%2Fsandbox/repository/branches":
						if tc.branchStatus == 0 || r.Method != http.MethodGet ||
							r.URL.Query().Get("per_page") != "1" || r.Header.Get("Authorization") != "Bearer "+token {
							t.Error("unexpected branch proof request")
							w.WriteHeader(http.StatusBadRequest)
							return
						}
						w.WriteHeader(tc.branchStatus)
						_, _ = w.Write([]byte(tc.branchBody))
					default:
						t.Error("request addressed the wrong project")
						w.WriteHeader(http.StatusNotFound)
					}
				},
			}
			_, client := newFake(t, f)
			eff := testPolicy(t)
			ctx := context.Background()
			if err := NewGate(eff, client).Authorize(ctx, project, config.OpRead); err == nil {
				t.Fatal("the ordinary gate must still require a role")
			}
			gate := NewLocalReviewGate(eff, client)
			if err := gate.Authorize(ctx, project, config.OpRead); (err == nil) != tc.wantRead {
				t.Fatalf("read allowed = %t, want %t (error: %v)", err == nil, tc.wantRead, err)
			}
			if err := gate.Authorize(ctx, project, config.OpWriteBranch); err == nil {
				t.Fatal("local review must deny writes")
			}
			if err := gate.Authorize(ctx, "other/project", config.OpRead); err == nil {
				t.Fatal("local review must deny unlisted projects")
			}
			report, err := gate.Describe(ctx, project)
			if err != nil {
				t.Fatal(err)
			}
			for _, action := range report.Actions {
				if action.Allowed != (action.Action == string(config.OpRead) && tc.wantRead) {
					t.Errorf("unexpected decision for %s: %+v", action.Action, action)
				}
			}
		})
	}
}

// TestStaleEvidenceTriggersReverification: evidence older than the TTL is
// re-verified before an execution; a fresh denial takes effect.
func TestStaleEvidenceTriggersReverification(t *testing.T) {
	f := &fakeGitLab{intro: introOK([]string{"api"}, "", false), project: projectOK(levelDeveloper)}
	_, client := newFake(t, f)
	g := NewGate(testPolicy(t), client)
	ctx := context.Background()

	if err := g.Authorize(ctx, "platform/sandbox", config.OpRead); err != nil {
		t.Fatal(err)
	}
	first := f.introN

	// Age the evidence past the TTL.
	g.now = func() time.Time { return time.Now().Add(MaxEvidenceAge + time.Minute) }

	// After TTL, introspection now reports revocation: execution must fail.
	f.intro = introOK([]string{"api"}, "", true)
	err := g.Authorize(ctx, "platform/sandbox", config.OpRead)
	if err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("stale evidence must be re-verified: %v (introspections=%d, first=%d)", err, f.introN, first)
	}
}

// TestGitLabReadDenialFails: a project-permission denial from GitLab fails
// the capability check safely.
func TestGitLabReadDenialFails(t *testing.T) {
	f := &fakeGitLab{
		intro: introOK([]string{"api"}, "", false),
		project: func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "403 Forbidden"})
		},
	}
	_, client := newFake(t, f)
	g := NewGate(testPolicy(t), client)

	err := g.Authorize(context.Background(), "platform/sandbox", config.OpRead)
	if err == nil || !strings.Contains(err.Error(), "cannot verify project access") {
		t.Fatalf("GitLab denial must fail the check: %v", err)
	}
}

// TestDescribeReportVisibility: the operator can see which actions are
// available per project and why.
func TestDescribeReportVisibility(t *testing.T) {
	f := &fakeGitLab{intro: introOK([]string{"read_api"}, "", false), project: projectOK(levelReporter)}
	_, client := newFake(t, f)
	g := NewGate(testPolicy(t), client)

	rep, err := g.Describe(context.Background(), "platform/sandbox")
	if err != nil {
		t.Fatalf("Describe: %v", err)
	}
	byAction := map[string]Decision{}
	for _, d := range rep.Actions {
		byAction[d.Action] = d
	}
	if !byAction["read"].Allowed {
		t.Fatalf("read should be allowed: %+v", byAction["read"])
	}
	if byAction["write_branch"].Allowed || !strings.Contains(byAction["write_branch"].Reason, "scope") {
		t.Fatalf("write_branch should be denied for scope: %+v", byAction["write_branch"])
	}
	if byAction["comment"].Allowed || !strings.Contains(byAction["comment"].Reason, "scope") {
		t.Fatalf("comment must be denied for read_api scope: %+v", byAction["comment"])
	}

	// Policy-denied project reports policy as the reason.
	rep2, err := g.Describe(context.Background(), "platform/restricted")
	if err != nil {
		t.Fatalf("Describe(restricted): %v", err)
	}
	for _, d := range rep2.Actions {
		if d.Action == "write_branch" && d.Allowed {
			t.Fatal("restricted project must not allow write_branch")
		}
	}
	if _, err := g.Describe(context.Background(), "nope/project"); err == nil {
		t.Fatal("non-allowlisted project must fail Describe")
	}
}
