// Package config loads and validates the operator-owned organization policy
// for gitlab-mcp (GLM-15).
//
// The file is schema-versioned YAML. Loading is strict: unknown keys,
// unsupported schema versions and conflicting rules fail before the server
// opens any runtime resource. Secrets never live in this file — the config
// names the environment variable that carries the GitLab token.
package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// SupportedSchemaVersion is the only schema version this server accepts.
const SupportedSchemaVersion = 1

// Operation is a permitted operation class. The organization policy baseline
// gates every tool; project policy may narrow it, never widen it.
type Operation string

const (
	// OpRead covers review reads (branches, compare, MRs, discussions, templates).
	OpRead Operation = "read"
	// OpComment covers MR discussion writes (comments, replies, resolution).
	OpComment Operation = "comment"
	// OpWriteBranch covers bounded fetch, rebase and lease-guarded push.
	OpWriteBranch Operation = "write_branch"
	// OpCreateMR covers merge request creation and edits.
	OpCreateMR Operation = "create_mr"
)

// AllOperations is the complete set, used to validate configured values.
var AllOperations = []Operation{OpRead, OpComment, OpWriteBranch, OpCreateMR}

var (
	envVarRe   = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	projectRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*)*$`)
	branchRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	templateRe = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]*$`)
)

// File is the on-disk organization policy document.
type File struct {
	SchemaVersion int       `yaml:"schemaVersion"`
	Gitlab        Gitlab    `yaml:"gitlab"`
	Defaults      Defaults  `yaml:"defaults,omitempty"`
	Projects      []Project `yaml:"projects"`
	Workflow      Workflow  `yaml:"workflow,omitempty"`
}

// Gitlab pins the HTTPS origin of the self-managed GitLab deployment.
type Gitlab struct {
	// Origin is the base URL, https only, no query or fragment.
	Origin string `yaml:"origin"`
	// PathPrefix is an optional deployment path prefix (e.g. "/gitlab").
	PathPrefix string `yaml:"pathPrefix,omitempty"`
	// CACertificate optionally points at a PEM bundle for the internal CA.
	CACertificate string `yaml:"caCertificate,omitempty"`
	// TokenEnv optionally names the environment variable carrying the GitLab token.
	// The value is loaded separately at serve time and never logged.
	TokenEnv string `yaml:"tokenEnv,omitempty"`
	// Proxy is an optional, deliberate forward-proxy URL (e.g.
	// http://proxy.internal:3128) for deployments whose approved egress path
	// routes through one. When unset, the client connects directly and
	// environment proxies (HTTP(S)_PROXY) are ignored.
	Proxy string `yaml:"proxy,omitempty"`
}

// Defaults applies to every project unless narrowed per project.
type Defaults struct {
	// IntegrationBranch is the default work target ("main").
	IntegrationBranch string `yaml:"integrationBranch,omitempty"`
	// Operations is the organization-wide permitted set.
	Operations []Operation `yaml:"permittedOperations,omitempty"`
	// RequiredApprovals is the minimum human approvals for a write.
	RequiredApprovals int `yaml:"requiredApprovals,omitempty"`
}

// Project selects and constrains one allowlisted project.
type Project struct {
	// ID is the GitLab project path ("group/project") or numeric id as string.
	ID string `yaml:"id"`
	// Targets controls work-target resolution for this project.
	Targets ProjectTargets `yaml:"targets,omitempty"`
	// Operations narrows the organization baseline for this project.
	Operations []Operation `yaml:"permittedOperations,omitempty"`
	// RequiredApprovals may only increase the organization baseline.
	RequiredApprovals int `yaml:"requiredApprovals,omitempty"`
	// Templates references operator-provided workflow documents.
	Templates Templates `yaml:"templates,omitempty"`
}

