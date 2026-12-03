package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/oleg-belov/gitlab-mcp/internal/config"
)

// TestGenerateConfigSnapshot: the minimal local starter policy is exactly
// this text — it is the operator's first contact with the schema.
func TestGenerateConfigSnapshot(t *testing.T) {
	got, err := generateConfig("local-review", "https://gitlab.example.internal", []string{"platform/api"}, "yaml")
	if err != nil {
		t.Fatalf("generateConfig: %v", err)
	}
	want := `schemaVersion: 2

profile: local-review

connection:
  gitlabUrl: https://gitlab.example.internal

policy:
  projects:
    platform/api: {}
`
	if got != want {
		t.Fatalf("snapshot mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

// TestGenerateConfigRevalidates: every generated combination parses through
// the strict loader; without a project argument nothing is granted; the
// stdio variant names a token environment variable but never a token value.
func TestGenerateConfigRevalidates(t *testing.T) {
	for _, profile := range []config.Profile{config.ProfileStdio, config.ProfileLocalReview, config.ProfileSharedReview} {
		for _, format := range []string{"yaml", "json"} {
			for _, projects := range [][]string{nil, {"platform/api"}, {"platform/api", "platform/web"}} {
				t.Run(string(profile)+"/"+format+"/projects="+strings.Join(projects, ","), func(t *testing.T) {
					out, err := generateConfig(string(profile), "https://gitlab.example.internal", projects, format)
					if err != nil {
						t.Fatalf("generateConfig: %v", err)
					}
					if strings.Contains(out, "glpat-") {
						t.Fatal("generated config contains a token-like value")
					}
					eff, err := config.Parse([]byte(out))
					if err != nil {
						t.Fatalf("generated config does not validate: %v", err)
					}
					if eff.Profile != profile {
						t.Fatalf("profile = %q, want %q", eff.Profile, profile)
					}
					if len(projects) == 0 {
						if len(eff.Projects) != 0 {
							t.Fatalf("no project argument must grant nothing, got %v", eff.Projects)
						}
						return
					}
					if len(eff.Projects) != len(projects) {
						t.Fatalf("listed projects = %v, want %v", eff.Projects, projects)
					}
					for _, project := range projects {
						rules := eff.ProjectRules(project)
						if rules == nil {
							t.Fatalf("project %q not listed: %v", project, eff.Projects)
						}
						if !rules.Allows(config.OpRead) {
							t.Fatalf("listed project %q must be read-eligible", project)
						}
					}
					if profile == config.ProfileStdio && eff.Connection.TokenEnv != "GITLAB_MCP_TOKEN" {
						t.Fatalf("stdio config tokenEnv = %q", eff.Connection.TokenEnv)
					}
					if profile != config.ProfileStdio && eff.Connection.TokenEnv != "" {
						t.Fatalf("%s config must leave tokenEnv unset, got %q", profile, eff.Connection.TokenEnv)
					}
				})
			}
		}
	}
}

// TestGenerateConfigRefusesBadInput: invalid input fails with the parser's
// usable reason and exits nonzero (the wrapper maps errors to exit 2).
func TestGenerateConfigRefusesBadInput(t *testing.T) {
	cases := []struct {
		name    string
		profile string
		url     string
		project string
		format  string
		wantErr string
	}{
		{name: "unknown profile", profile: "serve", url: "https://g.internal", wantErr: "--profile must be"},
		{name: "missing profile", profile: "", url: "https://g.internal", wantErr: "--profile must be"},
		{name: "bad format", profile: "stdio", url: "https://g.internal", format: "toml", wantErr: "unsupported --format"},
		{name: "http origin", profile: "stdio", url: "http://g.internal", wantErr: "must be an https URL"},
		{name: "origin with subpath", profile: "stdio", url: "https://g.internal/gitlab", wantErr: "deployment subpath"},
		{name: "wildcard project", profile: "stdio", url: "https://g.internal", project: "platform/*", wantErr: "invalid project path"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var projects []string
			if tc.project != "" {
				projects = []string{tc.project}
			}
			_, err := generateConfig(tc.profile, tc.url, projects, tc.format)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %v does not contain %q", err, tc.wantErr)
			}
		})
	}

	// Duplicate project paths fail at generation through the parser's
	// duplicate-key rule, never as a silent merge.
	if _, err := generateConfig("stdio", "https://g.internal", []string{"a/b", "a/b"}, "yaml"); err == nil ||
		!strings.Contains(err.Error(), `repeats key "a/b"`) {
		t.Fatalf("duplicate project error = %v", err)
	}
}

// TestValidateJSONFormat: machine-readable output carries schema, profile,
// credential source, provenance, effective rules and revision — and never a
// token value.
func TestValidateJSONFormat(t *testing.T) {
	t.Setenv("GITLAB_MCP_TOKEN", "glpat-supersecret-value")
	policy := `
schemaVersion: 2
profile: stdio
connection:
  gitlabUrl: https://gitlab.example.internal
  tokenEnv: GITLAB_MCP_TOKEN
policy:
  defaults:
    operations: [read, comment]
  projects:
    platform/overridden: {operations: [read]}
`
	path := filepath.Join(t.TempDir(), "org.yaml")
	if err := os.WriteFile(path, []byte(policy), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := validateConfigured(path, "json")
	if err != nil {
		t.Fatalf("validateConfigured: %v", err)
	}
	if strings.Contains(out, "glpat-supersecret-value") {
		t.Fatal("validate output leaked the token value")
	}
	var s config.Summary
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, out)
	}
	if s.SchemaVersion != 2 || s.Profile != string(config.ProfileStdio) || s.Revision == "" {
		t.Fatalf("summary header wrong: %+v", s)
	}
	if s.CredentialSource != "environment variable named by connection.tokenEnv" || !s.TokenEnvSet {
		t.Fatalf("credential summary wrong: %+v", s)
	}
	if len(s.Projects) != 1 || s.Projects[0].ID != "platform/overridden" ||
		s.Projects[0].OperationsSource != config.SourceProject ||
		s.Projects[0].AllowedTargetSource != config.SourceBuiltin {
		t.Fatalf("project provenance wrong: %+v", s.Projects)
	}

	// The default stays human-readable.
	text, err := validateConfigured(path, "text")
	if err != nil {
		t.Fatalf("text validate: %v", err)
	}
	if !strings.Contains(text, "policy revision:") {
		t.Fatalf("text summary changed shape:\n%s", text)
	}

	if _, err := validateConfigured(path, "xml"); err == nil {
		t.Fatal("unknown format must fail")
	}
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(bad, []byte("schemaVersion: 99\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = validateConfigured(bad, "text")
	if err == nil || !strings.Contains(err.Error(), "unsupported schemaVersion 99") {
		t.Fatalf("invalid config error = %v", err)
	}
}

// TestDoctorReport: the offline doctor states the file's intent and labels
// runtime, GitLab access and the running revision as not checked. No step
// asks for a token value or triggers a network or Keychain interaction.
func TestDoctorReport(t *testing.T) {
	policy := `
schemaVersion: 2
profile: shared-review
connection:
  gitlabUrl: https://gitlab.example.internal
policy:
  projects:
    platform/api: {}
`
	eff, err := config.Parse([]byte(policy))
	if err != nil {
		t.Fatal(err)
	}
	out := doctorReport(eff, false)
	for _, want := range []string{
		"profile:            shared-review",
		"credential source:  gateway: per-user GitLab credential",
		"policy from file:   revision " + eff.Revision,
		"project platform/api: operations [read], target main",
		"runtime status:     not checked",
		"gitlab access:      not checked",
		"running revision:   not checked",
		"docs/runbooks/shared-http.md",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("doctor report missing %q:\n%s", want, out)
		}
	}

	stdio, err := config.Parse([]byte(`
schemaVersion: 2
profile: stdio
connection: {gitlabUrl: https://g.internal, tokenEnv: GITLAB_MCP_TOKEN}
policy:
  projects:
    platform/api: {}
`))
	if err != nil {
		t.Fatal(err)
	}
	out = doctorReport(stdio, true)
	if !strings.Contains(out, "token env:          GITLAB_MCP_TOKEN (set: true)") {
		t.Fatalf("stdio doctor report wrong:\n%s", out)
	}
	if strings.Contains(out, "glpat-") {
		t.Fatal("doctor report leaked a token-like value")
	}

	empty, err := config.Parse([]byte(`
schemaVersion: 2
profile: local-review
connection: {gitlabUrl: https://g.internal}
`))
	if err != nil {
		t.Fatal(err)
	}
	out = doctorReport(empty, false)
	if !strings.Contains(out, "projects:           none listed") {
		t.Fatalf("empty allowlist not explained:\n%s", out)
	}
	if !strings.Contains(out, "docs/runbooks/local-review.md") {
		t.Fatalf("local next step missing:\n%s", out)
	}

	// A retired schema 1 file reports its implied profile as legacy, not as
	// a deliberate stdio choice, and keeps its own revision.
	legacy, err := config.Parse([]byte(`
schemaVersion: 1
gitlab:
  origin: https://gitlab.example.internal
  tokenEnv: GITLAB_MCP_TOKEN
defaults:
  integrationBranch: release/18.6
projects:
  - id: platform/api
`))
	if err != nil {
		t.Fatal(err)
	}
	out = doctorReport(legacy, true)
	for _, want := range []string{
		"schema:             1",
		"profile:            stdio (implied by the deprecated schema 1 layout",
		"token env:          GITLAB_MCP_TOKEN (set: true)",
		"project platform/api: operations [read], target release/18.6",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("legacy doctor report missing %q:\n%s", want, out)
		}
	}

	legacyPath := filepath.Join(t.TempDir(), "legacy.yaml")
	if err := os.WriteFile(legacyPath, []byte(`
schemaVersion: 1
gitlab: {origin: "https://gitlab.example.internal", tokenEnv: GITLAB_MCP_TOKEN}
defaults: {integrationBranch: release/18.6}
projects: [{id: platform/api}]
`), 0o600); err != nil {
		t.Fatal(err)
	}
	textOut, err := validateConfigured(legacyPath, "text")
	if err != nil {
		t.Fatalf("legacy validate: %v", err)
	}
	if !strings.Contains(textOut, "deprecated schema 1 layout") || !strings.Contains(textOut, "integrationBranch") {
		t.Fatalf("legacy validate must carry the deprecation note and the integrationBranch mapping:\n%s", textOut)
	}
	jsonOut, err := validateConfigured(legacyPath, "json")
	if err != nil {
		t.Fatalf("legacy validate json: %v", err)
	}
	var ls config.Summary
	if err := json.Unmarshal([]byte(jsonOut), &ls); err != nil {
		t.Fatalf("legacy json summary: %v", err)
	}
	if !ls.DeprecatedSchema || ls.SchemaVersion != 1 {
		t.Fatalf("legacy json summary wrong: %+v", ls)
	}
}
