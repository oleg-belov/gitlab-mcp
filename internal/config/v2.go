// Schema v2 of the organization policy (config-first contract, CFG-01/CFG-02).
//
// v2 is the single policy format. It makes omission, inheritance, explicit
// denial and unsupported operations distinguishable. The file names a launch
// profile that fixes the transport and the credential source; the parser
// accepts every operation name, and each launch entry point refuses a policy
// whose operations do not match what that entry point can enforce — a
// mismatched file is rejected, never guessed into another launch mode.
// Credential values never live in the file: connection.tokenEnv only names
// the environment variable that carries the GitLab token, and the local
// profiles keep it unset in favor of their launcher and gateway paths.
//
// Parsing is strict by construction: the document is walked as a YAML node
// tree, so unknown and duplicate keys, multiple documents, explicit nulls,
// scalar type drift, aliases, merge keys and custom tags all fail with a
// field path and a remediation. YAML and JSON are interchangeable
// representations of the same contract: both decode through this walker and
// produce the same resolved model and revision.
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// SupportedSchemaVersionV2 is the schema version dispatched to the strict v2
// contract. v1 keeps its existing parser and resolver unchanged.
const SupportedSchemaVersionV2 = 2

// maxConfigBytes bounds one configuration file. Policy files are small; the
// bound keeps a mistaken or hostile input from being parsed at all.
const maxConfigBytes = 256 << 10 // 256 KiB

// maxSchemaDepth bounds the node-walk recursion. The v2 schema nests at most
// a handful of levels; the guard keeps the walker safe if the schema ever
// grows a recursive section.
const maxSchemaDepth = 64

// V2Profile is a v2 launch profile. The profile fixes the transport and the
// credential source; an omitted credential field is never a mode switch, and
// a v2 file on a mismatched entry point is refused rather than guessed.
type V2Profile string

const (
	// ProfileStdio launches the direct stdio server: the credential is read
	// at startup from the environment variable named by
	// connection.tokenEnv, and staged writes require the operator's
	// double-opt-in launch flags.
	ProfileStdio V2Profile = "stdio"
	// ProfileLocalReview launches through the local macOS Keychain review
	// launcher, which supplies a credential to its read-only backend. The
	// policy parser never reads Keychain.
	ProfileLocalReview V2Profile = "local-review"
	// ProfileSharedReview launches through the authenticated shared HTTPS
	// gateway, which supplies each request's GitLab credential.
	ProfileSharedReview V2Profile = "shared-review"
)

// CredentialSource names where the GitLab credential comes from under the
// profile, for redacted diagnostics. It never carries a credential value.
func (p V2Profile) CredentialSource() string {
	switch p {
	case ProfileSharedReview:
		return "gateway: per-user GitLab credential"
	case ProfileLocalReview:
		return "local launcher credential"
	default:
		return "environment variable named by connection.tokenEnv"
	}
}

// V2Source records where an effective setting came from: the built-in
// profile ceiling, the organization defaults, or an explicit project
// override. Diagnostics use it to answer "why does this apply".
type V2Source string

const (
	// SourceBuiltin marks a setting resolved from the built-in profile
	// ceiling because neither the defaults nor the project set it.
	SourceBuiltin V2Source = "builtin"
	// SourceDefaults marks a setting resolved from policy.defaults.
	SourceDefaults V2Source = "defaults"
	// SourceProject marks a setting explicitly set on one project.
	SourceProject V2Source = "project"
)

// V2Connection is the resolved connection section. The URL carries no
// deployment subpath (use PathPrefix), no credentials, and no query or
// fragment; TLS launch credentials stay outside the policy file. TokenEnv
// only names the environment variable carrying the GitLab token — the value
// is loaded separately at serve time and never logged.
type V2Connection struct {
	GitlabURL     string
	PathPrefix    string
	CACertificate string
	Proxy         string
	TokenEnv      string
}

// V2Targets is one resolved target rule. Allowed lists the exact branches a
// request may select; it is operator-authored policy, not a request-time
// override and not a way around GitLab permissions. ReleaseTarget is the
// active release branch for fix-classified work.
type V2Targets struct {
	Default             string
	Allowed             []string
	ReleaseTarget       string
	DefaultSource       V2Source
	AllowedSource       V2Source
	ReleaseTargetSource V2Source
}

// V2ProjectRules is the effective rule set for one allowlisted project.
type V2ProjectRules struct {
	ID                string
	Operations        []Operation // sorted; empty means every operation is denied
	OperationsSource  V2Source
	RequiredApprovals int
	ApprovalsSource   V2Source
	Targets           V2Targets
	MRTemplate        string
	MRTemplateRef     string
}

