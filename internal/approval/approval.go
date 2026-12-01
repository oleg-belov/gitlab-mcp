// Package approval implements the single enforcement path for remote writes
// (GLM-10): staged previews bound to operator, session, project, operation,
// payload, policy revision and relevant state, confirmed on the operator-only
// channel, executed exactly once, and invalidated by expiry or policy change.
package approval

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// DefaultTTL bounds how long a staged request may wait for approval.
const DefaultTTL = 15 * time.Minute

// Operation identifies the write being staged.
type Operation string

// Write operations gated through the ledger.
const (
	OpCreateMR      Operation = "create_mr"
	OpUpdateMR      Operation = "update_mr"
	OpAddDiscussion Operation = "add_discussion"
	OpReply         Operation = "reply"
	OpResolveThread Operation = "resolve_thread"
	OpRebasePublish Operation = "rebase_publish"
)

// Errors returned by the ledger. Callers surface these verbatim: the reason
// is the audit trail.
var (
	ErrNotFound      = errors.New("approval: request not found")
	ErrNotApproved   = errors.New("approval: request is not approved")
	ErrExpired       = errors.New("approval: request expired")
	ErrAlreadyRun    = errors.New("approval: request already executed (single-use)")
	ErrPayloadEdited = errors.New("approval: payload does not match the approved preview")
	ErrPolicyChanged = errors.New("approval: policy revision changed since staging/approval")
	ErrStateStale    = errors.New("approval: relevant state changed since staging")
	ErrSession       = errors.New("approval: request was staged in a different session")
	ErrProject       = errors.New("approval: request belongs to a different project")
	ErrOperation     = errors.New("approval: request is for a different operation")
)

// Binding is one staged write and everything the approval and the execution
// bind to.
type Binding struct {
	RequestID      string     `json:"request_id"`
	Project        string     `json:"project"`
	Operation      Operation  `json:"operation"`
	SessionID      string     `json:"session_id"`
	PayloadSHA     string     `json:"payload_sha256"`
	PolicyRevision string     `json:"policy_revision"`
	StateSHA       string     `json:"state_sha256"`
	StagedAt       time.Time  `json:"staged_at"`
	ExpiresAt      time.Time  `json:"expires_at"`
	ApprovedBy     string     `json:"approved_by,omitempty"`
	ApprovedAt     *time.Time `json:"approved_at,omitempty"`
	ExecutedAt     *time.Time `json:"executed_at,omitempty"`
}

// Preview is what the client shows the operator before anything is written.
type Preview struct {
	RequestID      string    `json:"request_id"`
	Project        string    `json:"project"`
	Operation      Operation `json:"operation"`
	Payload        any       `json:"payload"`
	PayloadSHA     string    `json:"payload_sha256"`
	PolicyRevision string    `json:"policy_revision"`
	State          string    `json:"state"`
	StateSHA       string    `json:"state_sha256"`
	StagedAt       time.Time `json:"staged_at"`
	ExpiresAt      time.Time `json:"expires_at"`
	ApproveHint    string    `json:"approve_hint"`
}

// Store is the persistent approval ledger. The backing file lives in a
// directory only the operator and the server can write, so the approve CLI
// (operator-only channel) and the server share it without the agent context
// being able to reach it.
type Store struct {
	mu  sync.Mutex
	dir string
	ttl time.Duration
	now func() time.Time

	bindings map[string]*Binding
}

// Open loads (or initializes) the ledger in dir.
func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("approval: store dir: %w", err)
	}
	s := &Store{
		dir:      dir,
		ttl:      DefaultTTL,
		now:      time.Now,
		bindings: map[string]*Binding{},
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) load() error {
	raw, err := os.ReadFile(s.path())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("approval: read store: %w", err)
	}
	var bindings map[string]*Binding
	if err := json.Unmarshal(raw, &bindings); err != nil {
		return fmt.Errorf("approval: store corrupt: %w", err)
	}
	s.bindings = bindings
	return nil
}

