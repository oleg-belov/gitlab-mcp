package config

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// v2Minimal is Example A of the config contract: a minimal local reviewer.
const v2Minimal = `
schemaVersion: 2
profile: local-review
connection:
  gitlabUrl: https://gitlab.example.internal
policy:
  projects:
    platform/api: {}
`

// v2Pilot is Example B of the config contract: a shared pilot with one
// project exception, an extra allowed branch and a paused project.
const v2Pilot = `
schemaVersion: 2
profile: shared-review
connection:
  gitlabUrl: https://gitlab.example.internal
policy:
  projects:
    platform/api: {}
    platform/web:
      targets:
        allowed: [main, release/1.2]
    platform/paused:
      operations: []
workflow:
  reviewPrompt: workflow/review.md
`

// parseStr parses s and asserts it resolves.
func parseStr(t *testing.T, s string) *Effective {
	t.Helper()
	e, err := Parse([]byte(s))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return e
}

// loadFixture loads a fixture file and asserts it resolves as schema 2.
func loadFixture(t *testing.T, path string) *Effective {
	t.Helper()
	e, err := Load(path)
	if err != nil {
		t.Fatalf("Load(%s): %v", path, err)
	}
	if e.SchemaVersion != SupportedSchemaVersion {
		t.Fatalf("%s resolved as schema %d, want %d", path, e.SchemaVersion, SupportedSchemaVersion)
	}
	return e
}

// v2Decision is one row of the Example B decision matrix.
type v2Decision struct {
	project  string
	target   string // "" resolves the default target
	op       Operation
	eligible bool
	reason   string // unlisted | operations | target when ineligible
}

// v2Decide evaluates one request against the resolved config policy. GitLab
// authorization is a separate use-time check and is not exercised here.
func v2Decide(e *Effective, d v2Decision) (bool, string) {
	p := e.ProjectRules(d.project)
	if p == nil {
		return false, "unlisted"
	}
	if !p.Allows(d.op) {
		return false, "operations"
	}
	if _, err := e.ResolveTarget(d.project, d.target); err != nil {
		return false, "target"
	}
	return true, ""
}

// TestParseSingleSchema: there is exactly one supported schema. Retired v1
// files are rejected with their migration path; anything else is rejected
// without guessing.
func TestParseSingleSchema(t *testing.T) {
	for _, tc := range []struct {
		name    string
		doc     string
		wantErr string
	}{
		{
			name:    "retired v1 file names the migration",
			doc:     "schemaVersion: 1\ngitlab: {origin: \"https://g.internal\", tokenEnv: T}\nprojects: [{id: a/b}]",
			wantErr: "schemaVersion: 1: schemaVersion 1 is retired",
		},
		{
			name:    "migration hint names the renames",
			doc:     "schemaVersion: 1",
			wantErr: "targets.permitted to targets.allowed",
		},
		{
			name:    "unknown version",
			doc:     "schemaVersion: 99\nprofile: stdio\nconnection: {gitlabUrl: https://g.internal}",
			wantErr: "unsupported schemaVersion 99 (supported: 2)",
		},
		{
			name:    "quoted version names the drift",
			doc:     "schemaVersion: \"2\"\nprofile: stdio\nconnection: {gitlabUrl: https://g.internal}",
			wantErr: "schemaVersion: must be the unquoted integer 2",
		},
		{
			name:    "absent version is required",
			doc:     "profile: stdio\nconnection: {gitlabUrl: https://g.internal}",
			wantErr: "schemaVersion: is required",
		},
		{
			name:    "malformed yaml reports the decode failure",
			doc:     "schemaVersion: 2\n\tgitlab: [",
			wantErr: "decode",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.doc))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %v does not contain %q", err, tc.wantErr)
			}
		})
	}
}

// TestV2MinimalDefaults covers the built-in resolution: read-only operations,
// main as the sole target, builtin provenance, and the profile's credential
// source name.
func TestV2MinimalDefaults(t *testing.T) {
	e := parseStr(t, v2Minimal)

	if e.CredentialSource != "local launcher credential" {
		t.Fatalf("credential source = %q", e.CredentialSource)
	}
	p := e.ProjectRules("platform/api")
	if p == nil {
		t.Fatal("platform/api missing from effective policy")
	}
	if len(p.Operations) != 1 || p.Operations[0] != OpRead || p.OperationsSource != SourceBuiltin {
		t.Fatalf("operations = %v (source %v), want [read] from builtin", p.Operations, p.OperationsSource)
	}
	if p.Targets.Default != "main" || p.Targets.DefaultSource != SourceBuiltin {
		t.Fatalf("default target = %q (source %v)", p.Targets.Default, p.Targets.DefaultSource)
	}
	if len(p.Targets.Allowed) != 1 || p.Targets.Allowed[0] != "main" || p.Targets.AllowedSource != SourceBuiltin {
		t.Fatalf("allowed targets = %v (source %v), want [main] from builtin", p.Targets.Allowed, p.Targets.AllowedSource)
	}
	if !strings.HasPrefix(e.Revision, "policy2-") {
		t.Fatalf("revision %q does not carry the v2 prefix", e.Revision)
	}

	shared := parseStr(t, strings.Replace(v2Minimal, "local-review", "shared-review", 1))
	if shared.CredentialSource != "gateway: per-user GitLab credential" {
		t.Fatalf("shared credential source = %q", shared.CredentialSource)
	}
}