// Allows reports whether the resolved policy permits op for the project.
// An explicit empty operations list denies every operation, and an
// unlisted project has no rules at all.
func (p *V2ProjectRules) Allows(op Operation) bool {
	for _, o := range p.Operations {
		if o == op {
			return true
		}
	}
	return false
}

// V2Workflow carries the resolved workflow presentation settings. Workflow
// settings can affect presentation, never permissions.
type V2Workflow struct {
	ReviewPrompt string
}

// V2Effective is the resolved v2 policy: the built-in profile ceiling, the
// config defaults and the project overrides applied and validated. The
// revision digests the effective rules; diagnostics and later activation
// bind to it. Approval records never cross schema, profile or runtime
// boundaries.
type V2Effective struct {
	Profile          V2Profile
	CredentialSource string
	Connection       V2Connection
	Workflow         V2Workflow
	Projects         []V2ProjectRules // sorted by ID; empty means no project access
	Revision         string
}

// ProjectRules returns the effective rules for a project, or nil when the
// project is not listed. Omission from the policy map is never a grant.
func (e *V2Effective) ProjectRules(id string) *V2ProjectRules {
	for i := range e.Projects {
		if e.Projects[i].ID == id {
			return &e.Projects[i]
		}
	}
	return nil
}

// ResolveTarget picks the target for a request, enforcing the resolved
// allowed list. An empty request resolves the project's default target.
func (e *V2Effective) ResolveTarget(projectID, requested string) (string, error) {
	p := e.ProjectRules(projectID)
	if p == nil {
		return "", fmt.Errorf("project %q is not in the policy allowlist", projectID)
	}
	if requested == "" {
		return p.Targets.Default, nil
	}
	if !contains(p.Targets.Allowed, requested) {
		return "", fmt.Errorf("target %q is not allowed for project %q (allowed: %v)",
			requested, projectID, p.Targets.Allowed)
	}
	return requested, nil
}

// Policy is the schema-dispatched parse result: exactly one of V1 or V2 is
// set. v1 keeps its existing parser, resolver and diagnostics; v2 uses the
// strict contract in this file.
type Policy struct {
	SchemaVersion int
	V1            *Effective   // set when SchemaVersion is 1
	V2            *V2Effective // set when SchemaVersion is 2
}

// ParsePolicy decodes raw organization policy bytes, dispatching on
// schemaVersion: v1 to the existing parser and resolver, v2 to the strict
// contract, anything else rejected. Unknown versions never fall through to a
// guessed interpretation.
func ParsePolicy(raw []byte) (*Policy, error) {
	var doc yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&doc); err != nil {
		// Shared YAML syntax failure: the v1 parser owns the established
		// diagnostic for undecodable files.
		return v1Policy(raw)
	}
	ver, peek := peekSchemaVersion(documentRoot(&doc))
	switch peek {
	case peekInt:
		switch ver {
		case SupportedSchemaVersion:
			return v1Policy(raw)
		case SupportedSchemaVersionV2:
			v2, err := parseV2(raw)
			if err != nil {
				return nil, err
			}
			return &Policy{SchemaVersion: SupportedSchemaVersionV2, V2: v2}, nil
		default:
			return nil, fmt.Errorf("config: unsupported schemaVersion %d (supported: 1, 2)", ver)
		}
	case peekMalformed:
		// A present-but-malformed schemaVersion (a quoted number, a string,
		// null) gets the strict v2 type diagnostic: scalar type drift is
		// exactly what v2 must name instead of coercing.
		if _, err := parseV2(raw); err != nil {
			return nil, err
		}
		return nil, errors.New("config: schemaVersion: must be the unquoted integer 2")
	default: // peekAbsent: let the v1 path produce its familiar diagnostic
		return v1Policy(raw)
	}
}

// LoadPolicy reads the file at path and dispatches by schemaVersion.
func LoadPolicy(path string) (*Policy, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // path comes from the operator flag
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return ParsePolicy(raw)
}

func v1Policy(raw []byte) (*Policy, error) {
	e, err := Parse(raw)
	if err != nil {
		return nil, err
	}
	return &Policy{SchemaVersion: SupportedSchemaVersion, V1: e}, nil
}

type v2VersionPeek int

const (
	peekAbsent v2VersionPeek = iota
	peekInt
	peekMalformed
)