// ProjectTargets resolves the integration and release targets.
type ProjectTargets struct {
	// Default overrides the integration branch as the project's work target.
	Default string `yaml:"default,omitempty"`
	// Permitted lists the branches work may target; Default must be a member
	// and a tool argument may select only from this list.
	Permitted []string `yaml:"permitted,omitempty"`
	// ReleaseTarget is the active release branch for fix-classified work.
	ReleaseTarget string `yaml:"releaseTarget,omitempty"`
}

// Templates references operator-provided workflow documents. Template content
// is fetched as repository files at execution (GLM-08), never inlined here.
type Templates struct {
	// MRTemplate is a repository-relative template path.
	MRTemplate string `yaml:"mrTemplate,omitempty"`
	// MRTemplateRef is the ref to read MRTemplate from; defaults to the
	// project's default branch at execution time.
	MRTemplateRef string `yaml:"mrTemplateRef,omitempty"`
}

// Workflow selects organization-provided workflow prompts (GLM-13).
type Workflow struct {
	// ReviewPrompt references an organization review-workflow document.
	ReviewPrompt string `yaml:"reviewPrompt,omitempty"`
}

// ProjectRules is the narrowed, effective rule set for one project.
type ProjectRules struct {
	ID                string
	DefaultTarget     string
	PermittedTargets  []string
	ReleaseTarget     string
	Operations        map[Operation]bool
	RequiredApprovals int
	MRTemplate        string
	MRTemplateRef     string
}

// Effective is the resolved organization policy: validated file content plus
// per-project rule sets. It carries a revision digest that approvals bind to;
// a policy change therefore invalidates outstanding approvals (GLM-10).
type Effective struct {
	File        File
	Projects    []ProjectRules
	Revision    string
	Constraints Constraints
}

// Constraints records the non-narrowable org-wide invariants used by the
// capability gate (GLM-07): allowlist, baseline operations and the minimum
// approval floor.
type Constraints struct {
	Allowlist          map[string]bool
	BaselineOperations map[Operation]bool
	ApprovalFloor      int
	MaxResults         int
}

// Load reads, decodes and validates the organization policy file without any
// GitLab access, so it can run as a preflight command.
func Load(path string) (*Effective, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // path comes from the operator flag
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return Parse(raw)
}

// Parse decodes and validates raw organization policy bytes.
func Parse(raw []byte) (*Effective, error) {
	var f File
	dec := yaml.NewDecoder(strings.NewReader(string(raw)))
	dec.KnownFields(true) // reject unknown keys
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("config: decode: %w", err)
	}
	if err := validate(&f); err != nil {
		return nil, err
	}
	return resolve(&f)
}

func validate(f *File) error {
	if f.SchemaVersion != SupportedSchemaVersion {
		return fmt.Errorf("config: unsupported schemaVersion %d (supported: %d)",
			f.SchemaVersion, SupportedSchemaVersion)
	}
	if err := validateGitlab(&f.Gitlab); err != nil {
		return err
	}
	if f.Defaults.RequiredApprovals < 0 {
		return fmt.Errorf("config: defaults.requiredApprovals must be >= 0")
	}
	// Fail closed on approval counts the channel cannot honor: the ledger
	// records a single operator confirmation and cannot yet authenticate
	// distinct approvers, so a configured count above 1 would display an
	// enforcement the server cannot perform (GLM-10).
	if f.Defaults.RequiredApprovals > 1 {
		return fmt.Errorf("config: defaults.requiredApprovals %d exceeds the supported maximum of 1: the approval channel cannot yet authenticate distinct approvers",
			f.Defaults.RequiredApprovals)
	}
	if len(f.Projects) == 0 {
		return fmt.Errorf("config: projects must list at least one project")
	}
	seen := make(map[string]bool, len(f.Projects))
	for i := range f.Projects {
		p := &f.Projects[i]
		if err := validateProject(p, &f.Defaults); err != nil {
			return fmt.Errorf("config: project %q: %w", p.ID, err)
		}
		if seen[p.ID] {
			return fmt.Errorf("config: duplicate project %q", p.ID)
		}
		seen[p.ID] = true
	}
	return nil
}