// TestV2ExampleBMatrix is the contract's decision matrix over Example B:
// inherited defaults, the added branch, explicit empty operations, an
// unlisted project and a blocked write.
func TestV2ExampleBMatrix(t *testing.T) {
	e := parseStr(t, v2Pilot)

	if got, err := e.ResolveTarget("platform/api", ""); err != nil || got != "main" {
		t.Fatalf("platform/api default resolve = %q, %v; want main", got, err)
	}
	if got, err := e.ResolveTarget("platform/web", "release/1.2"); err != nil || got != "release/1.2" {
		t.Fatalf("platform/web release resolve = %q, %v", got, err)
	}
	if got, _ := e.ResolveTarget("platform/web", ""); got != "main" {
		t.Fatalf("platform/web explicit allowed must not move the default: %q", got)
	}
	if _, err := e.ResolveTarget("platform/api", "release/1.2"); err == nil {
		t.Fatal("non-allowed target accepted for platform/api")
	}
	if _, err := e.ResolveTarget("platform/new-repo", "main"); err == nil {
		t.Fatal("unlisted project accepted")
	}

	paused := e.ProjectRules("platform/paused")
	if paused == nil || paused.Allows(OpRead) {
		t.Fatalf("platform/paused must deny all operations: %+v", paused)
	}
	for _, id := range []string{"platform/api", "platform/web"} {
		p := e.ProjectRules(id)
		if !p.Allows(OpRead) {
			t.Fatalf("%s must allow reads: %v", id, p.Operations)
		}
	}
	if e.ProjectRules("platform/paused").OperationsSource != SourceProject {
		t.Fatal("explicit empty operations must carry project provenance")
	}
}

// TestV2YAMLJSONEquivalent: interchangeable representations produce identical
// resolved models and revisions.
func TestV2YAMLJSONEquivalent(t *testing.T) {
	jsonDoc := `{
  "schemaVersion": 2,
  "profile": "shared-review",
  "connection": {"gitlabUrl": "https://gitlab.example.internal"},
  "policy": {
    "projects": {
      "platform/api": {},
      "platform/web": {"targets": {"allowed": ["main", "release/1.2"]}},
      "platform/paused": {"operations": []}
    }
  },
  "workflow": {"reviewPrompt": "workflow/review.md"}
}`
	a := parseStr(t, v2Pilot)
	b := parseStr(t, jsonDoc)
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("yaml and json diverge:\n%+v\n%+v", a, b)
	}
	if a.Revision != b.Revision {
		t.Fatalf("revision differs across formats: %s vs %s", a.Revision, b.Revision)
	}
}

// TestV2RevisionStability: comments, key order, formatting and equivalent
// list order keep the revision; semantic changes move it.
func TestV2RevisionStability(t *testing.T) {
	a := parseStr(t, v2Pilot)

	cosmetic := `
# a comment
workflow: {reviewPrompt: workflow/review.md}
profile: shared-review
schemaVersion: 2
connection: {gitlabUrl: "https://gitlab.example.internal"}
policy: {projects: {platform/api: {}, platform/paused: {operations: []}, platform/web: {targets: {allowed: [release/1.2, main]}}}}
`
	b := parseStr(t, cosmetic)
	if a.Revision != b.Revision {
		t.Fatalf("revision changed on a cosmetic edit: %s vs %s", a.Revision, b.Revision)
	}

	for name, doc := range map[string]string{
		"extra branch": strings.Replace(v2Pilot, "allowed: [main, release/1.2]", "allowed: [main, release/1.3]", 1),
		"deny action":  strings.Replace(v2Pilot, "platform/api: {}", "platform/api: {operations: []}", 1),
		"profile":      strings.Replace(v2Pilot, "shared-review", "local-review", 1),
		"origin":       strings.Replace(v2Pilot, "gitlab.example.internal", "gitlab.other.internal", 1),
		"project":      strings.Replace(v2Pilot, "platform/api: {}", "platform/api: {}\n    platform/extra: {}", 1),
		"template":     v2Pilot + "  projects:\n    platform/api:\n      mrTemplate: templates/x.md",
	} {
		t.Run(name, func(t *testing.T) {
			moved := parseStr(t, doc)
			if moved.Revision == a.Revision {
				t.Fatalf("revision did not move on a semantic change (%s)", name)
			}
		})
	}
}

// TestV2OverridesCarryProvenance: an explicit project list is project
// provenance; an inherited list carries the defaults' or builtin's.
func TestV2OverridesCarryProvenance(t *testing.T) {
	doc := `
schemaVersion: 2
profile: shared-review
connection: {gitlabUrl: https://g.internal}
policy:
  defaults:
    operations: [read]
  projects:
    platform/explicit: {operations: [read]}
    platform/inherits: {}
`
	e := parseStr(t, doc)
	if got := e.ProjectRules("platform/explicit").OperationsSource; got != SourceProject {
		t.Fatalf("explicit operations source = %v, want project", got)
	}
	if got := e.ProjectRules("platform/inherits").OperationsSource; got != SourceDefaults {
		t.Fatalf("inherited operations source = %v, want defaults", got)
	}

	builtin := parseStr(t, v2Minimal)
	if got := builtin.ProjectRules("platform/api").OperationsSource; got != SourceBuiltin {
		t.Fatalf("builtin operations source = %v, want builtin", got)
	}
}