func (s *Store) save() error {
	buf, err := json.MarshalIndent(s.bindings, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path() + ".tmp"
	if err := os.WriteFile(tmp, buf, 0o600); err != nil {
		return fmt.Errorf("approval: write store: %w", err)
	}
	return os.Rename(tmp, s.path())
}

func (s *Store) path() string { return filepath.Join(s.dir, "approvals.json") }

// PayloadDigest canonicalizes a payload for binding: values are round-tripped
// through JSON into a generic form so struct-serialized and client-presented
// maps produce identical digests (map keys are sorted by encoding/json).
func PayloadDigest(payload any) (string, error) {
	buf, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("approval: payload: %w", err)
	}
	var norm any
	if err := json.Unmarshal(buf, &norm); err != nil {
		return "", fmt.Errorf("approval: payload normalize: %w", err)
	}
	buf, err = json.Marshal(norm)
	if err != nil {
		return "", fmt.Errorf("approval: payload canonicalize: %w", err)
	}
	sum := sha256.Sum256(buf)
	return hex.EncodeToString(sum[:]), nil
}

// StateDigest digests the relevant state (e.g. base/head SHAs, MR head).
func StateDigest(state string) string {
	sum := sha256.Sum256([]byte(state))
	return hex.EncodeToString(sum[:])
}

// Stage records a new pending write and returns its preview.
func (s *Store) Stage(sessionID, project string, op Operation, payload any, policyRevision, state string) (*Preview, error) {
	payloadSHA, err := PayloadDigest(payload)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	id, err := newRequestID()
	if err != nil {
		return nil, err
	}
	b := &Binding{
		RequestID:      id,
		Project:        project,
		Operation:      op,
		SessionID:      sessionID,
		PayloadSHA:     payloadSHA,
		PolicyRevision: policyRevision,
		StateSHA:       StateDigest(state),
		StagedAt:       s.now(),
		ExpiresAt:      s.now().Add(s.ttl),
	}
	s.bindings[id] = b
	if err := s.save(); err != nil {
		return nil, err
	}
	return &Preview{
		RequestID:      id,
		Project:        project,
		Operation:      op,
		Payload:        payload,
		PayloadSHA:     payloadSHA,
		PolicyRevision: policyRevision,
		State:          state,
		StateSHA:       b.StateSHA,
		StagedAt:       b.StagedAt,
		ExpiresAt:      b.ExpiresAt,
		ApproveHint:    fmt.Sprintf("operator action (outside the agent): gitlab-mcp approve --id %s --operator <name>", id),
	}, nil
}

// Approve is the operator-only confirmation. It verifies the request exists,
// is unexpired, and still belongs to the live policy revision.
func (s *Store) Approve(requestID, operator, policyRevision string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.bindings[requestID]
	if !ok {
		return ErrNotFound
	}
	if !b.ExpiresAt.After(s.now()) {
		delete(s.bindings, requestID)
		_ = s.save()
		return ErrExpired
	}
	if b.PolicyRevision != policyRevision {
		return ErrPolicyChanged
	}
	if b.ApprovedAt != nil {
		return nil // idempotent re-approval of the same binding
	}
	now := s.now()
	b.ApprovedBy = operator
	b.ApprovedAt = &now
	return s.save()
}

// Consume executes an approved request exactly once, re-verifying every
// element of the binding against the live execution context. Any mismatch —
// payload edits, policy changes, stale state, expiry, replay — fails with
// zero writes performed (the caller has not contacted GitLab yet).
func (s *Store) Consume(requestID, sessionID, project string, op Operation, payload any, policyRevision, state string) error {
	payloadSHA, err := PayloadDigest(payload)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	b, ok := s.bindings[requestID]
	if !ok {
		return ErrNotFound
	}
	switch {
	case b.ExecutedAt != nil:
		return ErrAlreadyRun
	case b.ApprovedAt == nil:
		return ErrNotApproved
	case !b.ExpiresAt.After(s.now()):
		delete(s.bindings, requestID)
		_ = s.save()
		return ErrExpired
	case b.PolicyRevision != policyRevision:
		return ErrPolicyChanged
	case b.SessionID != sessionID:
		return ErrSession
	case b.Project != project:
		return ErrProject
	case b.Operation != op:
		return ErrOperation
	case b.PayloadSHA != payloadSHA:
		return ErrPayloadEdited
	case b.StateSHA != StateDigest(state):
		return ErrStateStale
	}
	now := s.now()
	b.ExecutedAt = &now
	return s.save()
}

// Get returns a copy of the binding for reporting.
func (s *Store) Get(requestID string) (Binding, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.bindings[requestID]
	if !ok {
		return Binding{}, false
	}
	return *b, true
}

func newRequestID() (string, error) {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("approval: id: %w", err)
	}
	return fmt.Sprintf("req_%s_%d", hex.EncodeToString(buf), time.Now().Unix()), nil
}
