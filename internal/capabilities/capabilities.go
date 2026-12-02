// Package capabilities derives and enforces the effective per-project
// capabilities of the server identity (GLM-07).
//
// Capabilities come from four sources, all of which must agree:
//
//  1. Organization/project policy (allowlist, operations, approvals — GLM-15)
//  2. Verified identity (GitLab authentication)
//  3. Token introspection evidence (scopes, expiry, revocation) when the
//     GitLab deployment supports it
//  4. The GitLab project role of the identity or, for local review only,
//     direct branch-read evidence from the configured non-public project
//
// When introspection is unavailable, reads stay available (subject to
// successful GitLab authentication) and every write is disabled. When the
// evidence is expired, revoked or stale, the corresponding actions fail
// closed.
package capabilities

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/gitlab-mcp/gitlab-mcp/internal/config"
	"github.com/gitlab-mcp/gitlab-mcp/internal/gitlab"
)

// MaxEvidenceAge bounds how long identity and role evidence may be reused
// before execution-time checks must re-verify.
const MaxEvidenceAge = 15 * time.Minute

// GitLab access levels.
const (
	levelGuest      = 10
	levelReporter   = 20
	levelDeveloper  = 30
	levelMaintainer = 40
)

// scopeRequirement is the set of token scopes that satisfy an operation.
var scopeRequirement = map[config.Operation][]string{
	config.OpRead:        {"api", "read_api"},
	config.OpComment:     {"api"},
	config.OpWriteBranch: {"api"},
	config.OpCreateMR:    {"api"},
}

// roleFloor is the minimum GitLab access level for an operation.
var roleFloor = map[config.Operation]int{
	config.OpRead:        levelGuest,
	config.OpComment:     levelReporter,
	config.OpWriteBranch: levelDeveloper,
	config.OpCreateMR:    levelDeveloper,
}

// Identity is the verified server identity with its introspection evidence.
// Introspection is nil when the GitLab deployment could not provide it; the
// gate then keeps reads only.
type Identity struct {
	Login         string
	Introspection *gitlab.PATSelf // nil when unavailable
	Unavailable   string          // why introspection is unavailable ("" if known)
	VerifiedAt    time.Time
}

// expired reports whether the token's expiry date has passed. GitLab
// expires_at is a date; the token stays valid through that day (UTC).
func (i *Identity) expired(now time.Time) bool {
	if i.Introspection == nil || i.Introspection.ExpiresAt == "" {
		return false
	}
	exp, err := time.Parse("2006-01-02", i.Introspection.ExpiresAt)
	if err != nil {
		return false // unparseable expiry is not evidence of expiry
	}
	exp = exp.Add(24 * time.Hour) // valid through the end of the expiry day
	return !now.Before(exp)
}

// hasScope reports whether the introspected scopes satisfy an operation.
func (i *Identity) hasScope(op config.Operation) bool {
	if i.Introspection == nil {
		return false
	}
	for _, s := range scopeRequirement[op] {
		for _, have := range i.Introspection.Scopes {
			if have == s {
				return true
			}
		}
	}
	return false
}

// Gate derives and enforces capabilities at execution time.
type Gate struct {
	eff         *config.Effective
	client      *gitlab.Client
	now         func() time.Time
	localReview bool

	mu    sync.Mutex
	ident *Identity
	roles map[string]roleEvidence
}

type roleEvidence struct {
	level      int
	branchRead bool
	at         time.Time
}

// NewGate creates the gate; evidence is verified lazily on first use.
func NewGate(eff *config.Effective, client *gitlab.Client) *Gate {
	return &Gate{
		eff:    eff,
		client: client,
		now:    time.Now,
		roles:  map[string]roleEvidence{},
	}
}

// NewLocalReviewGate allows only reads and accepts direct branch-read evidence
// when GitLab omits membership levels for a non-public project.
func NewLocalReviewGate(eff *config.Effective, client *gitlab.Client) *Gate {
	g := NewGate(eff, client)
	g.localReview = true
	return g
}

// Decision is one action's availability with its reason, for operator
// visibility.
type Decision struct {
	Action  string `json:"action"`
	Allowed bool   `json:"allowed"`
	Reason  string `json:"reason"`
}

// Report is the per-project capability report (the "what can this server do
// and why" view for operators).
type Report struct {
	Project string     `json:"project"`
	Default string     `json:"defaultTarget"`
	Actions []Decision `json:"actions"`
}

// Authorize enforces the effective capability for one operation at execution
// time, re-verifying evidence that has gone stale.
func (g *Gate) Authorize(ctx context.Context, projectID string, op config.Operation) error {
	rules := g.eff.ProjectRules(projectID)
	if rules == nil {
		return fmt.Errorf("project %q is not in the organization allowlist", projectID)
	}
	if !rules.Operations[op] || (g.localReview && op != config.OpRead) {
		return fmt.Errorf("operation %q is not permitted for project %q by policy", op, projectID)
	}

	ident, err := g.identity(ctx)
	if err != nil {
		return err
	}
	if prob := identProblem(ident, g.now(), op); prob != "" {
		return fmt.Errorf("operation %q unavailable: %s", op, prob)
	}
	if ident.Introspection != nil && !ident.hasScope(op) {
		return fmt.Errorf("operation %q unavailable: token scope %v not granted (have: %v)",
			op, scopeRequirement[op], ident.Introspection.Scopes)
	}
	_, err = g.checkProjectAccess(ctx, projectID, op)
	return err
}