// TestV2WorkflowTemplates: workflow references resolve onto the project rules
// and are validated with the existing rules.
func TestV2WorkflowTemplates(t *testing.T) {
	doc := v2Pilot + `
  projects:
    platform/api:
      mrTemplate: .gitlab/merge_request_templates/Default.md
      mrTemplateRef: main
`
	e := parseStr(t, doc)
	p := e.ProjectRules("platform/api")
	if p.MRTemplate != ".gitlab/merge_request_templates/Default.md" || p.MRTemplateRef != "main" {
		t.Fatalf("workflow templates = %q @ %q", p.MRTemplate, p.MRTemplateRef)
	}
	other := e.ProjectRules("platform/web")
	if other.MRTemplate != "" || other.MRTemplateRef != "" {
		t.Fatalf("workflow settings leaked across projects: %+v", other)
	}
}

// TestV2NoProjectsPermitsNothing: a file with no approved projects permits no
// project operations — omission is never a grant.
func TestV2NoProjectsPermitsNothing(t *testing.T) {
	for _, doc := range []string{
		strings.Replace(v2Minimal, "policy:\n  projects:\n    platform/api: {}\n", "", 1),
		strings.Replace(v2Minimal, "policy:\n  projects:\n    platform/api: {}\n", "policy:\n  projects: {}\n", 1),
	} {
		e := parseStr(t, doc)
		if len(e.Projects) != 0 {
			t.Fatalf("expected no projects, got %v", e.Projects)
		}
		if e.ProjectRules("platform/api") != nil {
			t.Fatal("unlisted project has rules")
		}
		if _, err := e.ResolveTarget("platform/api", "main"); err == nil {
			t.Fatal("unlisted project resolved a target")
		}
		if e.Revision == "" {
			t.Fatal("empty policy must still carry a revision")
		}
	}
}

// TestV2EmptyOperationsDeny: an explicit empty operations list denies every
// operation for the project.
func TestV2EmptyOperationsDeny(t *testing.T) {
	doc := strings.Replace(v2Minimal, "    platform/api: {}", "    platform/api: {operations: []}", 1)
	e := parseStr(t, doc)
	if rules := e.ProjectRules("platform/api"); rules.Allows(OpRead) {
		t.Fatalf("empty list must deny: %v", rules.Operations)
	}
}

