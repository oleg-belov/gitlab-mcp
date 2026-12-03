// Schema v2 — the single organization policy format (CFG-01/CFG-02).
//
// v2 makes omission, inheritance, explicit denial and unsupported operations
// distinguishable. The file names a launch profile that fixes the transport
// and the credential source; the parser accepts every operation name, and
// each launch entry point refuses a policy whose operations do not match
// what that entry point can enforce — a mismatched file is rejected, never
// guessed into another launch mode. Credential values never live in the
// file: connection.tokenEnv only names the environment variable that
// carries the GitLab token, and the local profiles keep it unset in favor
// of their launcher and gateway paths.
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

// maxConfigBytes bounds one configuration file. Policy files are small; the
// bound keeps a mistaken or hostile input from being parsed at all.
const maxConfigBytes = 256 << 10 // 256 KiB

// maxSchemaDepth bounds the node-walk recursion. The schema nests at most a
// handful of levels; the guard keeps the walker safe if the schema ever
// grows a recursive section.
const maxSchemaDepth = 64

// Field sets for every mapping section. The walker and the JSON Schema under
// docs/config share them: docs/config/config.schema.json must name exactly
// these keys per section, which TestPolicySchemaMatchesParser enforces.
var (
	topLevelKeys = map[string]struct{}{
		"schemaVersion": {}, "profile": {}, "connection": {}, "policy": {}, "workflow": {},
	}
	connectionKeys = map[string]struct{}{
		"gitlabUrl": {}, "pathPrefix": {}, "caCertificate": {}, "proxy": {}, "tokenEnv": {},
	}
	policyKeys = map[string]struct{}{
		"defaults": {}, "projects": {},
	}
	defaultsKeys = map[string]struct{}{
		"operations": {}, "requiredApprovals": {}, "targets": {},
	}
	defaultsTargetsKeys = map[string]struct{}{
		"default": {}, "allowed": {},
	}
	projectKeys = map[string]struct{}{
		"operations": {}, "requiredApprovals": {}, "targets": {},
	}
	projectTargetsKeys = map[string]struct{}{
		"default": {}, "allowed": {}, "releaseTarget": {},
	}
	workflowKeys = map[string]struct{}{
		"reviewPrompt": {}, "projects": {},
	}
	workflowProjectKeys = map[string]struct{}{
		"mrTemplate": {}, "mrTemplateRef": {},
	}
)

// V1MigrationHint is the actionable migration path from the retired v1
// layout, which this release still parses for migration (v1.go) but no
// longer accepts as the canonical format. Diagnostics and the CLI deprecation
// note carry it so the move to schema 2 stays a deliberate, complete edit.
const V1MigrationHint = "schemaVersion 1 is deprecated; schema 2 is the canonical format this release writes and qualifies (version 1 stays readable for migration). " +
	"Migrate: set schemaVersion: 2 and add a profile (stdio, local-review or shared-review); " +
	"move gitlab.* to connection.* with origin renamed to gitlabUrl; " +
	"move defaults.integrationBranch to policy.defaults.targets.default (dropping it silently targets main); " +
	"turn the projects list into a map keyed by exact project path; " +
	"rename permittedOperations to operations and targets.permitted to targets.allowed; " +
	"move templates.mrTemplate/mrTemplateRef to workflow.projects.<id>"

// Profile is a launch profile. The profile fixes the transport and the
// credential source; an omitted credential field is never a mode switch, and
// a policy on a mismatched entry point is refused rather than guessed.
type Profile string

const (
	// ProfileStdio launches the direct stdio server: the credential is read
	// at startup from the environment variable named by
	// connection.tokenEnv, and staged writes require the operator's
	// double-opt-in launch flags.
	ProfileStdio Profile = "stdio"
	// ProfileLocalReview launches through the local macOS Keychain review
	// launcher, which supplies a credential to its read-only backend. The
	// policy parser never reads Keychain.
	ProfileLocalReview Profile = "local-review"
	// ProfileSharedReview launches through the authenticated shared HTTPS
	// gateway, which supplies each request's GitLab credential.
	ProfileSharedReview Profile = "shared-review"
)

// CredentialSource names where the GitLab credential comes from under the
// profile, for redacted diagnostics. It never carries a credential value.
func (p Profile) CredentialSource() string {
	switch p {
	case ProfileSharedReview:
		return "gateway: per-user GitLab credential"
	case ProfileLocalReview:
		return "local launcher credential"
	default:
		return "environment variable named by connection.tokenEnv"
	}
}

