package config

import (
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

// parseV2Str parses s and asserts it dispatches to the v2 contract.
func parseV2Str(t *testing.T, s string) *V2Effective {
	t.Helper()
	p, err := ParsePolicy([]byte(s))
	if err != nil {
		t.Fatalf("ParsePolicy: %v", err)
	}
	if p.V2 == nil {
		t.Fatalf("expected v2 dispatch, got schema %d (v1 set: %v)", p.SchemaVersion, p.V1 != nil)
	}
	return p.V2
}

// TestParsePolicyDispatch: the entry point routes on schemaVersion — v1 to
// the legacy parser, v2 to the strict contract, other versions rejected.
func TestParsePolicyDispatch(t *testing.T) {
	v1, err := ParsePolicy([]byte(basePolicy))
	if err != nil {
		t.Fatalf("v1 dispatch: %v", err)
	}
	if v1.SchemaVersion != 1 || v1.V1 == nil || v1.V2 != nil {
		t.Fatalf("v1 dispatch wrong: schema=%d v1=%v v2=%v", v1.SchemaVersion, v1.V1 != nil, v1.V2 != nil)
	}

	v2 := parseV2Str(t, v2Minimal)
	if v2.Profile != ProfileLocalReview || len(v2.Projects) != 1 {
		t.Fatalf("v2 dispatch wrong: %+v", v2)
	}

	for _, tc := range []struct {
		name    string
		doc     string
		wantErr string
	}{
		{
			name:    "unknown version",
			doc:     "schemaVersion: 99\ngitlab: {origin: \"https://g.internal\"}\nprojects: [{id: a/b}]",
			wantErr: "unsupported schemaVersion 99 (supported: 1, 2)",
		},
		{
			name:    "absent version reports the v1 diagnostic",
			doc:     "gitlab: {origin: \"https://g.internal\"}\nprojects: [{id: a/b}]",
			wantErr: "unsupported schemaVersion 0",
		},
		{
			name:    "quoted version names the drift",
			doc:     "schemaVersion: \"2\"\nprofile: local-review\nconnection: {gitlabUrl: https://g.internal}",
			wantErr: "schemaVersion: must be the unquoted integer 2",
		},
		{
			name:    "float version names the drift",
			doc:     "schemaVersion: 2.5\nprofile: local-review\nconnection: {gitlabUrl: https://g.internal}",
			wantErr: "unquoted integer 2",
		},
		{
			name:    "malformed yaml keeps the v1 decode diagnostic",
			doc:     "schemaVersion: 1\n\tgitlab: [",
			wantErr: "decode",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParsePolicy([]byte(tc.doc))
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
	e := parseV2Str(t, v2Minimal)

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

	shared := parseV2Str(t, strings.Replace(v2Minimal, "local-review", "shared-review", 1))
	if shared.CredentialSource != "gateway: per-user GitLab credential" {
		t.Fatalf("shared credential source = %q", shared.CredentialSource)
	}
}

// TestV2ExampleBMatrix is the contract's decision matrix over Example B:
// inherited defaults, the added branch, explicit empty operations, an
// unlisted project and a blocked write.
func TestV2ExampleBMatrix(t *testing.T) {
	e := parseV2Str(t, v2Pilot)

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
		for _, op := range []Operation{OpComment, OpWriteBranch, OpCreateMR} {
			if p.Allows(op) {
				t.Fatalf("%s allows write operation %q under a review profile", id, op)
			}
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
	yamlDoc := v2Pilot
	a := parseV2Str(t, yamlDoc)
	b := parseV2Str(t, jsonDoc)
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
	a := parseV2Str(t, v2Pilot)

	cosmetic := `
# a comment
workflow: {reviewPrompt: workflow/review.md}
profile: shared-review
schemaVersion: 2
connection: {gitlabUrl: "https://gitlab.example.internal"}
policy: {projects: {platform/api: {}, platform/paused: {operations: []}, platform/web: {targets: {allowed: [release/1.2, main]}}}}
`
	b := parseV2Str(t, cosmetic)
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
			moved := parseV2Str(t, doc)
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
	e := parseV2Str(t, doc)
	if got := e.ProjectRules("platform/explicit").OperationsSource; got != SourceProject {
		t.Fatalf("explicit operations source = %v, want project", got)
	}
	if got := e.ProjectRules("platform/inherits").OperationsSource; got != SourceDefaults {
		t.Fatalf("inherited operations source = %v, want defaults", got)
	}

	builtin := parseV2Str(t, v2Minimal)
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
	e := parseV2Str(t, doc)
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
		e := parseV2Str(t, doc)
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

// TestV2EmptyOperationsDenyWhileV1Inherits pins the deliberate difference:
// in v1 an explicit empty operations list inherits the baseline; in v2 the
// same list is an explicit denial.
func TestV2EmptyOperationsDenyWhileV1Inherits(t *testing.T) {
	v1Doc := `
schemaVersion: 1
gitlab: {origin: "https://g.internal", tokenEnv: T}
defaults: {permittedOperations: [read, comment]}
projects: [{id: a/b, permittedOperations: []}]
`
	v1, err := Parse([]byte(v1Doc))
	if err != nil {
		t.Fatalf("v1 parse: %v", err)
	}
	if rules := v1.ProjectRules("a/b"); !rules.Operations[OpComment] {
		t.Fatalf("v1 empty list must inherit the baseline: %v", rules.Operations)
	}

	v2Doc := strings.Replace(v2Minimal, "    platform/api: {}", "    platform/api: {operations: []}", 1)
	v2 := parseV2Str(t, v2Doc)
	if rules := v2.ProjectRules("platform/api"); rules.Allows(OpRead) {
		t.Fatalf("v2 empty list must deny: %v", rules.Operations)
	}
}

// TestV2Rejects pins the strict-decoding denials: unknown and duplicate
// keys, multiple documents, aliases, merge keys, custom tags, nulls, type
// drift, invalid refs, orphan workflow keys, and writes under a review
// profile. Diagnostics carry the field path and never a credential value.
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
			name:    "v1 field names are not v2 fields",
			doc:     "schemaVersion: 2\nprofile: local-review\ngitlab: {origin: https://g.internal}\npolicy: {projects: {a/b: {}}}",
			wantErr: "gitlab: unknown key",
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
			_, err := ParsePolicy([]byte(tc.doc))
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
	_, err := ParsePolicy([]byte(doc))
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
	_, err := ParsePolicy([]byte(oversized))
	if err == nil || !strings.Contains(err.Error(), "configuration bound") {
		t.Fatalf("oversized file error = %v", err)
	}
}

// loadV2Fixture loads a fixture file and asserts it dispatches to v2.
func loadV2Fixture(t *testing.T, path string) *V2Effective {
	t.Helper()
	p, err := LoadPolicy(path)
	if err != nil {
		t.Fatalf("LoadPolicy(%s): %v", path, err)
	}
	if p.V2 == nil {
		t.Fatalf("%s dispatched to schema %d, want v2", path, p.SchemaVersion)
	}
	return p.V2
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
func v2Decide(e *V2Effective, d v2Decision) (bool, string) {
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

// TestV2ExampleFixturesLoadAndDecide keeps the shipped Example A/B fixtures
// loadable and proves the documented decision matrix, in both formats, from
// the files an operator would copy.
func TestV2ExampleFixturesLoadAndDecide(t *testing.T) {
	minimal := loadV2Fixture(t, "../../examples/config/v2-minimal-local.yaml")
	if got, _ := v2Decide(minimal, v2Decision{"platform/api", "main", OpRead, true, ""}); !got {
		t.Fatal("Example A: platform/api read on main must be eligible")
	}
	if eligible, reason := v2Decide(minimal, v2Decision{"platform/other", "main", OpRead, false, ""}); eligible || reason != "unlisted" {
		t.Fatalf("Example A: unlisted project decision = %v/%v", eligible, reason)
	}
	if minimal.ProjectRules("platform/api").Allows(OpCreateMR) {
		t.Fatal("Example A: write must be blocked by the read-only profile")
	}

	yamlPilot := loadV2Fixture(t, "../../examples/config/v2-shared-pilot.yaml")
	jsonPilot := loadV2Fixture(t, "../../examples/config/v2-shared-pilot.json")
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

// TestV2LegacyFixturesDispatchToV1: the shipped v1 example and override
// fixture stay on the v1 parser under the dispatching entry point — a
// legacy file must not be reinterpreted as v2.
func TestV2LegacyFixturesDispatchToV1(t *testing.T) {
	for _, path := range []string{
		"../../examples/config/organization.yaml",
		"../../examples/config/organization-override.yaml",
	} {
		p, err := LoadPolicy(path)
		if err != nil {
			t.Fatalf("LoadPolicy(%s): %v", path, err)
		}
		if p.V1 == nil || p.V2 != nil || p.SchemaVersion != 1 {
			t.Fatalf("%s dispatched wrong: schema=%d v1=%v v2=%v", path, p.SchemaVersion, p.V1 != nil, p.V2 != nil)
		}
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
	e := parseV2Str(t, doc)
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
	if parseV2Str(t, changed).Revision == e.Revision {
		t.Fatal("revision did not move when the approval floor changed")
	}
	changed = strings.Replace(doc, "releaseTarget: release/18.5", "releaseTarget: release/18.6", 1)
	if parseV2Str(t, changed).Revision == e.Revision {
		t.Fatal("revision did not move when the release target changed")
	}
}

// TestV2ProfileRequired: the profile chooses the launch mode explicitly; an
// omitted or unknown profile never guesses one.
func TestV2ProfileRequired(t *testing.T) {
	doc := strings.Replace(v2Minimal, "profile: local-review\n", "", 1)
	_, err := ParsePolicy([]byte(doc))
	if err == nil || !strings.Contains(err.Error(), "profile: is required") {
		t.Fatalf("missing profile error = %v", err)
	}
	bad := strings.Replace(v2Minimal, "local-review", "serve", 1)
	_, err = ParsePolicy([]byte(bad))
	if err == nil || !strings.Contains(err.Error(), "must be stdio, local-review or shared-review") {
		t.Fatalf("unknown profile error = %v", err)
	}
}
