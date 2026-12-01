// Package approval implements the single enforcement path for remote writes
// (GLM-10): staged previews bound to operator, session, project, operation,
// payload, policy revision and relevant state, confirmed on the operator-only
// channel, executed exactly once, and invalidated by expiry or policy change.
//
// The ledger is shared between the server and the operator approve CLI as
// separate processes on one host. Every operation takes an exclusive flock on
// a lock file in the store directory, reloads the ledger from disk, decides
// on that fresh state, and saves before releasing the lock. No decision is
// ever taken on a stale in-memory snapshot.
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
	"syscall"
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
	ApprovedByOS   string     `json:"approved_by_os,omitempty"`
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
// being able to reach it. Cross-process consistency comes from the lock file:
// each operation reloads the ledger under an exclusive flock, so an approval
// recorded by the CLI process is visible to the running server.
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
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("approval: write store: %w", err)
	}
	if _, err := f.Write(buf); err != nil {
		_ = f.Close()
		return fmt.Errorf("approval: write store: %w", err)
	}
	if err := f.Sync(); err != nil { // the approval must survive reporting it
		_ = f.Close()
		return fmt.Errorf("approval: sync store: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("approval: write store: %w", err)
	}
	return os.Rename(tmp, s.path())
}

func (s *Store) path() string { return filepath.Join(s.dir, "approvals.json") }

// lockPath is a separate file from the ledger: save() renames the ledger
// file, which would silently drop a lock held on the replaced inode.
func (s *Store) lockPath() string { return filepath.Join(s.dir, "approvals.lock") }

// withFreshLedger runs fn against a ledger reloaded from disk under the
// cross-process lock, so concurrent processes observe each other's writes.
// When persist is true the (possibly mutated) ledger is saved before unlock;
// the operation's own error takes precedence over a save error.
func (s *Store) withFreshLedger(persist bool, fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	lf, err := os.OpenFile(s.lockPath(), os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // path is the operator-configured store dir
	if err != nil {
		return fmt.Errorf("approval: lock: %w", err)
	}
	defer lf.Close()
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("approval: lock: %w", err)
	}
	defer func() { _ = syscall.Flock(int(lf.Fd()), syscall.LOCK_UN) }()

	if err := s.load(); err != nil {
		return err // fail closed: never decide on an unreadable ledger
	}
	opErr := fn()
	if !persist {
		return opErr
	}
	if err := s.save(); err != nil && opErr == nil {
		return err
	}
	return opErr
}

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

	var id string
	var stagedAt, expiresAt time.Time
	err = s.withFreshLedger(true, func() error {
		var err error
		id, err = newRequestID()
		if err != nil {
			return err
		}
		stagedAt, expiresAt = s.now(), s.now().Add(s.ttl)
		s.bindings[id] = &Binding{
			RequestID:      id,
			Project:        project,
			Operation:      op,
			SessionID:      sessionID,
			PayloadSHA:     payloadSHA,
			PolicyRevision: policyRevision,
			StateSHA:       StateDigest(state),
			StagedAt:       stagedAt,
			ExpiresAt:      expiresAt,
		}
		return nil
	})
	if err != nil {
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
		StateSHA:       StateDigest(state),
		StagedAt:       stagedAt,
		ExpiresAt:      expiresAt,
		ApproveHint:    fmt.Sprintf("operator action (outside the agent): gitlab-mcp approve --id %s --operator <name>", id),
	}, nil
}

// Approve is the operator-only confirmation. osIdentity records the
// operating-system identity of the approving shell (supplied by the approve
// CLI; the audit trail shows both). It verifies the request exists, is
// unexpired, and still belongs to the live policy revision.
func (s *Store) Approve(requestID, operator, osIdentity, policyRevision string) error {
	return s.withFreshLedger(true, func() error {
		b, ok := s.bindings[requestID]
		if !ok {
			return ErrNotFound
		}
		if !b.ExpiresAt.After(s.now()) {
			delete(s.bindings, requestID)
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
		b.ApprovedByOS = osIdentity
		b.ApprovedAt = &now
		return nil
	})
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
	return s.withFreshLedger(true, func() error {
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
		return nil
	})
}

// Get returns a copy of the binding for reporting, read from the current
// on-disk ledger. Reporting only: not an enforcement path. A ledger that
// cannot be locked or read reports not-found.
func (s *Store) Get(requestID string) (Binding, bool) {
	var b Binding
	var ok bool
	err := s.withFreshLedger(false, func() error {
		if binding, found := s.bindings[requestID]; found {
			b, ok = *binding, true
		}
		return nil
	})
	if err != nil {
		return Binding{}, false
	}
	return b, ok
}

func newRequestID() (string, error) {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("approval: id: %w", err)
	}
	return fmt.Sprintf("req_%s_%d", hex.EncodeToString(buf), time.Now().Unix()), nil
}