// TestV2Rejects pins the strict-decoding denials: unknown and duplicate
// keys, multiple documents, aliases, merge keys, custom tags, nulls, type
// drift, invalid refs, orphan workflow keys, and approval/target conflicts.
// Diagnostics carry the field path and never a credential value.
func TestV2Rejects(t *testing.T) {
	head := "schemaVersion: 2\nprofile: shared-review\n"
	conn := "connection: {gitlabUrl: https://g.internal}\n"
	cases := []struct {
		name    string
		doc     string
		wantErr string
	}{
		{
			name:    "unknown top-level key",
			doc:     head + conn + "policy: {projects: {a/b: {}}}\nadminBypass: true",
			wantErr: "adminBypass",
		},
		{
			name:    "v1 field names are not schema fields",
			doc:     "schemaVersion: 2\nprofile: local-review\ngitlab: {origin: https://g.internal}\npolicy: {projects: {a/b: {}}}",
			wantErr: "gitlab: unknown key",
		},
		{
			name:    "shared-review refuses a service credential",
			doc:     head + "connection: {gitlabUrl: https://g.internal, tokenEnv: SERVICE_TOKEN}\npolicy: {projects: {a/b: {}}}",
			wantErr: "connection.tokenEnv: is not accepted with profile shared-review",
		},
		{
			name:    "unknown nested key",
			doc:     head + conn + "policy: {projects: {a/b: {adminBypass: true}}}",
			wantErr: "policy.projects.a/b.adminBypass: unknown key",
		},
		{
			name:    "duplicate project key",
			doc:     head + conn + "policy: {projects: {a/b: {}, a/b: {}}}",
			wantErr: `repeats key "a/b"`,
		},
		{
			name:    "duplicate field key",
			doc:     "schemaVersion: 2\nprofile: local-review\nprofile: shared-review\nconnection: {gitlabUrl: https://g.internal}",
			wantErr: `repeats key "profile"`,
		},
		{
			name:    "multiple documents",
			doc:     head + conn + "policy: {projects: {a/b: {}}}\n---\nschemaVersion: 2\n",
			wantErr: "exactly one document",
		},
		{
			name:    "alias",
			doc:     head + conn + "policy: {defaults: &d {targets: {allowed: [main]}}, projects: {a/b: *d}}",
			wantErr: "uses a YAML alias",
		},
		{
			name:    "merge key",
			doc:     head + conn + "policy: {defaults: {<<: {targets: {allowed: [main]}}}}",
			wantErr: "merge key",
		},
		{
			name:    "custom tag",
			doc:     "schemaVersion: 2\nprofile: !weird shared-review\nconnection: {gitlabUrl: https://g.internal}",
			wantErr: "must be a string, got a scalar with tag !weird",
		},
		{
			name:    "null section",
			doc:     head + conn + "policy:",
			wantErr: "policy: must not be null",
		},
		{
			name:    "null value",
			doc:     "schemaVersion: 2\nprofile: local-review\nconnection:\n  gitlabUrl:\n",
			wantErr: "connection.gitlabUrl: must not be null",
		},
		{
			name:    "empty value",
			doc:     head + "connection: {gitlabUrl: https://g.internal, pathPrefix: \"\"}",
			wantErr: "connection.pathPrefix: must not be empty",
		},
		{
			name:    "scalar type drift into a list",
			doc:     head + conn + "policy: {projects: {a/b: {operations: read}}}",
			wantErr: "policy.projects.a/b.operations: must be a list of strings",
		},
		{
			name:    "numeric type drift into a string",
			doc:     "schemaVersion: 2\nprofile: local-review\nconnection: {gitlabUrl: 42}",
			wantErr: "connection.gitlabUrl: must be a string",
		},
		{
			name:    "project cannot add a denied operation",
			doc:     head + conn + "policy: {defaults: {operations: []}, projects: {a/b: {operations: [read]}}}",
			wantErr: "read is not in the organization operations []",
		},
		{
			name:    "unknown operation name",
			doc:     head + conn + "policy: {projects: {a/b: {operations: [deploy]}}}",
			wantErr: "unknown operation \"deploy\"",
		},
		{
			name:    "empty allowed list in defaults",
			doc:     head + conn + "policy: {defaults: {targets: {allowed: []}}}",
			wantErr: "policy.defaults.targets.allowed: must not be an empty list",
		},
		{
			name:    "empty allowed list in project",
			doc:     head + conn + "policy: {projects: {a/b: {targets: {allowed: []}}}}",
			wantErr: "policy.projects.a/b.targets.allowed: must not be an empty list",
		},
		{
			name:    "default target not listed in defaults",
			doc:     head + conn + "policy: {defaults: {targets: {default: release/2.0, allowed: [main]}}}",
			wantErr: "must list the default target \"release/2.0\"",
		},
		{
			name:    "inherited default not listed in project",
			doc:     head + conn + "policy: {projects: {a/b: {targets: {allowed: [release/1.2]}}}}",
			wantErr: "policy.projects.a/b.targets.allowed: must list the default target \"main\"",
		},
		{
			name:    "wildcard project path",
			doc:     head + conn + "policy: {projects: {platform/*: {}}}",
			wantErr: "policy.projects.platform/*: invalid project path",
		},
		{
			name:    "branch ref with dots",
			doc:     head + conn + "policy: {projects: {a/b: {targets: {allowed: [bad..branch]}}}}",
			wantErr: "invalid branch name",
		},
		{
			name:    "branch ref with wildcard",
			doc:     head + conn + "policy: {projects: {a/b: {targets: {allowed: [release/*]}}}}",
			wantErr: "invalid branch name",
		},
		{
			name:    "orphan workflow project",
			doc:     head + conn + "policy: {projects: {a/b: {}}}\nworkflow: {projects: {other/c: {mrTemplate: t.md}}}",
			wantErr: "workflow.projects.other/c: names a project that is not in policy.projects",
		},
		{
			name:    "invalid review prompt path",
			doc:     head + conn + "policy: {projects: {a/b: {}}}\nworkflow: {reviewPrompt: ../escape.md}",
			wantErr: "invalid repository-relative path",
		},
		{
			name:    "invalid template ref",
			doc:     head + conn + "policy: {projects: {a/b: {}}}\nworkflow: {projects: {a/b: {mrTemplateRef: bad..ref}}}",
			wantErr: "invalid branch name",
		},
		{
			name:    "http origin",
			doc:     "schemaVersion: 2\nprofile: local-review\nconnection: {gitlabUrl: http://g.internal}",
			wantErr: "connection.gitlabUrl: must be an https URL",
		},
		{
			name:    "deployment subpath",
			doc:     head + "connection: {gitlabUrl: https://g.internal/gitlab}",
			wantErr: "deployment subpath",
		},
		{
			name:    "query in origin",
			doc:     head + "connection: {gitlabUrl: \"https://g.internal/?x=1\"}",
			wantErr: "query or fragment",
		},
		{
			name:    "bad path prefix",
			doc:     head + "connection: {gitlabUrl: https://g.internal, pathPrefix: gitlab}",
			wantErr: "connection.pathPrefix: must start with /",
		},
		{
			name:    "https proxy",
			doc:     head + "connection: {gitlabUrl: https://g.internal, proxy: https://proxy.internal:3128}",
			wantErr: "connection.proxy: must be an http:// URL",
		},
		{
			name:    "bad token env name",
			doc:     head + "connection: {gitlabUrl: https://g.internal, tokenEnv: glpat-secretvalue}",
			wantErr: "connection.tokenEnv: must be an environment variable name",
		},
		{
			name:    "negative approval floor",
			doc:     head + conn + "policy: {defaults: {requiredApprovals: -1}}",
			wantErr: "policy.defaults.requiredApprovals: must be >= 0",
		},
		{
			name:    "approval floor above 1",
			doc:     head + conn + "policy: {defaults: {requiredApprovals: 2}}",
			wantErr: "policy.defaults.requiredApprovals: 2 exceeds the supported maximum of 1",
		},
		{
			name:    "project approvals above 1",
			doc:     head + conn + "policy: {projects: {a/b: {requiredApprovals: 3}}}",
			wantErr: "policy.projects.a/b.requiredApprovals: 3 exceeds the supported maximum of 1",
		},
		{
			name:    "project lowers the approval floor",
			doc:     head + conn + "policy: {defaults: {requiredApprovals: 1}, projects: {a/b: {requiredApprovals: 0}}}",
			wantErr: "lowers the organization approval floor of 1",
		},
		{
			name:    "release target outside the allowed list",
			doc:     head + conn + "policy: {projects: {a/b: {targets: {allowed: [main], releaseTarget: release/1.2}}}}",
			wantErr: "policy.projects.a/b.targets.releaseTarget: \"release/1.2\" is not in the allowed targets",
		},
		{
			name:    "invalid release target branch",
			doc:     head + conn + "policy: {projects: {a/b: {targets: {allowed: [main, release/1.2], releaseTarget: bad..release}}}}",
			wantErr: "invalid branch name",
		},
		{
			name:    "float approval count",
			doc:     head + conn + "policy: {defaults: {requiredApprovals: 1.5}}",
			wantErr: "policy.defaults.requiredApprovals: must be an unquoted integer (0 or 1)",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.doc))
			if err == nil {
				t.Fatalf("expected error containing %q, got none", tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.wantErr)
			}
		})
	}
}