func validateGitlab(g *Gitlab) error {
	if !strings.HasPrefix(g.Origin, "https://") {
		return fmt.Errorf("config: gitlab.origin must be an https URL, got %q", g.Origin)
	}
	host := strings.TrimPrefix(g.Origin, "https://")
	if idx := strings.IndexAny(host, "/?#"); idx >= 0 {
		host = host[:idx]
	}
	if host == "" {
		return fmt.Errorf("config: gitlab.origin is missing a host")
	}
	if strings.ContainsAny(g.Origin, "?#") {
		return fmt.Errorf("config: gitlab.origin must not carry query or fragment")
	}
	if g.PathPrefix != "" && (!strings.HasPrefix(g.PathPrefix, "/") || strings.HasSuffix(g.PathPrefix, "/")) {
		return fmt.Errorf("config: gitlab.pathPrefix must start with / and not end with /")
	}
	if g.TokenEnv != "" && !envVarRe.MatchString(g.TokenEnv) {
		return errors.New("config: gitlab.tokenEnv must be an environment variable name (A-Z0-9_)")
	}
	if g.Proxy != "" && !strings.HasPrefix(g.Proxy, "http://") {
		return fmt.Errorf("config: gitlab.proxy must be an http:// URL, got %q", g.Proxy)
	}
	return nil
}

func validateProject(p *Project, d *Defaults) error {
	if !projectRe.MatchString(p.ID) {
		return fmt.Errorf("invalid project id (use 'group/project' path form)")
	}
	integration := d.IntegrationBranch
	if integration == "" {
		integration = "main"
	}

	t := p.Targets
	if t.Default == "" {
		t.Default = integration
	}
	for _, b := range append(append([]string{}, t.Permitted...), t.Default, t.ReleaseTarget) {
		if b == "" {
			continue
		}
		if !branchRe.MatchString(b) || strings.Contains(b, "..") || strings.HasSuffix(b, "/") {
			return fmt.Errorf("invalid branch name %q", b)
		}
	}
	if len(t.Permitted) > 0 && !contains(t.Permitted, t.Default) {
		return fmt.Errorf("conflicting targets: default target %q is not in permitted list", t.Default)
	}
	if t.ReleaseTarget != "" && len(t.Permitted) > 0 && !contains(t.Permitted, t.ReleaseTarget) {
		return fmt.Errorf("conflicting targets: releaseTarget %q is not in permitted list", t.ReleaseTarget)
	}

	// Narrowing only: a project may not expand the org baseline operations.
	base := d.Operations
	if len(base) == 0 {
		base = []Operation{OpRead}
	}
	ops := map[Operation]bool{}
	for _, op := range firstNonEmpty(p.Operations, base) {
		if !validOperation(op) {
			return fmt.Errorf("unknown operation %q (allowed: %v)", op, AllOperations)
		}
		ops[op] = true
	}
	if len(p.Operations) > 0 {
		for _, op := range p.Operations {
			if !containsOp(base, op) {
				return fmt.Errorf("permittedOperations %q expands the organization baseline %v", op, base)
			}
		}
	}

	// Approvals may only increase.
	if p.RequiredApprovals < 0 {
		return fmt.Errorf("requiredApprovals must be >= 0")
	}
	if effective := max(p.RequiredApprovals, d.RequiredApprovals); effective > 1 {
		return fmt.Errorf("requiredApprovals %d exceeds the supported maximum of 1: the approval channel cannot yet authenticate distinct approvers", effective)
	}

	if p.Templates.MRTemplate != "" && (!templateRe.MatchString(p.Templates.MRTemplate) || strings.Contains(p.Templates.MRTemplate, "..")) {
		return fmt.Errorf("invalid templates.mrTemplate %q", p.Templates.MRTemplate)
	}
	if p.Templates.MRTemplateRef != "" && !branchRe.MatchString(p.Templates.MRTemplateRef) {
		return fmt.Errorf("invalid templates.mrTemplateRef %q", p.Templates.MRTemplateRef)
	}
	return nil
}