// Source records where an effective setting came from: the built-in
// ceiling, the organization defaults, or an explicit project override.
// Diagnostics use it to answer "why does this apply".
type Source string

const (
	// SourceBuiltin marks a setting resolved from the built-in ceiling
	// because neither the defaults nor the project set it.
	SourceBuiltin Source = "builtin"
	// SourceDefaults marks a setting resolved from policy.defaults.
	SourceDefaults Source = "defaults"
	// SourceProject marks a setting explicitly set on one project.
	SourceProject Source = "project"
)

// Connection is the resolved connection section. The URL carries no
// deployment subpath (use PathPrefix), no credentials, and no query or
// fragment; TLS launch credentials stay outside the policy file. TokenEnv
// only names the environment variable carrying the GitLab token — the value
// is loaded separately at serve time and never logged.
type Connection struct {
	GitlabURL     string
	PathPrefix    string
	CACertificate string
	Proxy         string
	TokenEnv      string
}

// Targets is one resolved target rule. Allowed lists the exact branches a
// request may select; it is operator-authored policy, not a request-time
// override and not a way around GitLab permissions. ReleaseTarget is the
// active release branch for fix-classified work.
type Targets struct {
	Default             string
	Allowed             []string
	ReleaseTarget       string
	DefaultSource       Source
	AllowedSource       Source
	ReleaseTargetSource Source
}

// ProjectRules is the effective rule set for one allowlisted project.
type ProjectRules struct {
	ID                string
	Operations        []Operation // sorted; empty means every operation is denied
	OperationsSource  Source
	RequiredApprovals int
	ApprovalsSource   Source
	Targets           Targets
	MRTemplate        string
	MRTemplateRef     string
}

// Allows reports whether the resolved policy permits op for the project.
// An explicit empty operations list denies every operation, and an
// unlisted project has no rules at all.
func (p *ProjectRules) Allows(op Operation) bool {
	return containsOp(p.Operations, op)
}

// Workflow carries the resolved workflow presentation settings. Workflow
// settings can affect presentation, never permissions.
type Workflow struct {
	ReviewPrompt string
}

// Effective is the resolved policy: the built-in ceiling, the config
// defaults and the project overrides applied and validated. The revision
// digests the effective rules; approvals and diagnostics bind to it, so a
// policy change invalidates outstanding approvals. Approval records never
// cross schema, profile or runtime boundaries.
type Effective struct {
	SchemaVersion    int
	Profile          Profile
	CredentialSource string
	Connection       Connection
	Workflow         Workflow
	Projects         []ProjectRules // sorted by ID; empty means no project access
	Revision         string
}

// ProjectRules returns the effective rules for a project, or nil when the
// project is not listed. Omission from the policy map is never a grant.
func (e *Effective) ProjectRules(id string) *ProjectRules {
	for i := range e.Projects {
		if e.Projects[i].ID == id {
			return &e.Projects[i]
		}
	}
	return nil
}

