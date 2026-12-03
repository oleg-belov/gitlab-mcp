// Retired schema version 1, accepted for migration this release. Parsing is
// as strict as the original v1 loader (unknown keys fail, no guessing), and
// the conversion into the current Effective model preserves v1 resolution
// semantics — notably that an empty permittedOperations list inherits the
// organization baseline and that defaults.integrationBranch seeds each
// project's default target. The revision is computed with the original v1
// algorithm, so an unchanged v1 file keeps its policy revision and its
// outstanding approvals stay valid; approvals never cross a migration to a
// schema-2 file, whose revision comes from the v2 digest. The canonical
// format is schema 2 (v2.go): a v1 file never takes the v2 field walk.
package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// v1SchemaVersion is the retired layout accepted for migration.
const v1SchemaVersion = 1

// LegacySchema reports whether the policy uses the retired schema 1 layout.
// Launch entry points keep v1 behavior on this path and print a deprecation
// warning, so an existing deployment never changes identity or semantics
// without an explicit migration to schema 2.
func (e *Effective) LegacySchema() bool {
	return e.SchemaVersion == v1SchemaVersion
}

// v1File is the retired on-disk organization policy document.
type v1File struct {
	SchemaVersion int         `yaml:"schemaVersion"`
	Gitlab        v1Gitlab    `yaml:"gitlab"`
	Defaults      v1Defaults  `yaml:"defaults,omitempty"`
	Projects      []v1Project `yaml:"projects"`
	Workflow      v1Workflow  `yaml:"workflow,omitempty"`
}

// v1Gitlab pinned the HTTPS origin of the self-managed GitLab deployment.
type v1Gitlab struct {
	Origin        string `yaml:"origin"`
	PathPrefix    string `yaml:"pathPrefix,omitempty"`
	CACertificate string `yaml:"caCertificate,omitempty"`
	TokenEnv      string `yaml:"tokenEnv,omitempty"`
	Proxy         string `yaml:"proxy,omitempty"`
}

// v1Defaults applied to every project unless narrowed per project.
type v1Defaults struct {
	IntegrationBranch string      `yaml:"integrationBranch,omitempty"`
	Operations        []Operation `yaml:"permittedOperations,omitempty"`
	RequiredApprovals int         `yaml:"requiredApprovals,omitempty"`
}

// v1Project selected and constrained one allowlisted project.
type v1Project struct {
	ID                string           `yaml:"id"`
	Targets           v1ProjectTargets `yaml:"targets,omitempty"`
	Operations        []Operation      `yaml:"permittedOperations,omitempty"`
	RequiredApprovals int              `yaml:"requiredApprovals,omitempty"`
	Templates         v1Templates      `yaml:"templates,omitempty"`
}

// v1ProjectTargets resolved the integration and release targets.
type v1ProjectTargets struct {
	Default       string   `yaml:"default,omitempty"`
	Permitted     []string `yaml:"permitted,omitempty"`
	ReleaseTarget string   `yaml:"releaseTarget,omitempty"`
}

// v1Templates referenced operator-provided workflow documents.
type v1Templates struct {
	MRTemplate    string `yaml:"mrTemplate,omitempty"`
	MRTemplateRef string `yaml:"mrTemplateRef,omitempty"`
}

// v1Workflow selected organization-provided workflow prompts.
type v1Workflow struct {
	ReviewPrompt string `yaml:"reviewPrompt,omitempty"`
}

// v1Rules is one project's resolved v1 rule set, in file order. The revision
// digest runs over this shape to stay byte-identical with the original v1
// algorithm.
type v1Rules struct {
	ID                string
	DefaultTarget     string
	PermittedTargets  []string
	ReleaseTarget     string
	Operations        []Operation
	RequiredApprovals int
	MRTemplate        string
	MRTemplateRef     string
}

// parseV1 decodes and validates a retired schema-1 file and converts it to
// the current Effective model with v1 semantics and the v1 revision.
func parseV1(raw []byte) (*Effective, error) {
	if len(raw) > maxConfigBytes {
		return nil, fmt.Errorf("config: file exceeds the %d byte configuration bound (%d bytes); trim or split it",
			maxConfigBytes, len(raw))
	}
	var f v1File
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true) // reject unknown keys, as the v1 loader did
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("config: decode: %w", err)
	}
	if err := f.validate(); err != nil {
		return nil, err
	}
	return f.effective()
}

func (f *v1File) validate() error {
	if f.SchemaVersion != v1SchemaVersion {
		return fmt.Errorf("config: unsupported schemaVersion %d (supported: %d)",
			f.SchemaVersion, SupportedSchemaVersion)
	}
	if err := f.Gitlab.validate(); err != nil {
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
		if err := p.validate(&f.Defaults); err != nil {
			return fmt.Errorf("config: project %q: %w", p.ID, err)
		}
		if seen[p.ID] {
			return fmt.Errorf("config: duplicate project %q", p.ID)
		}
		seen[p.ID] = true
	}
	return nil
}