// resolve computes the effective per-project rules, constraints and revision.
func resolve(f *File) (*Effective, error) {
	integration := f.Defaults.IntegrationBranch
	if integration == "" {
		integration = "main"
	}
	baseOps := f.Defaults.Operations
	if len(baseOps) == 0 {
		baseOps = []Operation{OpRead}
	}
	floor := f.Defaults.RequiredApprovals

	e := &Effective{File: *f, Constraints: Constraints{
		Allowlist:          make(map[string]bool, len(f.Projects)),
		BaselineOperations: map[Operation]bool{},
		ApprovalFloor:      floor,
		MaxResults:         100,
	}}
	for _, op := range baseOps {
		e.Constraints.BaselineOperations[op] = true
	}

	for i := range f.Projects {
		p := &f.Projects[i]
		t := p.Targets
		def := t.Default
		if def == "" {
			def = integration
		}
		perm := t.Permitted
		if len(perm) == 0 {
			perm = []string{def}
		}
		ops := map[Operation]bool{}
		for _, op := range firstNonEmpty(p.Operations, baseOps) {
			ops[op] = true
		}
		approvals := p.RequiredApprovals
		if approvals == 0 {
			approvals = floor
		}
		e.Projects = append(e.Projects, ProjectRules{
			ID:                p.ID,
			DefaultTarget:     def,
			PermittedTargets:  perm,
			ReleaseTarget:     t.ReleaseTarget,
			Operations:        ops,
			RequiredApprovals: approvals,
			MRTemplate:        p.Templates.MRTemplate,
			MRTemplateRef:     p.Templates.MRTemplateRef,
		})
		e.Constraints.Allowlist[p.ID] = true
	}

	rev, err := revision(e)
	if err != nil {
		return nil, fmt.Errorf("config: revision: %w", err)
	}
	e.Revision = rev
	return e, nil
}

// revision digests the effective policy. Canonical JSON over the resolved
// rules keeps the revision stable across cosmetic file edits and unstable
// map ordering.
func revision(e *Effective) (string, error) {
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
	}{Schema: SupportedSchemaVersion, Origin: e.File.Gitlab.Origin, Prefix: e.File.Gitlab.PathPrefix}
	for _, p := range e.Projects {
		ops := make([]string, 0, len(p.Operations))
		for op := range p.Operations {
			ops = append(ops, string(op))
		}
		sortStrings(ops)
		payload.Projects = append(payload.Projects, revProject{
			ID: p.ID, DefaultTarget: p.DefaultTarget, PermittedTargets: p.PermittedTargets,
			ReleaseTarget: p.ReleaseTarget, Operations: ops,
			RequiredApprovals: p.RequiredApprovals, MRTemplate: p.MRTemplate,
			MRTemplateRef: p.MRTemplateRef,
		})
	}
	buf, err := json.Marshal(&payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(buf)
	return "policy-" + hex.EncodeToString(sum[:8]), nil
}

// Summary is a redacted, human-readable effective policy report. It contains
// no secret values: the token appears only as the environment variable name.
type Summary struct {
	SchemaVersion int          `json:"schemaVersion"`
	Revision      string       `json:"revision"`
	GitlabOrigin  string       `json:"gitlabOrigin"`
	TokenEnv      string       `json:"tokenEnv"`
	TokenEnvSet   bool         `json:"tokenEnvSet"`
	ApprovalFloor int          `json:"approvalFloor"`
	Projects      []ProjectSum `json:"projects"`
	Workflow      Workflow     `json:"workflow,omitempty"`
}

// ProjectSum is the redacted per-project view.
type ProjectSum struct {
	ID                string   `json:"id"`
	DefaultTarget     string   `json:"defaultTarget"`
	PermittedTargets  []string `json:"permittedTargets"`
	ReleaseTarget     string   `json:"releaseTarget,omitempty"`
	Operations        []string `json:"operations"`
	RequiredApprovals int      `json:"requiredApprovals"`
	MRTemplate        string   `json:"mrTemplate,omitempty"`
	MRTemplateRef     string   `json:"mrTemplateRef,omitempty"`
}