// peekSchemaVersion classifies the schemaVersion field of the top-level
// mapping without decoding the rest of the document.
func peekSchemaVersion(root *yaml.Node) (int, v2VersionPeek) {
	if root == nil || root.Kind != yaml.MappingNode {
		return 0, peekAbsent
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		k, v := root.Content[i], root.Content[i+1]
		if k.ShortTag() != "!!str" || k.Value != "schemaVersion" {
			continue
		}
		if v.Kind == yaml.ScalarNode && v.ShortTag() == "!!int" {
			if n, err := strconv.Atoi(v.Value); err == nil {
				return n, peekInt
			}
		}
		return 0, peekMalformed
	}
	return 0, peekAbsent
}

func documentRoot(doc *yaml.Node) *yaml.Node {
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		return doc.Content[0]
	}
	return doc
}

// parseV2 decodes and validates raw bytes against the strict v2 contract and
// resolves them into the normalized model. It performs no GitLab access.
func parseV2(raw []byte) (*V2Effective, error) {
	if len(raw) > maxConfigBytes {
		return nil, fmt.Errorf("config: file exceeds the %d byte configuration bound (%d bytes); trim or split it",
			maxConfigBytes, len(raw))
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("config: decode: %w", err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("config: exactly one document is allowed; keep one YAML document per file")
	}
	root := documentRoot(&doc)
	if root.Kind != yaml.MappingNode {
		return nil, errors.New("config: the top level must be a mapping of schema fields")
	}

	fields, err := v2Fields("", root, 1, map[string]struct{}{
		"schemaVersion": {}, "profile": {}, "connection": {}, "policy": {}, "workflow": {},
	})
	if err != nil {
		return nil, err
	}
	if n, ok := fields["schemaVersion"]; ok {
		if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!int" {
			return nil, v2Errorf("schemaVersion", "must be the unquoted integer 2, got %s", v2Describe(n))
		}
		if v, err := strconv.Atoi(n.Value); err != nil || v != SupportedSchemaVersionV2 {
			return nil, v2Errorf("schemaVersion", "must be the unquoted integer 2")
		}
	}

	e := &V2Effective{}

	// profile: required, chooses transport and credential source.
	pn, ok := fields["profile"]
	if !ok {
		return nil, v2Errorf("profile", "is required; set profile: stdio, local-review or shared-review")
	}
	profileStr, err := v2String("profile", pn)
	if err != nil {
		return nil, err
	}
	switch profile := V2Profile(profileStr); profile {
	case ProfileStdio, ProfileLocalReview, ProfileSharedReview:
		e.Profile = profile
	default:
		return nil, v2Errorf("profile", "must be stdio, local-review or shared-review, got %q", profileStr)
	}
	e.CredentialSource = e.Profile.CredentialSource()

	// connection: required; reuses the existing origin trust boundary.
	cn, ok := fields["connection"]
	if !ok {
		return nil, v2Errorf("connection", "is required; add connection.gitlabUrl")
	}
	cf, err := v2Fields("connection", cn, 2, map[string]struct{}{
		"gitlabUrl": {}, "pathPrefix": {}, "caCertificate": {}, "proxy": {}, "tokenEnv": {},
	})
	if err != nil {
		return nil, err
	}
	gun, ok := cf["gitlabUrl"]
	if !ok {
		return nil, v2Errorf("connection.gitlabUrl", "is required; set the HTTPS origin of the self-managed GitLab")
	}
	conn := V2Connection{}
	if conn.GitlabURL, err = v2String("connection.gitlabUrl", gun); err != nil {
		return nil, err
	}
	if n, ok := cf["pathPrefix"]; ok {
		if conn.PathPrefix, err = v2String("connection.pathPrefix", n); err != nil {
			return nil, err
		}
	}
	if n, ok := cf["caCertificate"]; ok {
		if conn.CACertificate, err = v2String("connection.caCertificate", n); err != nil {
			return nil, err
		}
	}
	if n, ok := cf["proxy"]; ok {
		if conn.Proxy, err = v2String("connection.proxy", n); err != nil {
			return nil, err
		}
	}
	if n, ok := cf["tokenEnv"]; ok {
		if conn.TokenEnv, err = v2String("connection.tokenEnv", n); err != nil {
			return nil, err
		}
		if !envVarRe.MatchString(conn.TokenEnv) {
			return nil, v2Errorf("connection.tokenEnv",
				"must be an environment variable name (A-Z0-9_); the value itself never appears here")
		}
	}
	if err := validateV2Connection(&conn); err != nil {
		return nil, err
	}
	e.Connection = conn

	// policy: optional; omitted or empty projects permit no project access.
	defaults := v2BuiltinDefaults()
	var projectsNode *yaml.Node
	if pn, ok := fields["policy"]; ok {
		pf, err := v2Fields("policy", pn, 2, map[string]struct{}{"defaults": {}, "projects": {}})
		if err != nil {
			return nil, err
		}
		if dn, ok := pf["defaults"]; ok {
			d, err := parseV2Defaults(dn)
			if err != nil {
				return nil, err
			}
			defaults = *d
		}
		projectsNode = pf["projects"]
	}
	// When allowed is omitted it resolves to the resolved default branch
	// alone and inherits the default's provenance.
	if len(defaults.targets.Allowed) == 0 {
		defaults.targets.Allowed = []string{defaults.targets.Default}
		defaults.targets.AllowedSource = defaults.targets.DefaultSource
	}

	// workflow: optional presentation settings.
	var wfProjects []v2Pair
	if wn, ok := fields["workflow"]; ok {
		wf, err := v2Fields("workflow", wn, 2, map[string]struct{}{"reviewPrompt": {}, "projects": {}})
		if err != nil {
			return nil, err
		}
		if n, ok := wf["reviewPrompt"]; ok {
			if e.Workflow.ReviewPrompt, err = v2String("workflow.reviewPrompt", n); err != nil {
				return nil, err
			}
			if err := validateV2RepoPath("workflow.reviewPrompt", e.Workflow.ReviewPrompt); err != nil {
				return nil, err
			}
		}
		if n, ok := wf["projects"]; ok {
			if wfProjects, err = v2Pairs("workflow.projects", n, 3); err != nil {
				return nil, err
			}
		}
	}

	// projects: map keyed by exact project path; an entry of {} inherits the
	// resolved defaults and omission from the map is never a grant.
	projects := map[string]*V2ProjectRules{}
	if projectsNode != nil {
		pairs, err := v2Pairs("policy.projects", projectsNode, 3)
		if err != nil {
			return nil, err
		}
		for _, pair := range pairs {
			id := pair.Key
			path := "policy.projects." + id
			if !projectRe.MatchString(id) {
				return nil, v2Errorf(path, "invalid project path; use the exact \"group/project\" path (patterns and wildcards are not part of v2)")
			}
			pf, err := v2Fields(path, pair.Value, 4, map[string]struct{}{"operations": {}, "requiredApprovals": {}, "targets": {}})
			if err != nil {
				return nil, err
			}
			rules := V2ProjectRules{ID: id}
			if n, ok := pf["operations"]; ok {
				ops, err := parseV2Operations(path+".operations", n, defaults.ops, defaults.opsSrc)
				if err != nil {
					return nil, err
				}
				rules.Operations, rules.OperationsSource = ops, SourceProject
			} else {
				rules.Operations, rules.OperationsSource = defaults.ops, defaults.opsSrc
			}
			if n, ok := pf["requiredApprovals"]; ok {
				if rules.RequiredApprovals, err = parseV2Approvals(path+".requiredApprovals", n); err != nil {
					return nil, err
				}
				// A project may not lower the organization floor.
				if rules.RequiredApprovals < defaults.approvals {
					return nil, v2Errorf(path+".requiredApprovals",
						"%d lowers the organization approval floor of %d; approvals may only increase",
						rules.RequiredApprovals, defaults.approvals)
				}
				rules.ApprovalsSource = SourceProject
			} else {
				rules.RequiredApprovals, rules.ApprovalsSource = defaults.approvals, defaults.approvalsSrc
			}
			targets := defaults.targets
			if tn, ok := pf["targets"]; ok {
				t, err := parseV2Targets(path+".targets", tn, targets)
				if err != nil {
					return nil, err
				}
				targets = *t
			}
			rules.Targets = targets
			projects[id] = &rules
		}
	}

	// Workflow project keys must reference listed projects: an orphan key is
	// a typo that would otherwise silently change nothing.
	for _, pair := range wfProjects {
		id, path := pair.Key, "workflow.projects."+pair.Key
		if _, listed := projects[id]; !listed {
			return nil, v2Errorf(path, "names a project that is not in policy.projects; add the project to the policy map or remove the workflow entry")
		}
		tf, err := v2Fields(path, pair.Value, 4, map[string]struct{}{"mrTemplate": {}, "mrTemplateRef": {}})
		if err != nil {
			return nil, err
		}
		if n, ok := tf["mrTemplate"]; ok {
			v, err := v2String(path+".mrTemplate", n)
			if err != nil {
				return nil, err
			}
			if err := validateV2RepoPath(path+".mrTemplate", v); err != nil {
				return nil, err
			}
			projects[id].MRTemplate = v
		}
		if n, ok := tf["mrTemplateRef"]; ok {
			v, err := v2String(path+".mrTemplateRef", n)
			if err != nil {
				return nil, err
			}
			if err := v2CheckBranch(path+".mrTemplateRef", v); err != nil {
				return nil, err
			}
			projects[id].MRTemplateRef = v
		}
	}

	for _, rules := range projects {
		e.Projects = append(e.Projects, *rules)
	}
	sort.Slice(e.Projects, func(i, j int) bool { return e.Projects[i].ID < e.Projects[j].ID })

	rev, err := v2Revision(e)
	if err != nil {
		return nil, fmt.Errorf("config: revision: %w", err)
	}
	e.Revision = rev
	return e, nil
}