// ResolveTarget picks the target for a request, enforcing the resolved
// allowed list. An empty request resolves the project's default target.
func (e *Effective) ResolveTarget(projectID, requested string) (string, error) {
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

// Parse decodes and validates raw organization policy bytes without any
// GitLab access, so it can run as a preflight command.
func Parse(raw []byte) (*Effective, error) {
	return parse(raw)
}

// Load reads the file at path and parses it.
func Load(path string) (*Effective, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // path comes from the operator flag
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return Parse(raw)
}

// parse decodes and validates raw bytes against the strict contract and
// resolves them into the normalized model.
func parse(raw []byte) (*Effective, error) {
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
	// The version gate runs before the field walk: a retired-format file is
	// dispatched to its own parser instead of an unknown-key error.
	version, err := schemaVersion(topLevelValue(root, "schemaVersion"))
	if err != nil {
		return nil, err
	}
	if version == v1SchemaVersion {
		return parseV1(raw)
	}

	fields, err := mappingFields("", root, 1, topLevelKeys)
	if err != nil {
		return nil, err
	}

	e := &Effective{SchemaVersion: SupportedSchemaVersion}

	// profile: required, chooses transport and credential source.
	pn, ok := fields["profile"]
	if !ok {
		return nil, pathErrorf("profile", "is required; set profile: stdio, local-review or shared-review")
	}
	profileStr, err := stringField("profile", pn)
	if err != nil {
		return nil, err
	}
	switch profile := Profile(profileStr); profile {
	case ProfileStdio, ProfileLocalReview, ProfileSharedReview:
		e.Profile = profile
	default:
		return nil, pathErrorf("profile", "must be stdio, local-review or shared-review, got %q", profileStr)
	}
	e.CredentialSource = e.Profile.CredentialSource()

	// connection: required; reuses the existing origin trust boundary.
	cn, ok := fields["connection"]
	if !ok {
		return nil, pathErrorf("connection", "is required; add connection.gitlabUrl")
	}
	cf, err := mappingFields("connection", cn, 2, connectionKeys)
	if err != nil {
		return nil, err
	}
	gun, ok := cf["gitlabUrl"]
	if !ok {
		return nil, pathErrorf("connection.gitlabUrl", "is required; set the HTTPS origin of the self-managed GitLab")
	}
	conn := Connection{}
	if conn.GitlabURL, err = stringField("connection.gitlabUrl", gun); err != nil {
		return nil, err
	}
	if n, ok := cf["pathPrefix"]; ok {
		if conn.PathPrefix, err = stringField("connection.pathPrefix", n); err != nil {
			return nil, err
		}
	}
	if n, ok := cf["caCertificate"]; ok {
		if conn.CACertificate, err = stringField("connection.caCertificate", n); err != nil {
			return nil, err
		}
	}
	if n, ok := cf["proxy"]; ok {
		if conn.Proxy, err = stringField("connection.proxy", n); err != nil {
			return nil, err
		}
	}
	if n, ok := cf["tokenEnv"]; ok {
		if conn.TokenEnv, err = stringField("connection.tokenEnv", n); err != nil {
			return nil, err
		}
		if !envVarRe.MatchString(conn.TokenEnv) {
			return nil, pathErrorf("connection.tokenEnv",
				"must be an environment variable name (A-Z0-9_); the value itself never appears here")
		}
	}
	if err := validateConnection(&conn); err != nil {
		return nil, err
	}
	if e.Profile == ProfileSharedReview && conn.TokenEnv != "" {
		// The shared backend serves every request with the gateway-supplied
		// per-user credential; a configured service credential here would
		// silently replace the caller's identity (or lie in doctor's report).
		return nil, pathErrorf("connection.tokenEnv",
			"is not accepted with profile shared-review; the gateway supplies a per-user GitLab credential (remove tokenEnv or use profile stdio)")
	}
	e.Connection = conn

	// policy: optional; omitted or empty projects permit no project access.
	defaults := builtinDefaults()
	var projectsNode *yaml.Node
	if pn, ok := fields["policy"]; ok {
		pf, err := mappingFields("policy", pn, 2, policyKeys)
		if err != nil {
			return nil, err
		}
		if dn, ok := pf["defaults"]; ok {
			d, err := parseDefaults(dn)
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
	var wfProjects []mappingPair
	if wn, ok := fields["workflow"]; ok {
		wf, err := mappingFields("workflow", wn, 2, workflowKeys)
		if err != nil {
			return nil, err
		}
		if n, ok := wf["reviewPrompt"]; ok {
			if e.Workflow.ReviewPrompt, err = stringField("workflow.reviewPrompt", n); err != nil {
				return nil, err
			}
			if err := validateRepoPath("workflow.reviewPrompt", e.Workflow.ReviewPrompt); err != nil {
				return nil, err
			}
		}
		if n, ok := wf["projects"]; ok {
			if wfProjects, err = mappingPairs("workflow.projects", n, 3); err != nil {
				return nil, err
			}
		}
	}

	// projects: map keyed by exact project path; an entry of {} inherits the
	// resolved defaults and omission from the map is never a grant.
	projects := map[string]*ProjectRules{}
	if projectsNode != nil {
		pairs, err := mappingPairs("policy.projects", projectsNode, 3)
		if err != nil {
			return nil, err
		}
		for _, pair := range pairs {
			id := pair.Key
			path := "policy.projects." + id
			if !projectRe.MatchString(id) {
				return nil, pathErrorf(path, "invalid project path; use the exact \"group/project\" path (patterns and wildcards are not part of the schema)")
			}
			pf, err := mappingFields(path, pair.Value, 4, projectKeys)
			if err != nil {
				return nil, err
			}
			rules := ProjectRules{ID: id}
			if n, ok := pf["operations"]; ok {
				ops, err := parseOperations(path+".operations", n, defaults.ops, defaults.opsSrc)
				if err != nil {
					return nil, err
				}
				rules.Operations, rules.OperationsSource = ops, SourceProject
			} else {
				rules.Operations, rules.OperationsSource = defaults.ops, defaults.opsSrc
			}
			if n, ok := pf["requiredApprovals"]; ok {
				if rules.RequiredApprovals, err = parseApprovals(path+".requiredApprovals", n); err != nil {
					return nil, err
				}
				// A project may not lower the organization floor.
				if rules.RequiredApprovals < defaults.approvals {
					return nil, pathErrorf(path+".requiredApprovals",
						"%d lowers the organization approval floor of %d; approvals may only increase",
						rules.RequiredApprovals, defaults.approvals)
				}
				rules.ApprovalsSource = SourceProject
			} else {
				rules.RequiredApprovals, rules.ApprovalsSource = defaults.approvals, defaults.approvalsSrc
			}
			targets := defaults.targets
			if tn, ok := pf["targets"]; ok {
				t, err := parseTargets(path+".targets", tn, targets)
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
			return nil, pathErrorf(path, "names a project that is not in policy.projects; add the project to the policy map or remove the workflow entry")
		}
		tf, err := mappingFields(path, pair.Value, 4, workflowProjectKeys)
		if err != nil {
			return nil, err
		}
		if n, ok := tf["mrTemplate"]; ok {
			v, err := stringField(path+".mrTemplate", n)
			if err != nil {
				return nil, err
			}
			if err := validateRepoPath(path+".mrTemplate", v); err != nil {
				return nil, err
			}
			projects[id].MRTemplate = v
		}
		if n, ok := tf["mrTemplateRef"]; ok {
			v, err := stringField(path+".mrTemplateRef", n)
			if err != nil {
				return nil, err
			}
			if err := checkBranch(path+".mrTemplateRef", v); err != nil {
				return nil, err
			}
			projects[id].MRTemplateRef = v
		}
	}

	for _, rules := range projects {
		e.Projects = append(e.Projects, *rules)
	}
	sort.Slice(e.Projects, func(i, j int) bool { return e.Projects[i].ID < e.Projects[j].ID })

	rev, err := computeRevision(e)
	if err != nil {
		return nil, fmt.Errorf("config: revision: %w", err)
	}
	e.Revision = rev
	return e, nil
}

// schemaVersion reads the unquoted schemaVersion integer and decides the
// parser: 1 dispatches to the retired-layout parser (v1.go), 2 continues the
// v2 field walk, anything else is rejected without guessing.
func schemaVersion(n *yaml.Node) (int, error) {
	if n == nil {
		return 0, pathErrorf("schemaVersion", "is required; set the unquoted integer %d", SupportedSchemaVersion)
	}
	if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!int" {
		return 0, pathErrorf("schemaVersion", "must be the unquoted integer %d, got %s", SupportedSchemaVersion, describeNode(n))
	}
	v, err := strconv.Atoi(n.Value)
	if err != nil {
		return 0, pathErrorf("schemaVersion", "must be the unquoted integer %d", SupportedSchemaVersion)
	}
	if v != SupportedSchemaVersion && v != v1SchemaVersion {
		return 0, fmt.Errorf("config: unsupported schemaVersion %d (supported: %d)", v, SupportedSchemaVersion)
	}
	return v, nil
}

// topLevelValue returns the value node of the first mapping entry with the
// given key, or nil. It is used before the full field walk.
func topLevelValue(root *yaml.Node, key string) *yaml.Node {
	if root == nil || root.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		k := root.Content[i]
		if k.Kind == yaml.ScalarNode && k.ShortTag() == "!!str" && k.Value == key {
			return root.Content[i+1]
		}
	}
	return nil
}

// resolvedDefaults is the defaults section after resolution.
type resolvedDefaults struct {
	ops          []Operation
	opsSrc       Source
	approvals    int
	approvalsSrc Source
	targets      Targets // Allowed nil until derived from the resolved default
}

// builtinDefaults is the built-in resolution before any config applies.
func builtinDefaults() resolvedDefaults {
	return resolvedDefaults{
		ops:          []Operation{OpRead},
		opsSrc:       SourceBuiltin,
		approvals:    0,
		approvalsSrc: SourceBuiltin,
		targets:      Targets{Default: "main", DefaultSource: SourceBuiltin},
	}
}

// parseDefaults resolves the defaults section.
func parseDefaults(n *yaml.Node) (*resolvedDefaults, error) {
	df, err := mappingFields("policy.defaults", n, 3, defaultsKeys)
	if err != nil {
		return nil, err
	}
	d := builtinDefaults()
	if on, ok := df["operations"]; ok {
		ops, err := parseOperations("policy.defaults.operations", on, nil, SourceBuiltin)
		if err != nil {
			return nil, err
		}
		d.ops, d.opsSrc = ops, SourceDefaults
	}
	if an, ok := df["requiredApprovals"]; ok {
		if d.approvals, err = parseApprovals("policy.defaults.requiredApprovals", an); err != nil {
			return nil, err
		}
		d.approvalsSrc = SourceDefaults
	}
	if tn, ok := df["targets"]; ok {
		tf, err := mappingFields("policy.defaults.targets", tn, 4, defaultsTargetsKeys)
		if err != nil {
			return nil, err
		}
		if n, ok := tf["default"]; ok {
			v, err := stringField("policy.defaults.targets.default", n)
			if err != nil {
				return nil, err
			}
			if err := checkBranch("policy.defaults.targets.default", v); err != nil {
				return nil, err
			}
			d.targets.Default, d.targets.DefaultSource = v, SourceDefaults
		}
		if n, ok := tf["allowed"]; ok {
			allowed, err := stringListField("policy.defaults.targets.allowed", n)
			if err != nil {
				return nil, err
			}
			if len(allowed) == 0 {
				return nil, pathErrorf("policy.defaults.targets.allowed",
					"must not be an empty list; disable project access through operations or remove the projects")
			}
			for _, b := range allowed {
				if err := checkBranch("policy.defaults.targets.allowed", b); err != nil {
					return nil, err
				}
			}
			if !contains(allowed, d.targets.Default) {
				return nil, pathErrorf("policy.defaults.targets.allowed",
					"must list the default target %q; add it or change targets.default", d.targets.Default)
			}
			d.targets.Allowed, d.targets.AllowedSource = allowed, SourceDefaults
		}
	}
	return &d, nil
}

// parseOperations validates an operations list and, for projects, the
// organization default. Every operation name is accepted here; the launch
// entry points refuse policies their transport cannot honor. An explicit
// empty list denies all operations.
func parseOperations(path string, n *yaml.Node, ceiling []Operation, ceilingSrc Source) ([]Operation, error) {
	list, err := stringListField(path, n)
	if err != nil {
		return nil, err
	}
	ops := make([]Operation, 0, len(list))
	seen := map[Operation]bool{}
	for _, raw := range list {
		op := Operation(raw)
		if !validOperation(op) {
			return nil, pathErrorf(path, "unknown operation %q (recognized names: %v)", raw, AllOperations)
		}
		if seen[op] {
			return nil, pathErrorf(path, "repeats operation %q; keep one entry", raw)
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
				return nil, pathErrorf(path, "%s is not in the organization operations %v (from %s); a project can only narrow the defaults",
					op, operationNames(ceiling), ceilingSrc)
			}
		}
	}
	return ops, nil
}

// parseApprovals reads one approval count. The approval channel records a
// single operator confirmation and cannot authenticate distinct approvers,
// so a configured count above 1 would display an enforcement the server
// cannot perform (GLM-10).
func parseApprovals(path string, n *yaml.Node) (int, error) {
	if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!int" {
		return 0, pathErrorf(path, "must be an unquoted integer (0 or 1), got %s", describeNode(n))
	}
	v, err := strconv.Atoi(n.Value)
	if err != nil {
		return 0, pathErrorf(path, "must be an unquoted integer (0 or 1)")
	}
	if v < 0 {
		return 0, pathErrorf(path, "must be >= 0")
	}
	if v > 1 {
		return 0, pathErrorf(path, "%d exceeds the supported maximum of 1: the approval channel cannot yet authenticate distinct approvers", v)
	}
	return v, nil
}