// TestV2OriginErrorRedactsCredentials: an origin with embedded credentials is
// rejected without echoing the value.
func TestV2OriginErrorRedactsCredentials(t *testing.T) {
	doc := "schemaVersion: 2\nprofile: local-review\nconnection: {gitlabUrl: https://operator:glpat-supersecret@g.internal}"
	_, err := Parse([]byte(doc))
	if err == nil {
		t.Fatal("origin with credentials must be rejected")
	}
	if !strings.Contains(err.Error(), "must not embed credentials") {
		t.Fatalf("error %q does not name the rule", err.Error())
	}
	if strings.Contains(err.Error(), "glpat-supersecret") {
		t.Fatal("error leaked the embedded credential value")
	}
}

// TestV2FileBound: oversized configuration fails before parsing. The input
// stays syntactically valid so the bound itself is what rejects it.
func TestV2FileBound(t *testing.T) {
	oversized := v2Minimal + "# " + strings.Repeat("x", maxConfigBytes) + "\n"
	_, err := Parse([]byte(oversized))
	if err == nil || !strings.Contains(err.Error(), "configuration bound") {
		t.Fatalf("oversized file error = %v", err)
	}
}

// TestV2ExampleFixturesLoadAndDecide keeps the shipped Example A/B fixtures
// loadable and proves the documented decision matrix, in both formats, from
// the files an operator would copy.
func TestV2ExampleFixturesLoadAndDecide(t *testing.T) {
	minimal := loadFixture(t, "../../examples/config/v2-minimal-local.yaml")
	if got, _ := v2Decide(minimal, v2Decision{"platform/api", "main", OpRead, true, ""}); !got {
		t.Fatal("Example A: platform/api read on main must be eligible")
	}
	if eligible, reason := v2Decide(minimal, v2Decision{"platform/other", "main", OpRead, false, ""}); eligible || reason != "unlisted" {
		t.Fatalf("Example A: unlisted project decision = %v/%v", eligible, reason)
	}

	yamlPilot := loadFixture(t, "../../examples/config/v2-shared-pilot.yaml")
	jsonPilot := loadFixture(t, "../../examples/config/v2-shared-pilot.json")
	if yamlPilot.Revision != jsonPilot.Revision {
		t.Fatalf("fixture formats disagree on revision: %s vs %s", yamlPilot.Revision, jsonPilot.Revision)
	}

	matrix := []v2Decision{
		{project: "platform/api", target: "main", op: OpRead, eligible: true},
		{project: "platform/web", target: "release/1.2", op: OpRead, eligible: true},
		{project: "platform/web", target: "", op: OpRead, eligible: true}, // default stays main
		{project: "platform/paused", target: "", op: OpRead, reason: "operations"},
		{project: "platform/new-repo", target: "main", op: OpRead, reason: "unlisted"},
		{project: "platform/api", target: "main", op: OpCreateMR, reason: "operations"},
	}
	for _, d := range matrix {
		eligible, reason := v2Decide(yamlPilot, d)
		if eligible != d.eligible || (!eligible && reason != d.reason) {
			t.Fatalf("matrix %+v = eligible=%v reason=%v", d, eligible, reason)
		}
	}
	if got, _ := yamlPilot.ResolveTarget("platform/web", ""); got != "main" {
		t.Fatalf("platform/web default target = %q, want main", got)
	}
	if yamlPilot.ProjectRules("platform/web").Targets.AllowedSource != SourceProject {
		t.Fatal("platform/web allowed list must carry project provenance")
	}
}

