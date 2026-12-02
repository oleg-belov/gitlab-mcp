package config

import (
	"os"
	"strings"
	"testing"
)

const basePolicy = `
schemaVersion: 1
gitlab:
  origin: https://gitlab.example.internal
  tokenEnv: GITLAB_MCP_TOKEN
defaults:
  integrationBranch: main
  permittedOperations: [read, comment, write_branch, create_mr]
  requiredApprovals: 1
projects:
  - id: platform/gitlab-mcp-sandbox
    targets:
      permitted: [main, release/18.5]
      releaseTarget: release/18.5
    templates:
      mrTemplate: .gitlab/merge_request_templates/Default.md
  - id: platform/legacy-app
`

// TestLoadValidPolicy verifies resolution, defaults and narrowing.
func parseStr(t *testing.T, s string) *Effective {
	t.Helper()
	e, err := Parse([]byte(s))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return e
}

func TestLoadValidPolicy(t *testing.T) {
	e := parseStr(t, basePolicy)

	if !e.Constraints.Allowlist["platform/gitlab-mcp-sandbox"] ||
		!e.Constraints.Allowlist["platform/legacy-app"] {
		t.Fatalf("allowlist incomplete: %v", e.Constraints.Allowlist)
	}
	if e.Constraints.ApprovalFloor != 1 {
		t.Fatalf("approval floor = %d, want 1", e.Constraints.ApprovalFloor)
	}

	sandbox := e.ProjectRules("platform/gitlab-mcp-sandbox")
	if sandbox == nil {
		t.Fatal("sandbox project missing from effective policy")
	}
	if sandbox.DefaultTarget != "main" {
		t.Fatalf("sandbox default target = %q, want main", sandbox.DefaultTarget)
	}
	if sandbox.RequiredApprovals != 1 {
		// Counts above 1 are rejected at validation until the approval
		// channel can authenticate distinct approvers, so every project
		// resolves to the floor.
		t.Fatalf("sandbox approvals = %d, want 1 (the approval floor)", sandbox.RequiredApprovals)
	}
	if sandbox.MRTemplate != ".gitlab/merge_request_templates/Default.md" {
		t.Fatalf("sandbox MR template = %q", sandbox.MRTemplate)
	}
	for _, op := range []Operation{OpRead, OpComment, OpWriteBranch, OpCreateMR} {
		if !sandbox.Operations[op] {
			t.Fatalf("sandbox missing baseline operation %q: %v", op, sandbox.Operations)
		}
	}

	legacy := e.ProjectRules("platform/legacy-app")
	if legacy.DefaultTarget != "main" || legacy.RequiredApprovals != 1 {
		t.Fatalf("legacy defaults: %+v", legacy)
	}
	if len(legacy.PermittedTargets) != 1 || legacy.PermittedTargets[0] != "main" {
		t.Fatalf("legacy permitted targets = %v, want [main]", legacy.PermittedTargets)
	}
}

// TestTwoValidFilesDifferPredictably covers the acceptance rule: the same
// binary with two valid files yields predictable differences in branches,
// templates and permitted actions.
func TestTwoValidFilesDifferPredictably(t *testing.T) {
	second := `
schemaVersion: 1
gitlab:
  origin: https://gitlab.other.internal
  tokenEnv: GITLAB_MCP_TOKEN
defaults:
  permittedOperations: [read]
  requiredApprovals: 1
projects:
  - id: platform/gitlab-mcp-sandbox
    targets:
      default: release/18.6
      permitted: [release/18.6]
      releaseTarget: release/18.6
    templates:
      mrTemplate: templates/security-review.md
`
	a := parseStr(t, basePolicy)
	b := parseStr(t, second)

	pa := a.ProjectRules("platform/gitlab-mcp-sandbox")
	pb := b.ProjectRules("platform/gitlab-mcp-sandbox")
	if pa.DefaultTarget == pb.DefaultTarget {
		t.Fatalf("default targets should differ: %q vs %q", pa.DefaultTarget, pb.DefaultTarget)
	}
	if pa.MRTemplate == pb.MRTemplate {
		t.Fatalf("templates should differ: %q vs %q", pa.MRTemplate, pb.MRTemplate)
	}
	if !pb.Operations[OpRead] || pb.Operations[OpCreateMR] {
		t.Fatalf("second policy operations = %v, want [read]", pb.Operations)
	}
	if a.Revision == b.Revision {
		t.Fatalf("policy revisions must differ across files: %s", a.Revision)
	}
}

// TestRevisionStableAcrossCosmeticEdits: whitespace or map order must not
// change the revision; semantic changes must.
func TestRevisionStableAcrossCosmeticEdits(t *testing.T) {
	a := parseStr(t, basePolicy)
	cosmetic := strings.Replace(basePolicy, "schemaVersion: 1", "# cosmetic edit\nschemaVersion: 1", 1)
	b := parseStr(t, cosmetic)
	if a.Revision != b.Revision {
		t.Fatalf("revision changed on a cosmetic edit: %s vs %s", a.Revision, b.Revision)
	}

	sem := strings.Replace(basePolicy, "Default.md", "Other.md", 1)
	c := parseStr(t, sem)
	if a.Revision == c.Revision {
		t.Fatal("revision did not change on a semantic edit")
	}
}