// v2ResolvedDefaults is the defaults section after resolution.
type v2ResolvedDefaults struct {
	ops          []Operation
	opsSrc       V2Source
	approvals    int
	approvalsSrc V2Source
	targets      V2Targets // Allowed nil until derived from the resolved default
}

// v2BuiltinDefaults is the built-in resolution before any config applies.
func v2BuiltinDefaults() v2ResolvedDefaults {
	return v2ResolvedDefaults{
		ops:          []Operation{OpRead},
		opsSrc:       SourceBuiltin,
		approvals:    0,
		approvalsSrc: SourceBuiltin,
		targets:      V2Targets{Default: "main", DefaultSource: SourceBuiltin},
	}
}

// parseV2Defaults resolves the defaults section.
func parseV2Defaults(n *yaml.Node) (*v2ResolvedDefaults, error) {
	df, err := v2Fields("policy.defaults", n, 3, map[string]struct{}{"operations": {}, "requiredApprovals": {}, "targets": {}})
	if err != nil {
		return nil, err
	}
	d := v2BuiltinDefaults()
	if on, ok := df["operations"]; ok {
		ops, err := parseV2Operations("policy.defaults.operations", on, nil, SourceBuiltin)
		if err != nil {
			return nil, err
		}
		d.ops, d.opsSrc = ops, SourceDefaults
	}
	if an, ok := df["requiredApprovals"]; ok {
		if d.approvals, err = parseV2Approvals("policy.defaults.requiredApprovals", an); err != nil {
			return nil, err
		}
		d.approvalsSrc = SourceDefaults
	}
	if tn, ok := df["targets"]; ok {
		tf, err := v2Fields("policy.defaults.targets", tn, 4, map[string]struct{}{"default": {}, "allowed": {}})
		if err != nil {
			return nil, err
		}
		if n, ok := tf["default"]; ok {
			v, err := v2String("policy.defaults.targets.default", n)
			if err != nil {
				return nil, err
			}
			if err := v2CheckBranch("policy.defaults.targets.default", v); err != nil {
				return nil, err
			}
			d.targets.Default, d.targets.DefaultSource = v, SourceDefaults
		}
		if n, ok := tf["allowed"]; ok {
			allowed, err := v2StringList("policy.defaults.targets.allowed", n)
			if err != nil {
				return nil, err
			}
			if len(allowed) == 0 {
				return nil, v2Errorf("policy.defaults.targets.allowed",
					"must not be an empty list; disable project access through operations or remove the projects")
			}
			for _, b := range allowed {
				if err := v2CheckBranch("policy.defaults.targets.allowed", b); err != nil {
					return nil, err
				}
			}
			if !contains(allowed, d.targets.Default) {
				return nil, v2Errorf("policy.defaults.targets.allowed",
					"must list the default target %q; add it or change targets.default", d.targets.Default)
			}
			d.targets.Allowed, d.targets.AllowedSource = allowed, SourceDefaults
		}
	}
	return &d, nil
}