// TestExampleFilesValid keeps the shipped example policies and the ADR-0001
// override fixture loadable — a broken example breaks operator onboarding.
func TestExampleFilesValid(t *testing.T) {
	for _, path := range []string{
		"../../examples/config/organization.yaml",
		"../../examples/config/organization-override.yaml",
	} {
		t.Run(path, func(t *testing.T) {
			e := loadFixture(t, path)
			if len(e.Projects) != 2 || e.Revision == "" {
				t.Fatalf("unexpected effective policy for %s", path)
			}
		})
	}
}

// TestOverrideFixtureChangesTargetAndTemplate verifies the ADR-0001 fixture
// contract: exactly a target change and a template change, nothing widened.
func TestOverrideFixtureChangesTargetAndTemplate(t *testing.T) {
	base := loadFixture(t, "../../examples/config/organization.yaml")
	over := loadFixture(t, "../../examples/config/organization-override.yaml")
	pb := base.ProjectRules("platform/gitlab-mcp-sandbox")
	po := over.ProjectRules("platform/gitlab-mcp-sandbox")
	if pb.Targets.Default != "main" || po.Targets.Default != "release/18.6" {
		t.Fatalf("fixture target change wrong: base=%s override=%s", pb.Targets.Default, po.Targets.Default)
	}
	if pb.MRTemplate == po.MRTemplate {
		t.Fatal("fixture must change the MR template")
	}
	if base.Revision == over.Revision {
		t.Fatal("override fixture must produce a different policy revision")
	}
	// nothing widened
	if len(po.Targets.Allowed) != 1 || po.Targets.Allowed[0] != "release/18.6" {
		t.Fatalf("override widened allowed targets: %v", po.Targets.Allowed)
	}
	if po.RequiredApprovals < pb.RequiredApprovals {
		t.Fatal("override lowered the approval floor")
	}
}

// TestV2WriteOperationsResolve: the parser accepts every operation name —
// write enablement is operator policy, and the launch entry points refuse
// policies their transport cannot honor.
func TestV2WriteOperationsResolve(t *testing.T) {
	doc := `
schemaVersion: 2
profile: stdio
connection: {gitlabUrl: https://g.internal, tokenEnv: GITLAB_MCP_TOKEN}
policy:
  defaults:
    operations: [read, comment, write_branch, create_mr]
    requiredApprovals: 1
  projects:
    platform/full: {}
    platform/narrow: {operations: [read, comment], targets: {allowed: [main, release/18.5, release/18.6], releaseTarget: release/18.5}}
`
	e := parseStr(t, doc)
	if e.Profile != ProfileStdio || e.CredentialSource != "environment variable named by connection.tokenEnv" {
		t.Fatalf("stdio profile resolution wrong: %+v", e)
	}
	if e.Connection.TokenEnv != "GITLAB_MCP_TOKEN" {
		t.Fatalf("tokenEnv = %q", e.Connection.TokenEnv)
	}

	full := e.ProjectRules("platform/full")
	for _, op := range AllOperations {
		if !full.Allows(op) {
			t.Fatalf("platform/full lacks %q: %v", op, full.Operations)
		}
	}
	if full.RequiredApprovals != 1 || full.ApprovalsSource != SourceDefaults {
		t.Fatalf("approvals = %d (source %v), want 1 from defaults", full.RequiredApprovals, full.ApprovalsSource)
	}
	narrow := e.ProjectRules("platform/narrow")
	if narrow.Allows(OpWriteBranch) || !narrow.Allows(OpComment) {
		t.Fatalf("platform/narrow operations wrong: %v", narrow.Operations)
	}
	if narrow.Targets.ReleaseTarget != "release/18.5" || narrow.Targets.ReleaseTargetSource != SourceProject {
		t.Fatalf("release target = %q (source %v)", narrow.Targets.ReleaseTarget, narrow.Targets.ReleaseTargetSource)
	}
	if narrow.OperationsSource != SourceProject {
		t.Fatal("narrowed operations must carry project provenance")
	}

	// Approvals and the release target are semantic: they move the revision.
	changed := strings.Replace(doc, "requiredApprovals: 1", "requiredApprovals: 0", 1)
	if parseStr(t, changed).Revision == e.Revision {
		t.Fatal("revision did not move when the approval floor changed")
	}
	changed = strings.Replace(doc, "releaseTarget: release/18.5", "releaseTarget: release/18.6", 1)
	if parseStr(t, changed).Revision == e.Revision {
		t.Fatal("revision did not move when the release target changed")
	}
}