// parseTargets resolves one targets section against the inherited rule.
func parseTargets(path string, n *yaml.Node, inherited Targets) (*Targets, error) {
	tf, err := mappingFields(path, n, 5, projectTargetsKeys)
	if err != nil {
		return nil, err
	}
	t := inherited
	if n, ok := tf["default"]; ok {
		v, err := stringField(path+".default", n)
		if err != nil {
			return nil, err
		}
		if err := checkBranch(path+".default", v); err != nil {
			return nil, err
		}
		t.Default, t.DefaultSource = v, SourceProject
	}
	if n, ok := tf["allowed"]; ok {
		allowed, err := stringListField(path+".allowed", n)
		if err != nil {
			return nil, err
		}
		if len(allowed) == 0 {
			return nil, pathErrorf(path+".allowed",
				"must not be an empty list; deny the project with operations: [] or remove it from the policy map")
		}
		for _, b := range allowed {
			if err := checkBranch(path+".allowed", b); err != nil {
				return nil, err
			}
		}
		t.Allowed, t.AllowedSource = allowed, SourceProject
	}
	if !contains(t.Allowed, t.Default) {
		return nil, pathErrorf(path+".allowed",
			"must list the default target %q; add it or set targets.default to a listed branch", t.Default)
	}
	if n, ok := tf["releaseTarget"]; ok {
		v, err := stringField(path+".releaseTarget", n)
		if err != nil {
			return nil, err
		}
		if err := checkBranch(path+".releaseTarget", v); err != nil {
			return nil, err
		}
		if !contains(t.Allowed, v) {
			return nil, pathErrorf(path+".releaseTarget",
				"%q is not in the allowed targets %v; add it to targets.allowed", v, t.Allowed)
		}
		t.ReleaseTarget, t.ReleaseTargetSource = v, SourceProject
	}
	return &t, nil
}