// parseV2Operations validates an operations list and, for projects, the
// organization default. Every operation name is accepted here; the launch
// entry points refuse policies their transport cannot honor. An explicit
// empty list denies all operations — that is v2, where the same list in the
// retired v1 format inherited.
func parseV2Operations(path string, n *yaml.Node, ceiling []Operation, ceilingSrc V2Source) ([]Operation, error) {
	list, err := v2StringList(path, n)
	if err != nil {
		return nil, err
	}
	ops := make([]Operation, 0, len(list))
	seen := map[Operation]bool{}
	for _, raw := range list {
		op := Operation(raw)
		if !validOperation(op) {
			return nil, v2Errorf(path, "unknown operation %q (recognized names: %v)", raw, AllOperations)
		}
		if seen[op] {
			return nil, v2Errorf(path, "repeats operation %q; keep one entry", raw)
		}
		seen[op] = true
		ops = append(ops, op)
	}
	ops = sortedOperations(ops)
	// Projects narrow the defaults; they cannot add an operation the
	// organization ceiling denies (nil ceiling marks the defaults section).
	if ceiling != nil {
		for _, op := range ops {
			if !containsOp(ceiling, op) {
				return nil, v2Errorf(path, "%s is not in the organization operations %v (from %s); a project can only narrow the defaults",
					op, operationNames(ceiling), ceilingSrc)
			}
		}
	}
	return ops, nil
}