// TestV2ProfileRequired: the profile chooses the launch mode explicitly; an
// omitted or unknown profile never guesses one.
func TestV2ProfileRequired(t *testing.T) {
	doc := strings.Replace(v2Minimal, "profile: local-review\n", "", 1)
	_, err := Parse([]byte(doc))
	if err == nil || !strings.Contains(err.Error(), "profile: is required") {
		t.Fatalf("missing profile error = %v", err)
	}
	bad := strings.Replace(v2Minimal, "local-review", "serve", 1)
	_, err = Parse([]byte(bad))
	if err == nil || !strings.Contains(err.Error(), "must be stdio, local-review or shared-review") {
		t.Fatalf("unknown profile error = %v", err)
	}
}

// TestExampleStdioPolicy is a complete stdio policy used by summary tests.
const TestExampleStdioPolicy = `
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
    platform/gitlab-mcp-sandbox:
      targets:
        allowed: [main, release/18.5]
        releaseTarget: release/18.5
    platform/legacy-app:
      operations: [read, comment]
workflow:
  reviewPrompt: workflow/review.md
`

// TestSummaryRedactsToken: the summary carries the env var name and whether
// it is set, never a token value.
func TestSummaryRedactsToken(t *testing.T) {
	t.Setenv("GITLAB_MCP_TOKEN", "glpat-supersecret-value")
	e := parseStr(t, TestExampleStdioPolicy)
	s := e.Summarize()
	if s.TokenEnv != "GITLAB_MCP_TOKEN" || !s.TokenEnvSet {
		t.Fatalf("summary token env = %q set=%v", s.TokenEnv, s.TokenEnvSet)
	}
	if s.Profile != string(ProfileStdio) || s.CredentialSource != e.CredentialSource {
		t.Fatalf("summary profile/credential = %q/%q", s.Profile, s.CredentialSource)
	}
	out := s.GitlabOrigin + s.Revision + s.TokenEnv + s.Profile
	for _, p := range s.Projects {
		out += p.ID + p.DefaultTarget + strings.Join(p.Operations, ",")
	}
	if strings.Contains(out, "glpat-supersecret-value") {
		t.Fatal("summary leaked the token value")
	}
}