// validateConnection reuses the existing origin trust rules: HTTPS only, no
// embedded credentials, query, fragment or deployment subpath, plus the
// pathPrefix and proxy rules.
func validateConnection(c *Connection) error {
	u, err := url.Parse(c.GitlabURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return pathErrorf("connection.gitlabUrl", "must be an https URL, got %q", c.GitlabURL)
	}
	if u.User != nil {
		// The URL may carry a credential value; never echo it.
		return pathErrorf("connection.gitlabUrl",
			"must not embed credentials; credentials come from the profile's credential source")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return pathErrorf("connection.gitlabUrl", "must not carry query or fragment, got %q", c.GitlabURL)
	}
	if u.Path != "" && u.Path != "/" {
		return pathErrorf("connection.gitlabUrl",
			"must not carry a deployment subpath; move it to connection.pathPrefix")
	}
	if c.PathPrefix != "" && (!strings.HasPrefix(c.PathPrefix, "/") || strings.HasSuffix(c.PathPrefix, "/")) {
		return pathErrorf("connection.pathPrefix", "must start with / and not end with /")
	}
	if c.Proxy != "" && !strings.HasPrefix(c.Proxy, "http://") {
		return pathErrorf("connection.proxy", "must be an http:// URL, got %q", c.Proxy)
	}
	return nil
}