// parseV2Approvals reads one approval count. The approval channel records a
// single operator confirmation and cannot authenticate distinct approvers,
// so a configured count above 1 would display an enforcement the server
// cannot perform (GLM-10).
func parseV2Approvals(path string, n *yaml.Node) (int, error) {
	if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!int" {
		return 0, v2Errorf(path, "must be an unquoted integer (0 or 1), got %s", v2Describe(n))
	}
	v, err := strconv.Atoi(n.Value)
	if err != nil {
		return 0, v2Errorf(path, "must be an unquoted integer (0 or 1)")
	}
	if v < 0 {
		return 0, v2Errorf(path, "must be >= 0")
	}
	if v > 1 {
		return 0, v2Errorf(path, "%d exceeds the supported maximum of 1: the approval channel cannot yet authenticate distinct approvers", v)
	}
	return v, nil
}

// parseV2Targets resolves one targets section against the inherited rule.
func parseV2Targets(path string, n *yaml.Node, inherited V2Targets) (*V2Targets, error) {
	tf, err := v2Fields(path, n, 5, map[string]struct{}{"default": {}, "allowed": {}, "releaseTarget": {}})
	if err != nil {
		return nil, err
	}
	t := inherited
	if n, ok := tf["default"]; ok {
		v, err := v2String(path+".default", n)
		if err != nil {
			return nil, err
		}
		if err := v2CheckBranch(path+".default", v); err != nil {
			return nil, err
		}
		t.Default, t.DefaultSource = v, SourceProject
	}
	if n, ok := tf["allowed"]; ok {
		allowed, err := v2StringList(path+".allowed", n)
		if err != nil {
			return nil, err
		}
		if len(allowed) == 0 {
			return nil, v2Errorf(path+".allowed",
				"must not be an empty list; deny the project with operations: [] or remove it from the policy map")
		}
		for _, b := range allowed {
			if err := v2CheckBranch(path+".allowed", b); err != nil {
				return nil, err
			}
		}
		t.Allowed, t.AllowedSource = allowed, SourceProject
	}
	if !contains(t.Allowed, t.Default) {
		return nil, v2Errorf(path+".allowed",
			"must list the default target %q; add it or set targets.default to a listed branch", t.Default)
	}
	if n, ok := tf["releaseTarget"]; ok {
		v, err := v2String(path+".releaseTarget", n)
		if err != nil {
			return nil, err
		}
		if err := v2CheckBranch(path+".releaseTarget", v); err != nil {
			return nil, err
		}
		if !contains(t.Allowed, v) {
			return nil, v2Errorf(path+".releaseTarget",
				"%q is not in the allowed targets %v; add it to targets.allowed", v, t.Allowed)
		}
		t.ReleaseTarget, t.ReleaseTargetSource = v, SourceProject
	}
	return &t, nil
}

// validateV2Connection reuses the existing origin trust rules: HTTPS only, no
// embedded credentials, query, fragment or deployment subpath, plus the v1
// pathPrefix and proxy rules.
func validateV2Connection(c *V2Connection) error {
	u, err := url.Parse(c.GitlabURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return v2Errorf("connection.gitlabUrl", "must be an https URL, got %q", c.GitlabURL)
	}
	if u.User != nil {
		// The URL may carry a credential value; never echo it.
		return v2Errorf("connection.gitlabUrl",
			"must not embed credentials; credentials come from the profile's credential source")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return v2Errorf("connection.gitlabUrl", "must not carry query or fragment, got %q", c.GitlabURL)
	}
	if u.Path != "" && u.Path != "/" {
		return v2Errorf("connection.gitlabUrl",
			"must not carry a deployment subpath; move it to connection.pathPrefix")
	}
	if c.PathPrefix != "" && (!strings.HasPrefix(c.PathPrefix, "/") || strings.HasSuffix(c.PathPrefix, "/")) {
		return v2Errorf("connection.pathPrefix", "must start with / and not end with /")
	}
	if c.Proxy != "" && !strings.HasPrefix(c.Proxy, "http://") {
		return v2Errorf("connection.proxy", "must be an http:// URL, got %q", c.Proxy)
	}
	return nil
}