// TestSummaryRender: the rendered report carries profile, credential source,
// revision and per-project rules and stays redacted.
func TestSummaryRender(t *testing.T) {
	t.Setenv("GITLAB_MCP_TOKEN", "glpat-render-secret")
	e := parseStr(t, TestExampleStdioPolicy)
	out := e.Summarize().Render()
	for _, want := range []string{
		e.Revision, "profile:          stdio",
		"credential:       environment variable named by connection.tokenEnv",
		"platform/gitlab-mcp-sandbox", "default target:    main",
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

// TestLoadMissingFile: a missing config file fails with a useful error.
func TestLoadMissingFile(t *testing.T) {
	if _, err := Load(t.TempDir() + "/missing.yaml"); err == nil {
		t.Fatal("missing file must fail")
	}
}

// TestSummaryCarriesProvenance: the machine-readable summary reports where
// each effective rule came from — builtin, defaults or project.
func TestSummaryCarriesProvenance(t *testing.T) {
	doc := `
schemaVersion: 2
profile: stdio
connection: {gitlabUrl: https://g.internal, tokenEnv: GITLAB_MCP_TOKEN}
policy:
  defaults:
    operations: [read, comment]
    targets: {allowed: [main, release/1]}
  projects:
    platform/overridden: {operations: [read], targets: {default: release/1}}
`
	e := parseStr(t, doc)
	s := e.Summarize()
	p := s.Projects[0]
	if p.OperationsSource != SourceProject || p.ApprovalsSource != SourceBuiltin ||
		p.DefaultTargetSource != SourceProject || p.AllowedTargetSource != SourceDefaults {
		t.Fatalf("provenance wrong: %+v", p)
	}
	buf, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"operationsSource":"project"`, `"approvalsSource":"builtin"`,
		`"defaultTargetSource":"project"`, `"allowedTargetSource":"defaults"`,
		`"credentialSource"`, `"revision"`, `"profile":"stdio"`,
	} {
		if !strings.Contains(string(buf), want) {
			t.Fatalf("summary JSON missing %s: %s", want, buf)
		}
	}
}

// TestPolicySchemaMatchesParser keeps docs/config/config.schema.json in sync
// with the walker: the schema must name exactly the parser's key sets per
// section and reuse its patterns and enums. The schema is advisory for
// editors and documentation; the parser remains the contract authority.
func TestPolicySchemaMatchesParser(t *testing.T) {
	raw, err := os.ReadFile("../../docs/config/config.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatalf("schema is not valid JSON: %v", err)
	}
	at := func(path ...string) map[string]any {
		node := any(schema)
		for _, p := range path {
			m, ok := node.(map[string]any)
			if !ok {
				t.Fatalf("schema has no object at %v", path)
			}
			node = m[p]
		}
		m, ok := node.(map[string]any)
		if !ok {
			t.Fatalf("schema value at %v is not an object", path)
		}
		return m
	}
	properties := func(path ...string) map[string]any {
		props, ok := at(path...)["properties"].(map[string]any)
		if !ok {
			t.Fatalf("schema section %v has no properties", path)
		}
		return props
	}
	assertKeys := func(want map[string]struct{}, path ...string) {
		t.Helper()
		var got []string
		for k := range properties(path...) {
			got = append(got, k)
		}
		sortStrings(got)
		if wantSlice := sortedNames(want); !reflect.DeepEqual(got, wantSlice) {
			t.Fatalf("schema properties at %v = %v, want %v", path, got, wantSlice)
		}
		if at(path...)["additionalProperties"] != false {
			t.Fatalf("schema section %v must set additionalProperties: false", path)
		}
	}

	assertKeys(topLevelKeys)
	assertKeys(connectionKeys, "properties", "connection")
	assertKeys(policyKeys, "properties", "policy")
	assertKeys(defaultsKeys, "properties", "policy", "properties", "defaults")
	assertKeys(defaultsTargetsKeys, "properties", "policy", "properties", "defaults", "properties", "targets")
	assertKeys(projectTargetsKeys, "$defs", "project", "properties", "targets")
	assertKeys(workflowKeys, "properties", "workflow")
	assertKeys(workflowProjectKeys, "properties", "workflow", "properties", "projects", "additionalProperties")

	// Required lists.
	required := func(path ...string) []string {
		list, _ := at(path...)["required"].([]any)
		var out []string
		for _, r := range list {
			out = append(out, r.(string))
		}
		sortStrings(out)
		return out
	}
	if got := required(); !reflect.DeepEqual(got, []string{"connection", "profile", "schemaVersion"}) {
		t.Fatalf("top-level required = %v", got)
	}
	if got := required("properties", "connection"); !reflect.DeepEqual(got, []string{"gitlabUrl"}) {
		t.Fatalf("connection required = %v", got)
	}

	// Enums mirror the parser.
	if v, _ := at("properties", "schemaVersion")["const"].(float64); v != float64(SupportedSchemaVersion) {
		t.Fatalf("schemaVersion const = %v, want %d", at("properties", "schemaVersion")["const"], SupportedSchemaVersion)
	}
	enumOf := func(path ...string) []string {
		list, _ := at(path...)["enum"].([]any)
		var out []string
		for _, e := range list {
			out = append(out, e.(string))
		}
		sortStrings(out)
		return out
	}
	if got := enumOf("properties", "profile"); !reflect.DeepEqual(got, []string{"local-review", "shared-review", "stdio"}) {
		t.Fatalf("profile enum = %v", got)
	}
	opsEnum := enumOf("properties", "policy", "properties", "defaults", "properties", "operations", "items")
	if !reflect.DeepEqual(opsEnum, sortedNames(keySetOf(AllOperations))) {
		t.Fatalf("operations enum = %v, want %v", opsEnum, AllOperations)
	}
	projectOpsEnum := enumOf("$defs", "project", "properties", "operations", "items")
	if !reflect.DeepEqual(projectOpsEnum, opsEnum) {
		t.Fatalf("project operations enum diverges: %v vs %v", projectOpsEnum, opsEnum)
	}
	approvals := at("properties", "policy", "properties", "defaults", "properties", "requiredApprovals")["enum"].([]any)
	if len(approvals) != 2 || approvals[0].(float64) != 0 || approvals[1].(float64) != 1 {
		t.Fatalf("requiredApprovals enum = %v", approvals)
	}

	// Patterns reuse the parser's own regular expressions.
	patternOf := func(path ...string) string {
		p, _ := at(path...)["pattern"].(string)
		return p
	}
	if got := patternOf("properties", "connection", "properties", "tokenEnv"); got != envVarRe.String() {
		t.Fatalf("tokenEnv pattern = %q, want the parser's %q", got, envVarRe.String())
	}
	if got := patternOf("$defs", "branch"); got != branchRe.String() {
		t.Fatalf("branch pattern = %q, want the parser's %q", got, branchRe.String())
	}
	for _, path := range [][]string{
		{"properties", "policy", "properties", "projects", "propertyNames"},
		{"properties", "workflow", "properties", "projects", "propertyNames"},
	} {
		if got := patternOf(path...); got != projectRe.String() {
			t.Fatalf("project propertyNames pattern at %v = %q, want %q", path, got, projectRe.String())
		}
	}
	if got := patternOf("properties", "workflow", "properties", "reviewPrompt"); got != templateRe.String() {
		t.Fatalf("reviewPrompt pattern = %q, want %q", got, templateRe.String())
	}
	if got := patternOf("properties", "connection", "properties", "gitlabUrl"); got != "^https://" {
		t.Fatalf("gitlabUrl pattern = %q", got)
	}
	if got := patternOf("properties", "connection", "properties", "proxy"); got != "^http://" {
		t.Fatalf("proxy pattern = %q", got)
	}

	// Repository-relative template paths reuse the template rule.
	mrTemplate := at("properties", "workflow", "properties", "projects", "additionalProperties", "properties", "mrTemplate")
	if got, _ := mrTemplate["pattern"].(string); got != templateRe.String() {
		t.Fatalf("mrTemplate pattern = %q, want %q", got, templateRe.String())
	}
}

// keySetOf builds a name set from operations, for schema comparisons.
func keySetOf(ops []Operation) map[string]struct{} {
	set := make(map[string]struct{}, len(ops))
	for _, op := range ops {
		set[string(op)] = struct{}{}
	}
	return set
}