// Describe renders the operator-visible capability report for one project.
func (g *Gate) Describe(ctx context.Context, projectID string) (*Report, error) {
	rules := g.eff.ProjectRules(projectID)
	if rules == nil {
		return nil, fmt.Errorf("project %q is not in the organization allowlist", projectID)
	}
	ident, err := g.identity(ctx)
	if err != nil {
		return nil, err
	}
	rep := &Report{Project: projectID, Default: rules.DefaultTarget}
	for _, op := range config.AllOperations {
		d := Decision{Action: string(op)}
		switch {
		case !rules.Operations[op] || (g.localReview && op != config.OpRead):
			d.Reason = "not permitted by organization/project policy"
		default:
			d.Allowed = true
			d.Reason = fmt.Sprintf("permitted by policy (approvals: %d)", rules.RequiredApprovals)
			if prob := identProblem(ident, g.now(), op); prob != "" {
				d.Allowed = false
				d.Reason = prob
			} else if ident.Introspection != nil && !ident.hasScope(op) {
				d.Allowed = false
				d.Reason = fmt.Sprintf("token scope %v not granted", scopeRequirement[op])
			} else if branchRead, err := g.checkProjectAccess(ctx, projectID, op); err != nil {
				d.Allowed = false
				d.Reason = err.Error()
			} else if branchRead {
				d.Reason = "GitLab verified branch read access"
			}
		}
		rep.Actions = append(rep.Actions, d)
	}
	return rep, nil
}

// identProblem returns a human-readable reason when the identity evidence
// forbids op, or "" when the identity permits proceeding.
func identProblem(ident *Identity, now time.Time, op config.Operation) string {
	if ident.revoked() {
		return "token revoked"
	}
	if ident.expired(now) {
		return fmt.Sprintf("token expired at %s", ident.Introspection.ExpiresAt)
	}
	if ident.Introspection == nil && op != config.OpRead {
		return fmt.Sprintf("permission evidence unavailable (%s); writes are disabled", ident.Unavailable)
	}
	if now.Sub(ident.VerifiedAt) > MaxEvidenceAge {
		return "permission evidence stale"
	}
	return ""
}

func (i *Identity) revoked() bool {
	return i.Introspection != nil && i.Introspection.Revoked
}

// identity returns verified identity evidence, re-verifying when stale.
func (g *Gate) identity(ctx context.Context) (*Identity, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.ident != nil && g.now().Sub(g.ident.VerifiedAt) <= MaxEvidenceAge {
		return g.ident, nil
	}
	ident, err := g.verify(ctx)
	if err != nil {
		// Keep serving reads from previously verified evidence when it is
		// merely the re-verification that failed: do not downgrade a working
		// session to unknown because of a transient endpoint error.
		if g.ident != nil && g.ident.Introspection != nil &&
			!g.ident.expired(g.now()) && !g.ident.revoked() &&
			!errorsUnauthorized(err) {
			return g.ident, nil
		}
		return nil, err
	}
	g.ident = ident
	return ident, nil
}

func errorsUnauthorized(err error) bool {
	var api *gitlab.APIError
	return errors.As(err, &api) && api.Unauthorized()
}

func errorsAs(err error, target **gitlab.APIError) bool {
	return errors.As(err, target)
}

// verify performs the introspection round-trip. A 401 means GitLab rejected
// the credential outright (denies everything); any other introspection
// failure leaves evidence unknown (reads only).
func (g *Gate) verify(ctx context.Context) (*Identity, error) {
	pat, err := g.client.PersonalAccessTokenSelf(ctx)
	if err != nil {
		var api *gitlab.APIError
		if errorsAs(err, &api) && api.Unauthorized() {
			return nil, fmt.Errorf("gitlab rejected the configured credential: %w", err)
		}
		return &Identity{
			Introspection: nil,
			Unavailable:   fmt.Sprintf("introspection unavailable: %v", err),
			VerifiedAt:    g.now(),
		}, nil
	}
	return &Identity{
		Introspection: pat,
		VerifiedAt:    g.now(),
	}, nil
}

// checkProjectAccess reports whether direct branch-read evidence satisfied
// the authorization check.
func (g *Gate) checkProjectAccess(ctx context.Context, projectID string, op config.Operation) (bool, error) {
	evidence, err := g.projectAccess(ctx, projectID)
	if err != nil {
		return false, err
	}
	if op == config.OpRead && evidence.branchRead {
		return true, nil
	}
	if evidence.level < roleFloor[op] {
		return false, fmt.Errorf("operation %q unavailable: GitLab role level %d below required %d for project %q",
			op, evidence.level, roleFloor[op], projectID)
	}
	return false, nil
}

func (g *Gate) projectAccess(ctx context.Context, projectID string) (roleEvidence, error) {
	g.mu.Lock()
	if r, ok := g.roles[projectID]; ok && g.now().Sub(r.at) <= MaxEvidenceAge {
		g.mu.Unlock()
		return r, nil
	}
	g.mu.Unlock()

	project, perms, err := g.client.Project(ctx, projectID)
	if err != nil {
		return roleEvidence{}, fmt.Errorf("cannot verify project access for %q: %w", projectID, err)
	}
	var evidence roleEvidence
	var hasLevel bool
	for _, access := range []*gitlab.Access{perms.ProjectAccess, perms.GroupAccess} {
		if access != nil && access.AccessLevel != nil {
			hasLevel = true
			evidence.level = max(evidence.level, *access.AccessLevel)
		}
	}
	if g.localReview && !hasLevel &&
		(project.Visibility == "private" || project.Visibility == "internal") {
		if err := g.client.CheckBranchRead(ctx, projectID); err != nil {
			return roleEvidence{}, fmt.Errorf("cannot verify branch read access for %q: %w", projectID, err)
		}
		evidence.branchRead = true
	}
	evidence.at = g.now()

	g.mu.Lock()
	if g.roles == nil {
		g.roles = map[string]roleEvidence{}
	}
	g.roles[projectID] = evidence
	g.mu.Unlock()
	return evidence, nil
}