// validateV2RepoPath applies the existing repository-relative path rule to
// workflow references (same shape as the v1 MR template validation).
func validateV2RepoPath(path, value string) error {
	if !templateRe.MatchString(value) || strings.Contains(value, "..") || strings.HasPrefix(value, "/") {
		return v2Errorf(path, "invalid repository-relative path %q; use a path like workflow/review.md without \"..\" or a leading slash", value)
	}
	return nil
}

// v2CheckBranch applies the existing ref validation; v2 introduces no second
// branch syntax.
func v2CheckBranch(path, branch string) error {
	if !branchRe.MatchString(branch) || strings.Contains(branch, "..") || strings.HasSuffix(branch, "/") {
		return v2Errorf(path, "invalid branch name %q; use a Git ref without wildcards, \"..\" or a trailing slash", branch)
	}
	return nil
}

// v2Revision digests the effective v2 policy. Canonical JSON over sorted
// sets keeps the revision stable across comments, key order, formatting and
// equivalent list order; semantic changes move it. The policy2- prefix keeps
// v2 revisions distinct from hashes of the retired v1 format by construction.
func v2Revision(e *V2Effective) (string, error) {
	type revProject struct {
		ID                string   `json:"id"`
		Operations        []string `json:"operations"`
		RequiredApprovals int      `json:"requiredApprovals"`
		DefaultTarget     string   `json:"defaultTarget"`
		AllowedTargets    []string `json:"allowedTargets"`
		ReleaseTarget     string   `json:"releaseTarget,omitempty"`
		MRTemplate        string   `json:"mrTemplate,omitempty"`
		MRTemplateRef     string   `json:"mrTemplateRef,omitempty"`
	}
	payload := struct {
		Schema       int          `json:"schema"`
		Profile      string       `json:"profile"`
		GitlabURL    string       `json:"gitlabUrl"`
		PathPrefix   string       `json:"pathPrefix,omitempty"`
		CACert       string       `json:"caCertificate,omitempty"`
		Proxy        string       `json:"proxy,omitempty"`
		ReviewPrompt string       `json:"reviewPrompt,omitempty"`
		Projects     []revProject `json:"projects"`
	}{
		Schema:       SupportedSchemaVersionV2,
		Profile:      string(e.Profile),
		GitlabURL:    e.Connection.GitlabURL,
		PathPrefix:   e.Connection.PathPrefix,
		CACert:       e.Connection.CACertificate,
		Proxy:        e.Connection.Proxy,
		ReviewPrompt: e.Workflow.ReviewPrompt,
	}
	for _, p := range e.Projects {
		payload.Projects = append(payload.Projects, revProject{
			ID:                p.ID,
			Operations:        operationNames(p.Operations),
			RequiredApprovals: p.RequiredApprovals,
			DefaultTarget:     p.Targets.Default,
			AllowedTargets:    sortedCopy(p.Targets.Allowed),
			ReleaseTarget:     p.Targets.ReleaseTarget,
			MRTemplate:        p.MRTemplate,
			MRTemplateRef:     p.MRTemplateRef,
		})
	}
	buf, err := json.Marshal(&payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(buf)
	return "policy2-" + hex.EncodeToString(sum[:8]), nil
}

// --- strict node-walking helpers -----------------------------------------

type v2Pair struct {
	Key   string
	Value *yaml.Node
}

// v2Errorf formats a path-specific error with the config prefix.
func v2Errorf(path, format string, args ...any) error {
	return fmt.Errorf("config: %s: %s", path, fmt.Sprintf(format, args...))
}

func v2AliasError(path string) error {
	return v2Errorf(path, "uses a YAML alias; aliases are not part of schema v2, write the value out in full")
}

// v2Describe names an unexpected node for diagnostics.
func v2Describe(n *yaml.Node) string {
	if n.Kind == yaml.AliasNode {
		return "an alias"
	}
	switch n.Kind {
	case yaml.MappingNode:
		return "a mapping"
	case yaml.SequenceNode:
		return "a sequence"
	case yaml.ScalarNode:
		return fmt.Sprintf("a scalar with tag %s", n.ShortTag())
	default:
		return "an unnamed node"
	}
}

// v2Depth guards the walker recursion.
func v2Depth(depth int) error {
	if depth > maxSchemaDepth {
		return errors.New("config: configuration nests too deeply")
	}
	return nil
}

// v2Pairs checks n is a string-keyed mapping and returns its entries in file
// order, rejecting aliases, merge keys, non-string keys and duplicate keys.
func v2Pairs(path string, n *yaml.Node, depth int) ([]v2Pair, error) {
	if err := v2Depth(depth); err != nil {
		return nil, err
	}
	if n.Kind == yaml.AliasNode {
		return nil, v2AliasError(path)
	}
	if n.Kind != yaml.MappingNode {
		if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null" {
			return nil, v2Errorf(path, "must not be null; omit the key or provide the section")
		}
		return nil, v2Errorf(path, "must be a mapping, got %s", v2Describe(n))
	}
	seen := make(map[string]bool, len(n.Content)/2)
	pairs := make([]v2Pair, 0, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.ShortTag() == "!!merge" {
			return nil, v2Errorf(path, "uses a YAML merge key (\"<<\"); merge keys are not part of schema v2, write the fields out in full")
		}
		if k.Kind != yaml.ScalarNode || k.ShortTag() != "!!str" {
			return nil, v2Errorf(path, "mapping keys must be plain strings, got %s", v2Describe(k))
		}
		if seen[k.Value] {
			return nil, v2Errorf(path, "repeats key %q; keep one entry per key", k.Value)
		}
		seen[k.Value] = true
		pairs = append(pairs, v2Pair{Key: k.Value, Value: v})
	}
	return pairs, nil
}