func (g *v1Gitlab) validate() error {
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

func (p *v1Project) validate(d *v1Defaults) error {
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
	for _, op := range firstNonEmpty(p.Operations, base) {
		if !validOperation(op) {
			return fmt.Errorf("unknown operation %q (allowed: %v)", op, AllOperations)
		}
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

// effective converts the validated v1 file into the current Effective model.
func (f *v1File) effective() (*Effective, error) {
	integration := f.Defaults.IntegrationBranch
	integrationSrc := SourceDefaults
	if integration == "" {
		integration, integrationSrc = "main", SourceBuiltin
	}
	baseOps := f.Defaults.Operations
	baseOpsSrc := SourceDefaults
	if len(baseOps) == 0 {
		baseOps, baseOpsSrc = []Operation{OpRead}, SourceBuiltin
	}

	e := &Effective{
		SchemaVersion:    v1SchemaVersion,
		Profile:          ProfileStdio, // v1 predates profiles; the direct stdio launch is its shape
		CredentialSource: ProfileStdio.CredentialSource(),
		Connection: Connection{
			GitlabURL:     f.Gitlab.Origin,
			PathPrefix:    f.Gitlab.PathPrefix,
			CACertificate: f.Gitlab.CACertificate,
			Proxy:         f.Gitlab.Proxy,
			TokenEnv:      f.Gitlab.TokenEnv,
		},
		Workflow: Workflow{ReviewPrompt: f.Workflow.ReviewPrompt},
	}

	rules := make([]v1Rules, 0, len(f.Projects))
	for i := range f.Projects {
		p := &f.Projects[i]
		t := p.Targets

		def, defSrc := t.Default, SourceProject
		if def == "" {
			def, defSrc = integration, integrationSrc
		}
		allowed, allowedSrc := t.Permitted, SourceProject
		if len(allowed) == 0 {
			allowed, allowedSrc = []string{def}, defSrc
		}
		ops, opsSrc := p.Operations, SourceProject
		if len(ops) == 0 {
			ops, opsSrc = baseOps, baseOpsSrc
		}
		sorted := append([]Operation{}, ops...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })

		approvals, approvalsSrc := p.RequiredApprovals, SourceProject
		if approvals == 0 {
			approvals, approvalsSrc = f.Defaults.RequiredApprovals, SourceDefaults
			if approvals == 0 {
				approvalsSrc = SourceBuiltin
			}
		}

		rules = append(rules, v1Rules{
			ID: p.ID, DefaultTarget: def, PermittedTargets: allowed, ReleaseTarget: t.ReleaseTarget,
			Operations: ops, RequiredApprovals: approvals,
			MRTemplate: p.Templates.MRTemplate, MRTemplateRef: p.Templates.MRTemplateRef,
		})
		e.Projects = append(e.Projects, ProjectRules{
			ID:                p.ID,
			Operations:        sorted,
			OperationsSource:  opsSrc,
			RequiredApprovals: approvals,
			ApprovalsSource:   approvalsSrc,
			Targets: Targets{
				Default: def, Allowed: allowed, ReleaseTarget: t.ReleaseTarget,
				DefaultSource: defSrc, AllowedSource: allowedSrc,
				ReleaseTargetSource: boolSource(t.ReleaseTarget != ""),
			},
			MRTemplate:    p.Templates.MRTemplate,
			MRTemplateRef: p.Templates.MRTemplateRef,
		})
	}

	rev, err := revisionV1(f.Gitlab.Origin, f.Gitlab.PathPrefix, rules)
	if err != nil {
		return nil, fmt.Errorf("config: revision: %w", err)
	}
	e.Revision = rev
	sort.Slice(e.Projects, func(i, j int) bool { return e.Projects[i].ID < e.Projects[j].ID })
	return e, nil
}

func boolSource(set bool) Source {
	if set {
		return SourceProject
	}
	return SourceBuiltin
}

// firstNonEmpty returns a when it has elements, else b.
func firstNonEmpty(a, b []Operation) []Operation {
	if len(a) > 0 {
		return a
	}
	return b
}

// revisionV1 digests the resolved v1 policy exactly as the original v1
// loader did: canonical JSON over the resolved rules, file order preserved,
// operations sorted. Changing this payload changes every v1 file's policy
// revision, so it must stay byte-identical while schema 1 is accepted.
func revisionV1(origin, prefix string, projects []v1Rules) (string, error) {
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
	}{Schema: v1SchemaVersion, Origin: origin, Prefix: prefix}
	for _, p := range projects {
		ops := make([]string, 0, len(p.Operations))
		for _, op := range p.Operations {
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