// Summarize renders the effective policy for operators. It reports whether
// the token environment variable is present, never its value.
func (e *Effective) Summarize() Summary {
	s := Summary{
		SchemaVersion: e.File.SchemaVersion,
		Revision:      e.Revision,
		GitlabOrigin:  e.File.Gitlab.Origin,
		TokenEnv:      e.File.Gitlab.TokenEnv,
		TokenEnvSet:   os.Getenv(e.File.Gitlab.TokenEnv) != "",
		ApprovalFloor: e.Constraints.ApprovalFloor,
		Workflow:      e.File.Workflow,
	}
	for _, p := range e.Projects {
		ops := make([]string, 0, len(p.Operations))
		for op := range p.Operations {
			ops = append(ops, string(op))
		}
		sortStrings(ops)
		s.Projects = append(s.Projects, ProjectSum{
			ID: p.ID, DefaultTarget: p.DefaultTarget, PermittedTargets: p.PermittedTargets,
			ReleaseTarget: p.ReleaseTarget, Operations: ops,
			RequiredApprovals: p.RequiredApprovals, MRTemplate: p.MRTemplate,
			MRTemplateRef: p.MRTemplateRef,
		})
	}
	return s
}

// Render returns a human-readable, redacted multi-line report of the summary.
func (s Summary) Render() string {
	var b strings.Builder
	fmt.Fprintf(&b, "schema:           %d\n", s.SchemaVersion)
	fmt.Fprintf(&b, "policy revision:  %s\n", s.Revision)
	fmt.Fprintf(&b, "gitlab origin:    %s\n", s.GitlabOrigin)
	if s.TokenEnv == "" {
		fmt.Fprintln(&b, "token:            no server credential configured")
	} else {
		fmt.Fprintf(&b, "token:            env %s (set: %v)\n", s.TokenEnv, s.TokenEnvSet)
	}
	fmt.Fprintf(&b, "approval floor:   %d\n", s.ApprovalFloor)
	if s.Workflow.ReviewPrompt != "" {
		fmt.Fprintf(&b, "review workflow:  %s\n", s.Workflow.ReviewPrompt)
	}
	for _, p := range s.Projects {
		fmt.Fprintf(&b, "\nproject %s\n", p.ID)
		fmt.Fprintf(&b, "  default target:    %s\n", p.DefaultTarget)
		fmt.Fprintf(&b, "  permitted targets: %v\n", p.PermittedTargets)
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

// ResolveTarget picks the target for a work class, enforcing the permitted
// list. Requests may select only among policy-permitted targets.
func (e *Effective) ResolveTarget(projectID, requested string) (string, error) {
	p := e.ProjectRules(projectID)
	if p == nil {
		return "", fmt.Errorf("project %q is not in the organization allowlist", projectID)
	}
	if requested == "" {
		return p.DefaultTarget, nil
	}
	if !contains(p.PermittedTargets, requested) {
		return "", fmt.Errorf("target %q is not permitted for project %q (permitted: %v)",
			requested, projectID, p.PermittedTargets)
	}
	return requested, nil
}

// ProjectRules returns the effective rules for a project, or nil when the
// project is not allowlisted.
func (e *Effective) ProjectRules(id string) *ProjectRules {
	for i := range e.Projects {
		if e.Projects[i].ID == id {
			return &e.Projects[i]
		}
	}
	return nil
}

func validOperation(op Operation) bool {
	for _, a := range AllOperations {
		if op == a {
			return true
		}
	}
	return false
}

func containsOp(ops []Operation, op Operation) bool {
	for _, o := range ops {
		if o == op {
			return true
		}
	}
	return false
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func firstNonEmpty(a, b []Operation) []Operation {
	if len(a) > 0 {
		return a
	}
	return b
}

func sortStrings(ss []string) {
	sort.Strings(ss)
}
