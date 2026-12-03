package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// basePolicy is a retired schema-1 fixture exercising defaults, narrowing,
// targets and templates.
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

// TestV1LoadValidPolicy verifies v1 resolution and narrowing survive the
// conversion into the current model.
func TestV1LoadValidPolicy(t *testing.T) {
	e := parseStr(t, basePolicy)

	if len(e.Projects) != 2 {
		t.Fatalf("projects = %d, want 2", len(e.Projects))
	}
	sandbox := e.ProjectRules("platform/gitlab-mcp-sandbox")
	if sandbox == nil {
		t.Fatal("sandbox project missing from effective policy")
	}
	if sandbox.Targets.Default != "main" {
		t.Fatalf("sandbox default target = %q, want main", sandbox.Targets.Default)
	}
	if sandbox.Targets.DefaultSource != SourceDefaults {
		t.Fatalf("sandbox default target source = %v, want defaults (integrationBranch)", sandbox.Targets.DefaultSource)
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
		if !sandbox.Allows(op) {
			t.Fatalf("sandbox missing baseline operation %q: %v", op, sandbox.Operations)
		}
	}

	legacy := e.ProjectRules("platform/legacy-app")
	if legacy.Targets.Default != "main" || legacy.RequiredApprovals != 1 {
		t.Fatalf("legacy defaults: %+v", legacy)
	}
	if len(legacy.Targets.Allowed) != 1 || legacy.Targets.Allowed[0] != "main" {
		t.Fatalf("legacy allowed targets = %v, want [main]", legacy.Targets.Allowed)
	}
	if e.SchemaVersion != 1 || e.Profile != ProfileStdio {
		t.Fatalf("legacy schema/probe wrong: version=%d profile=%q", e.SchemaVersion, e.Profile)
	}
}

// TestV1IntegrationBranchSeedsDefaultTarget pins the migration contract for
// defaults.integrationBranch: it seeds every project default that does not
// override it, and dropping it (instead of moving it to
// policy.defaults.targets.default) silently falls back to main.
func TestV1IntegrationBranchSeedsDefaultTarget(t *testing.T) {
	doc := strings.Replace(basePolicy, "integrationBranch: main", "integrationBranch: release/18.6", 1)
	// The sandbox project pins its own default, so the seeded branch must
	// still satisfy the permitted list (v1 validation stays in force).
	doc = strings.Replace(doc,
		"targets:\n      permitted: [main, release/18.5]",
		"targets:\n      default: main\n      permitted: [main, release/18.5, release/18.6]", 1)
	e := parseStr(t, doc)

	if got := e.ProjectRules("platform/legacy-app").Targets.Default; got != "release/18.6" {
		t.Fatalf("integrationBranch must seed the project default target, got %q", got)
	}
	if got := e.ProjectRules("platform/gitlab-mcp-sandbox").Targets.Default; got != "main" {
		t.Fatalf("explicit project default must win over integrationBranch, got %q", got)
	}

	without := parseStr(t, strings.Replace(basePolicy, "  integrationBranch: main\n", "", 1))
	if got := without.ProjectRules("platform/legacy-app").Targets.Default; got != "main" {
		t.Fatalf("dropping integrationBranch falls back to the builtin %q", got)
	}
	if without.ProjectRules("platform/legacy-app").Targets.DefaultSource != SourceBuiltin {
		t.Fatal("builtin fallback must be marked as such")
	}
}

// TestV1EmptyOperationsInheritBaseline: v1 semantics — an explicit empty
// permittedOperations list inherits the organization baseline, where schema 2
// would deny every operation. The conversion must not silently deny.
func TestV1EmptyOperationsInheritBaseline(t *testing.T) {
	doc := `
schemaVersion: 1
gitlab: {origin: "https://g.internal", tokenEnv: T}
projects: [{id: "a/b", permittedOperations: []}]
`
	e := parseStr(t, doc)
	rules := e.ProjectRules("a/b")
	if !rules.Allows(OpRead) {
		t.Fatalf("v1 empty operations must inherit the baseline, got %v", rules.Operations)
	}
}

// TestV1RevisionStableAcrossCosmeticEdits: whitespace must not change the
// revision; semantic changes must.
func TestV1RevisionStableAcrossCosmeticEdits(t *testing.T) {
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

// TestV1RevisionMatchesTheOriginalAlgorithm is the owner proof that the
// ported digest is byte-identical with the retired v1 loader's: it rebuilds
// the original canonical JSON payload for basePolicy and compares the
// expected revision with the parser's.
func TestV1RevisionMatchesTheOriginalAlgorithm(t *testing.T) {
	e := parseStr(t, basePolicy)

	type revProject struct {
		ID                string   `json:"id"`
		DefaultTarget     string   `json:"defaultTarget"`
		PermittedTargets  []string `json:"permittedTargets"`
		ReleaseTarget     string   `json:"releaseTarget,omitempty"`
		Operations        []string `json:"operations"`
		RequiredApprovals int      `json:"requiredApprovals"`
		MRTemplate        string   `json:"mrTemplate,omitempty"`
		MRTemplateRef     string   `json:"mrTemplateRef,omitempty"`
	}
	payload := struct {
		Schema   int          `json:"schema"`
		Origin   string       `json:"origin"`
		Prefix   string       `json:"pathPrefix,omitempty"`
		Projects []revProject `json:"projects"`
	}{Schema: 1, Origin: "https://gitlab.example.internal"}
	payload.Projects = []revProject{
		{
			ID: "platform/gitlab-mcp-sandbox", DefaultTarget: "main",
			PermittedTargets:  []string{"main", "release/18.5"},
			ReleaseTarget:     "release/18.5",
			Operations:        []string{"comment", "create_mr", "read", "write_branch"},
			RequiredApprovals: 1,
			MRTemplate:        ".gitlab/merge_request_templates/Default.md",
		},
		{
			ID: "platform/legacy-app", DefaultTarget: "main",
			PermittedTargets:  []string{"main"},
			Operations:        []string{"comment", "create_mr", "read", "write_branch"},
			RequiredApprovals: 1,
		},
	}
	buf, err := json.Marshal(&payload)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(buf)
	want := "policy-" + hex.EncodeToString(sum[:8])
	if e.Revision != want {
		t.Fatalf("v1 revision drifted from the original algorithm: got %s, want %s", e.Revision, want)
	}
}

func TestV1Rejects(t *testing.T) {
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

// TestV1ResolveTargetEnforcesAllowed: a tool argument may select only among
// policy-permitted targets, and out-of-allowlist projects fail.
func TestV1ResolveTargetEnforcesAllowed(t *testing.T) {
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

// TestV1SummaryRedactsToken: the redacted summary carries the env var name
// and whether it is set, never a token value.
func TestV1SummaryRedactsToken(t *testing.T) {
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

func TestV1LoadFromFile(t *testing.T) {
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

func TestV1ProxyValidation(t *testing.T) {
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