// v2Fields walks a mapping with a fixed field set, rejecting unknown keys.
func v2Fields(path string, n *yaml.Node, depth int, allowed map[string]struct{}) (map[string]*yaml.Node, error) {
	pairs, err := v2Pairs(path, n, depth)
	if err != nil {
		return nil, err
	}
	fields := make(map[string]*yaml.Node, len(pairs))
	for _, p := range pairs {
		if _, ok := allowed[p.Key]; !ok {
			return nil, v2Errorf(joinField(path, p.Key), "unknown key; remove it (schema v2 fields here: %v)", sortedNames(allowed))
		}
		fields[p.Key] = p.Value
	}
	return fields, nil
}

// v2String reads one string field. Explicit nulls and empty strings are
// rejected: omission is the only way to leave an optional field unset.
func v2String(path string, n *yaml.Node) (string, error) {
	if n.Kind == yaml.AliasNode {
		return "", v2AliasError(path)
	}
	if n.Kind != yaml.ScalarNode {
		return "", v2Errorf(path, "must be a string, got %s", v2Describe(n))
	}
	switch n.ShortTag() {
	case "!!str":
		if n.Value == "" {
			return "", v2Errorf(path, "must not be empty; omit the key instead")
		}
		return n.Value, nil
	case "!!null":
		return "", v2Errorf(path, "must not be null; set a value or omit the key")
	default:
		return "", v2Errorf(path, "must be a string, got %s", v2Describe(n))
	}
}

// v2StringList reads one list-of-strings field.
func v2StringList(path string, n *yaml.Node) ([]string, error) {
	if n.Kind == yaml.AliasNode {
		return nil, v2AliasError(path)
	}
	if n.Kind != yaml.SequenceNode {
		if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null" {
			return nil, v2Errorf(path, "must not be null; write an explicit list or omit the key")
		}
		return nil, v2Errorf(path, "must be a list of strings, got %s", v2Describe(n))
	}
	values := make([]string, 0, len(n.Content))
	seen := make(map[string]bool, len(n.Content))
	for _, item := range n.Content {
		if item.Kind == yaml.AliasNode {
			return nil, v2AliasError(path)
		}
		if item.Kind != yaml.ScalarNode || item.ShortTag() != "!!str" {
			return nil, v2Errorf(path, "must be a list of strings, got item %s", v2Describe(item))
		}
		if item.Value == "" {
			return nil, v2Errorf(path, "must not contain empty values")
		}
		if seen[item.Value] {
			return nil, v2Errorf(path, "repeats %q; keep one entry per value", item.Value)
		}
		seen[item.Value] = true
		values = append(values, item.Value)
	}
	return values, nil
}

func joinField(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

func sortedNames(set map[string]struct{}) []string {
	names := make([]string, 0, len(set))
	for k := range set {
		names = append(names, k)
	}
	sortStrings(names)
	return names
}

func operationNames(ops []Operation) []string {
	names := make([]string, len(ops))
	for i, op := range ops {
		names[i] = string(op)
	}
	sortStrings(names)
	return names
}

func sortedOperations(ops []Operation) []Operation {
	out := append([]Operation{}, ops...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func sortedCopy(ss []string) []string {
	out := append([]string{}, ss...)
	sortStrings(out)
	return out
}