// validateRepoPath applies the existing repository-relative path rule to
// workflow references (same shape as the MR template validation).
func validateRepoPath(path, value string) error {
	if !templateRe.MatchString(value) || strings.Contains(value, "..") || strings.HasPrefix(value, "/") {
		return pathErrorf(path, "invalid repository-relative path %q; use a path like workflow/review.md without \"..\" or a leading slash", value)
	}
	return nil
}

// checkBranch applies the existing ref validation; the schema introduces no
// second branch syntax.
func checkBranch(path, branch string) error {
	if !branchRe.MatchString(branch) || strings.Contains(branch, "..") || strings.HasSuffix(branch, "/") {
		return pathErrorf(path, "invalid branch name %q; use a Git ref without wildcards, \"..\" or a trailing slash", branch)
	}
	return nil
}

// computeRevision digests the effective policy. Canonical JSON over sorted
// sets keeps the revision stable across comments, key order, formatting and
// equivalent list order; semantic changes move it. The policy2- prefix keeps
// revisions distinct from hashes of the retired v1 format by construction.
func computeRevision(e *Effective) (string, error) {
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
		Schema:       SupportedSchemaVersion,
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

// Summary is a redacted, human- and machine-readable effective policy
// report. It contains no secret values: the token appears only as the
// environment variable name.
type Summary struct {
	SchemaVersion    int    `json:"schemaVersion"`
	Revision         string `json:"revision"`
	Profile          string `json:"profile"`
	CredentialSource string `json:"credentialSource"`
	GitlabOrigin     string `json:"gitlabOrigin"`
	PathPrefix       string `json:"pathPrefix,omitempty"`
	TokenEnv         string `json:"tokenEnv,omitempty"`
	TokenEnvSet      bool   `json:"tokenEnvSet"`
	ReviewPrompt     string `json:"reviewPrompt,omitempty"`
	// DeprecatedSchema marks a policy parsed from the retired schema 1
	// layout, which stays accepted for migration this release.
	DeprecatedSchema bool         `json:"deprecatedSchema,omitempty"`
	Projects         []ProjectSum `json:"projects"`
}

// ProjectSum is the redacted per-project view. Source fields carry the
// provenance of each effective rule: builtin, defaults or project.
type ProjectSum struct {
	ID                  string   `json:"id"`
	Operations          []string `json:"operations"`
	OperationsSource    Source   `json:"operationsSource"`
	RequiredApprovals   int      `json:"requiredApprovals"`
	ApprovalsSource     Source   `json:"approvalsSource"`
	DefaultTarget       string   `json:"defaultTarget"`
	DefaultTargetSource Source   `json:"defaultTargetSource"`
	AllowedTargets      []string `json:"allowedTargets"`
	AllowedTargetSource Source   `json:"allowedTargetSource"`
	ReleaseTarget       string   `json:"releaseTarget,omitempty"`
	ReleaseTargetSource Source   `json:"releaseTargetSource,omitempty"`
	MRTemplate          string   `json:"mrTemplate,omitempty"`
	MRTemplateRef       string   `json:"mrTemplateRef,omitempty"`
}

// Summarize renders the effective policy for operators. It reports whether
// the token environment variable is present, never its value.
func (e *Effective) Summarize() Summary {
	s := Summary{
		SchemaVersion:    e.SchemaVersion,
		Revision:         e.Revision,
		Profile:          string(e.Profile),
		CredentialSource: e.CredentialSource,
		GitlabOrigin:     e.Connection.GitlabURL,
		PathPrefix:       e.Connection.PathPrefix,
		TokenEnv:         e.Connection.TokenEnv,
		TokenEnvSet:      os.Getenv(e.Connection.TokenEnv) != "",
		ReviewPrompt:     e.Workflow.ReviewPrompt,
		DeprecatedSchema: e.LegacySchema(),
	}
	for _, p := range e.Projects {
		s.Projects = append(s.Projects, ProjectSum{
			ID:                  p.ID,
			Operations:          operationNames(p.Operations),
			OperationsSource:    p.OperationsSource,
			RequiredApprovals:   p.RequiredApprovals,
			ApprovalsSource:     p.ApprovalsSource,
			DefaultTarget:       p.Targets.Default,
			DefaultTargetSource: p.Targets.DefaultSource,
			AllowedTargets:      sortedCopy(p.Targets.Allowed),
			AllowedTargetSource: p.Targets.AllowedSource,
			ReleaseTarget:       p.Targets.ReleaseTarget,
			ReleaseTargetSource: p.Targets.ReleaseTargetSource,
			MRTemplate:          p.MRTemplate,
			MRTemplateRef:       p.MRTemplateRef,
		})
	}
	return s
}

// Render returns a human-readable, redacted multi-line report of the summary.
func (s Summary) Render() string {
	var b strings.Builder
	fmt.Fprintf(&b, "schema:           %d\n", s.SchemaVersion)
	fmt.Fprintf(&b, "policy revision:  %s\n", s.Revision)
	fmt.Fprintf(&b, "profile:          %s\n", s.Profile)
	fmt.Fprintf(&b, "credential:       %s\n", s.CredentialSource)
	fmt.Fprintf(&b, "gitlab origin:    %s\n", s.GitlabOrigin)
	if s.PathPrefix != "" {
		fmt.Fprintf(&b, "path prefix:      %s\n", s.PathPrefix)
	}
	if s.TokenEnv == "" {
		fmt.Fprintln(&b, "token:            none through this file (profile launcher or gateway supplies it)")
	} else {
		fmt.Fprintf(&b, "token:            env %s (set: %v)\n", s.TokenEnv, s.TokenEnvSet)
	}
	if s.ReviewPrompt != "" {
		fmt.Fprintf(&b, "review workflow:  %s\n", s.ReviewPrompt)
	}
	for _, p := range s.Projects {
		fmt.Fprintf(&b, "\nproject %s\n", p.ID)
		fmt.Fprintf(&b, "  default target:    %s\n", p.DefaultTarget)
		fmt.Fprintf(&b, "  allowed targets:   %v\n", p.AllowedTargets)
		if p.ReleaseTarget != "" {
			fmt.Fprintf(&b, "  release target:    %s\n", p.ReleaseTarget)
		}
		fmt.Fprintf(&b, "  operations:        %v\n", p.Operations)
		fmt.Fprintf(&b, "  approvals:         %d\n", p.RequiredApprovals)
		if p.MRTemplate != "" {
			ref := p.MRTemplateRef
			if ref == "" {
				ref = "(project default branch)"
			}
			fmt.Fprintf(&b, "  mr template:       %s @ %s\n", p.MRTemplate, ref)
		}
	}
	return b.String()
}

// --- strict node-walking helpers -----------------------------------------

type mappingPair struct {
	Key   string
	Value *yaml.Node
}

// pathErrorf formats a path-specific error with the config prefix.
func pathErrorf(path, format string, args ...any) error {
	return fmt.Errorf("config: %s: %s", path, fmt.Sprintf(format, args...))
}

func aliasError(path string) error {
	return pathErrorf(path, "uses a YAML alias; aliases are not part of the schema, write the value out in full")
}

// describeNode names an unexpected node for diagnostics.
func describeNode(n *yaml.Node) string {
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

// checkDepth guards the walker recursion.
func checkDepth(depth int) error {
	if depth > maxSchemaDepth {
		return errors.New("config: configuration nests too deeply")
	}
	return nil
}

// mappingPairs checks n is a string-keyed mapping and returns its entries in
// file order, rejecting aliases, merge keys, non-string keys and duplicate
// keys.
func mappingPairs(path string, n *yaml.Node, depth int) ([]mappingPair, error) {
	if err := checkDepth(depth); err != nil {
		return nil, err
	}
	if n.Kind == yaml.AliasNode {
		return nil, aliasError(path)
	}
	if n.Kind != yaml.MappingNode {
		if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null" {
			return nil, pathErrorf(path, "must not be null; omit the key or provide the section")
		}
		return nil, pathErrorf(path, "must be a mapping, got %s", describeNode(n))
	}
	seen := make(map[string]bool, len(n.Content)/2)
	pairs := make([]mappingPair, 0, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if k.ShortTag() == "!!merge" {
			return nil, pathErrorf(path, "uses a YAML merge key (\"<<\"); merge keys are not part of the schema, write the fields out in full")
		}
		if k.Kind != yaml.ScalarNode || k.ShortTag() != "!!str" {
			return nil, pathErrorf(path, "mapping keys must be plain strings, got %s", describeNode(k))
		}
		if seen[k.Value] {
			return nil, pathErrorf(path, "repeats key %q; keep one entry per key", k.Value)
		}
		seen[k.Value] = true
		pairs = append(pairs, mappingPair{Key: k.Value, Value: v})
	}
	return pairs, nil
}

// mappingFields walks a mapping with a fixed field set, rejecting unknown keys.
func mappingFields(path string, n *yaml.Node, depth int, allowed map[string]struct{}) (map[string]*yaml.Node, error) {
	pairs, err := mappingPairs(path, n, depth)
	if err != nil {
		return nil, err
	}
	fields := make(map[string]*yaml.Node, len(pairs))
	for _, p := range pairs {
		if _, ok := allowed[p.Key]; !ok {
			return nil, pathErrorf(joinField(path, p.Key), "unknown key; remove it (schema fields here: %v)", sortedNames(allowed))
		}
		fields[p.Key] = p.Value
	}
	return fields, nil
}

// stringField reads one string field. Explicit nulls and empty strings are
// rejected: omission is the only way to leave an optional field unset.
func stringField(path string, n *yaml.Node) (string, error) {
	if n.Kind == yaml.AliasNode {
		return "", aliasError(path)
	}
	if n.Kind != yaml.ScalarNode {
		return "", pathErrorf(path, "must be a string, got %s", describeNode(n))
	}
	switch n.ShortTag() {
	case "!!str":
		if n.Value == "" {
			return "", pathErrorf(path, "must not be empty; omit the key instead")
		}
		return n.Value, nil
	case "!!null":
		return "", pathErrorf(path, "must not be null; set a value or omit the key")
	default:
		return "", pathErrorf(path, "must be a string, got %s", describeNode(n))
	}
}

// stringListField reads one list-of-strings field.
func stringListField(path string, n *yaml.Node) ([]string, error) {
	if n.Kind == yaml.AliasNode {
		return nil, aliasError(path)
	}
	if n.Kind != yaml.SequenceNode {
		if n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null" {
			return nil, pathErrorf(path, "must not be null; write an explicit list or omit the key")
		}
		return nil, pathErrorf(path, "must be a list of strings, got %s", describeNode(n))
	}
	values := make([]string, 0, len(n.Content))
	seen := make(map[string]bool, len(n.Content))
	for _, item := range n.Content {
		if item.Kind == yaml.AliasNode {
			return nil, aliasError(path)
		}
		if item.Kind != yaml.ScalarNode || item.ShortTag() != "!!str" {
			return nil, pathErrorf(path, "must be a list of strings, got item %s", describeNode(item))
		}
		if item.Value == "" {
			return nil, pathErrorf(path, "must not contain empty values")
		}
		if seen[item.Value] {
			return nil, pathErrorf(path, "repeats %q; keep one entry per value", item.Value)
		}
		seen[item.Value] = true
		values = append(values, item.Value)
	}
	return values, nil
}

func documentRoot(doc *yaml.Node) *yaml.Node {
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		return doc.Content[0]
	}
	return doc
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