func TestRejects(t *testing.T) {
	cases := []struct {
		name    string
		yaml    string
		wantErr string
	}{
		{
			name: "unknown key",
			yaml: `
schemaVersion: 1
gitlab: {origin: "https://g.internal", tokenEnv: T}
projects: [{id: "a/b", adminBypass: true}]
`,
			wantErr: "field adminBypass not found",
		},
		{
			name: "unsupported schema version",
			yaml: `
schemaVersion: 99
gitlab: {origin: "https://g.internal", tokenEnv: T}
projects: [{id: "a/b"}]
`,
			wantErr: "unsupported schemaVersion 99",
		},
		{
			name: "http origin rejected",
			yaml: `
schemaVersion: 1
gitlab: {origin: "http://g.internal", tokenEnv: T}
projects: [{id: "a/b"}]
`,
			wantErr: "https",
		},
		{
			name: "origin with query rejected",
			yaml: `
schemaVersion: 1
gitlab: {origin: "https://g.internal/?x=1", tokenEnv: T}
projects: [{id: "a/b"}]
`,
			wantErr: "query",
		},
		{
			name: "empty project list",
			yaml: `
schemaVersion: 1
gitlab: {origin: "https://g.internal", tokenEnv: T}
projects: []
`,
			wantErr: "at least one project",
		},
		{
			name: "override expands operations",
			yaml: `
schemaVersion: 1
gitlab: {origin: "https://g.internal", tokenEnv: T}
defaults: {permittedOperations: [read]}
projects: [{id: "a/b", permittedOperations: [read, comment]}]
`,
			wantErr: "expands the organization baseline",
		},
		{
			name: "default target not in permitted list",
			yaml: `
schemaVersion: 1
gitlab: {origin: "https://g.internal", tokenEnv: T}
projects: [{id: "a/b", targets: {default: release/1.0, permitted: [main]}}]
`,
			wantErr: "conflicting targets",
		},
		{
			name: "release target not in permitted list",
			yaml: `
schemaVersion: 1
gitlab: {origin: "https://g.internal", tokenEnv: T}
projects: [{id: "a/b", targets: {releaseTarget: release/2.0, permitted: [main]}}]
`,
			wantErr: "conflicting targets",
		},
		{
			name: "invalid branch name",
			yaml: `
schemaVersion: 1
gitlab: {origin: "https://g.internal", tokenEnv: T}
projects: [{id: "a/b", targets: {permitted: ["bad branch..name"]}}]
`,
			wantErr: "invalid branch name",
		},
		{
			name: "duplicate project",
			yaml: `
schemaVersion: 1
gitlab: {origin: "https://g.internal", tokenEnv: T}
projects: [{id: "a/b"}, {id: "a/b"}]
`,
			wantErr: "duplicate project",
		},
		{
			name: "negative approval floor",
			yaml: `
schemaVersion: 1
gitlab: {origin: "https://g.internal", tokenEnv: T}
defaults: {requiredApprovals: -1}
projects: [{id: "a/b"}]
`,
			wantErr: "defaults.requiredApprovals must be >= 0",
		},
		{
			name: "approval floor above 1",
			yaml: `
schemaVersion: 1
gitlab: {origin: "https://g.internal", tokenEnv: T}
defaults: {requiredApprovals: 2}
projects: [{id: "a/b"}]
`,
			wantErr: "exceeds the supported maximum of 1",
		},
		{
			name: "project approvals above 1",
			yaml: `
schemaVersion: 1
gitlab: {origin: "https://g.internal", tokenEnv: T}
projects: [{id: "a/b", requiredApprovals: 2}]
`,
			wantErr: "exceeds the supported maximum of 1",
		},
		{
			name: "token env must be a name",
			yaml: `
schemaVersion: 1
gitlab: {origin: "https://g.internal", tokenEnv: "glpat-secretvalue"}
projects: [{id: "a/b"}]
`,
			wantErr: "environment variable name",
		},
		{
			name:    "malformed yaml",
			yaml:    "schemaVersion: 1\n\tgitlab: [",
			wantErr: "decode",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.yaml))
			if err == nil {
				t.Fatalf("expected error containing %q, got none", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

// TestSummaryRedactsToken: the redacted summary carries the env var name and
// whether it is set, never a token value.
func TestSummaryRedactsToken(t *testing.T) {
	t.Setenv("GITLAB_MCP_TOKEN", "glpat-supersecret-value")
	e := parseStr(t, basePolicy)
	s := e.Summarize()
	if s.TokenEnv != "GITLAB_MCP_TOKEN" || !s.TokenEnvSet {
		t.Fatalf("summary token env = %q set=%v", s.TokenEnv, s.TokenEnvSet)
	}
	out := s.GitlabOrigin + s.Revision + s.TokenEnv
	for _, p := range s.Projects {
		out += p.ID + p.DefaultTarget + strings.Join(p.Operations, ",")
	}
	if strings.Contains(out, "glpat-supersecret-value") {
		t.Fatal("summary leaked the token value")
	}
}

// TestResolveTargetEnforcesPermittedList: a tool argument may select only
// among policy-permitted targets, and out-of-allowlist projects fail.
func TestResolveTargetEnforcesPermittedList(t *testing.T) {
	e := parseStr(t, basePolicy)

	got, err := e.ResolveTarget("platform/gitlab-mcp-sandbox", "")
	if err != nil || got != "main" {
		t.Fatalf("default resolve = %q, %v; want main", got, err)
	}
	got, err = e.ResolveTarget("platform/gitlab-mcp-sandbox", "release/18.5")
	if err != nil || got != "release/18.5" {
		t.Fatalf("release resolve = %q, %v", got, err)
	}
	if _, err := e.ResolveTarget("platform/gitlab-mcp-sandbox", "release/99.9"); err == nil {
		t.Fatal("non-permitted target accepted")
	}
	if _, err := e.ResolveTarget("hidden/project", "main"); err == nil {
		t.Fatal("out-of-allowlist project accepted")
	}
}

func TestLoadFromFile(t *testing.T) {
	path := t.TempDir() + "/org.yaml"
	if err := os.WriteFile(path, []byte(basePolicy), 0o600); err != nil {
		t.Fatal(err)
	}
	e, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if e.Revision == "" || len(e.Projects) != 2 {
		t.Fatalf("unexpected effective policy: rev=%q projects=%d", e.Revision, len(e.Projects))
	}

	if _, err := Load(path + ".missing"); err == nil {
		t.Fatal("missing file must fail")
	}
}

// TestSummaryRender: the rendered report carries revision and per-project
// rules and stays redacted.
func TestSummaryRender(t *testing.T) {
	t.Setenv("GITLAB_MCP_TOKEN", "glpat-render-secret")
	e := parseStr(t, basePolicy)
	out := e.Summarize().Render()
	for _, want := range []string{
		e.Revision, "platform/gitlab-mcp-sandbox", "default target:    main",
		"release target:    release/18.5", "approvals:         1",
		"env GITLAB_MCP_TOKEN (set: true)",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("rendered summary missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "glpat-render-secret") {
		t.Fatal("rendered summary leaked the token value")
	}
}

// TestExampleFilesValid keeps the shipped examples and the ADR-0001 override
// fixture loadable — a broken example breaks operator onboarding.
func TestExampleFilesValid(t *testing.T) {
	for _, path := range []string{
		"../../examples/config/organization.yaml",
		"../../examples/config/organization-override.yaml",
	} {
		t.Run(path, func(t *testing.T) {
			e, err := Load(path)
			if err != nil {
				t.Fatalf("Load(%s): %v", path, err)
			}
			if len(e.Projects) != 2 || e.Revision == "" {
				t.Fatalf("unexpected effective policy for %s", path)
			}
		})
	}
}

// TestOverrideFixtureChangesTargetAndTemplate verifies the ADR-0001 fixture
// contract: exactly a target change and a template change, nothing widened.
func TestOverrideFixtureChangesTargetAndTemplate(t *testing.T) {
	base, err := Load("../../examples/config/organization.yaml")
	if err != nil {
		t.Fatal(err)
	}
	over, err := Load("../../examples/config/organization-override.yaml")
	if err != nil {
		t.Fatal(err)
	}
	pb := base.ProjectRules("platform/gitlab-mcp-sandbox")
	po := over.ProjectRules("platform/gitlab-mcp-sandbox")
	if pb.DefaultTarget != "main" || po.DefaultTarget != "release/18.6" {
		t.Fatalf("fixture target change wrong: base=%s override=%s", pb.DefaultTarget, po.DefaultTarget)
	}
	if pb.MRTemplate == po.MRTemplate {
		t.Fatal("fixture must change the MR template")
	}
	if base.Revision == over.Revision {
		t.Fatal("override fixture must produce a different policy revision")
	}
	// nothing widened
	if len(po.PermittedTargets) != 1 || po.PermittedTargets[0] != "release/18.6" {
		t.Fatalf("override widened permitted targets: %v", po.PermittedTargets)
	}
	if po.RequiredApprovals < base.Constraints.ApprovalFloor {
		t.Fatal("override lowered the approval floor")
	}
}

func TestProxyValidation(t *testing.T) {
	valid := `
schemaVersion: 1
gitlab:
  origin: https://g.internal
  tokenEnv: T
  proxy: http://proxy.internal:3128
projects: [{id: "a/b"}]
`
	if _, err := Parse([]byte(valid)); err != nil {
		t.Fatalf("http proxy should be accepted: %v", err)
	}
	bad := strings.Replace(valid, "http://proxy.internal:3128", "https://proxy.internal:3128", 1)
	if _, err := Parse([]byte(bad)); err == nil || !strings.Contains(err.Error(), "http://") {
		t.Fatalf("https proxy scheme should be rejected: %v", err)
	}
}
