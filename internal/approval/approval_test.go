package approval

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	rev  = "policy-abc123"
	sess = "sess-1"
	proj = "platform/sandbox"
)

func payload(v string) map[string]string { return map[string]string{"title": v} }

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func stage(t *testing.T, s *Store, state, title string) *Preview {
	t.Helper()
	p, err := s.Stage(sess, proj, OpCreateMR, payload(title), rev, state)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestApprovedWriteExecutesExactlyOnce covers the happy path end to end.
func TestApprovedWriteExecutesExactlyOnce(t *testing.T) {
	s := newStore(t)
	p := stage(t, s, "base:aaa head:bbb", "Add feature")

	if err := s.Consume(p.RequestID, sess, proj, OpCreateMR, payload("Add feature"), rev, "base:aaa head:bbb"); !errors.Is(err, ErrNotApproved) {
		t.Fatalf("consume before approve must fail: %v", err)
	}

	if err := s.Approve(p.RequestID, "operator-a", rev); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if err := s.Consume(p.RequestID, sess, proj, OpCreateMR, payload("Add feature"), rev, "base:aaa head:bbb"); err != nil {
		t.Fatalf("consume: %v", err)
	}

	// Second execution is a replay: refused with zero additional writes.
	if err := s.Consume(p.RequestID, sess, proj, OpCreateMR, payload("Add feature"), rev, "base:aaa head:bbb"); !errors.Is(err, ErrAlreadyRun) {
		t.Fatalf("replay must fail: %v", err)
	}
}

// TestDenialPaths covers payload edits, policy changes, stale state, wrong
// session/project/operation and unknown requests — all zero-write outcomes.
func TestDenialPaths(t *testing.T) {
	s := newStore(t)
	p := stage(t, s, "base:aaa head:bbb", "Add feature")
	if err := s.Approve(p.RequestID, "operator-a", rev); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		session string
		project string
		op      Operation
		payload map[string]string
		rev     string
		state   string
		want    error
	}{
		{"payload edited", sess, proj, OpCreateMR, payload("Different title"), rev, "base:aaa head:bbb", ErrPayloadEdited},
		{"policy changed", sess, proj, OpCreateMR, payload("Add feature"), "policy-other", "base:aaa head:bbb", ErrPolicyChanged},
		{"state stale", sess, proj, OpCreateMR, payload("Add feature"), rev, "base:aaa head:zzz", ErrStateStale},
		{"wrong session", "sess-other", proj, OpCreateMR, payload("Add feature"), rev, "base:aaa head:bbb", ErrSession},
		{"wrong project", sess, "hidden/project", OpCreateMR, payload("Add feature"), rev, "base:aaa head:bbb", ErrProject},
		{"wrong operation", sess, proj, OpReply, payload("Add feature"), rev, "base:aaa head:bbb", ErrOperation},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := s.Consume(p.RequestID, tc.session, tc.project, tc.op, tc.payload, tc.rev, tc.state)
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			b, _ := s.Get(p.RequestID)
			if b.ExecutedAt != nil {
				t.Fatal("binding must stay unexecuted on denial")
			}
		})
	}

	// After all denials the original, exact binding still executes exactly once.
	if err := s.Consume(p.RequestID, sess, proj, OpCreateMR, payload("Add feature"), rev, "base:aaa head:bbb"); err != nil {
		t.Fatalf("exact binding should still execute: %v", err)
	}
}

// TestApprovalPolicyChangeInvalidates: a policy update between staging and
// approval invalidates the request.
func TestApprovalPolicyChangeInvalidates(t *testing.T) {
	s := newStore(t)
	p := stage(t, s, "state", "x")
	if err := s.Approve(p.RequestID, "op", "policy-old"); !errors.Is(err, ErrPolicyChanged) {
		t.Fatalf("approve under old revision must fail: %v", err)
	}
	if err := s.Consume(p.RequestID, sess, proj, OpCreateMR, payload("x"), rev, "state"); err == nil {
		t.Fatal("consume after failed approval must fail")
	}
}

// TestExpiry: staged requests die with the TTL; approval and consumption both
// refuse.
func TestExpiry(t *testing.T) {
	s := newStore(t)
	base := time.Now()
	s.now = func() time.Time { return base }
	p := stage(t, s, "state", "x")

	s.now = func() time.Time { return base.Add(DefaultTTL + time.Minute) }

	if err := s.Approve(p.RequestID, "op", rev); !errors.Is(err, ErrExpired) {
		t.Fatalf("late approval must fail: %v", err)
	}
	// A request approved in time still cannot be consumed late.
	s2 := newStore(t)
	s2.now = func() time.Time { return base }
	p2, err := s2.Stage(sess, proj, OpCreateMR, payload("x"), rev, "state")
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.Approve(p2.RequestID, "op", rev); err != nil {
		t.Fatal(err)
	}
	s2.now = func() time.Time { return base.Add(DefaultTTL + time.Minute) }
	if err := s2.Consume(p2.RequestID, sess, proj, OpCreateMR, payload("x"), rev, "state"); !errors.Is(err, ErrExpired) {
		t.Fatalf("late consumption must fail: %v", err)
	}
}

// TestConcurrentConfirmationRace: two valid confirmations racing on the same
// binding produce exactly one execution.
func TestConcurrentConfirmationRace(t *testing.T) {
	s := newStore(t)
	p := stage(t, s, "state", "x")
	if err := s.Approve(p.RequestID, "op", rev); err != nil {
		t.Fatal(err)
	}

	var successes atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.Consume(p.RequestID, sess, proj, OpCreateMR, payload("x"), rev, "state"); err == nil {
				successes.Add(1)
			}
		}()
	}
	wg.Wait()
	if successes.Load() != 1 {
		t.Fatalf("exactly one execution expected, got %d", successes.Load())
	}
}

// TestPersistsAcrossReopen: approvals survive a server restart within the
// TTL (the operator CLI and the server share the store dir).
func TestPersistsAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := stage(t, s, "state", "x")
	if err := s.Approve(p.RequestID, "operator-a", rev); err != nil {
		t.Fatal(err)
	}

	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, ok := s2.Get(p.RequestID)
	if !ok || b.ApprovedBy != "operator-a" || b.ExecutedAt != nil {
		t.Fatalf("binding lost or altered across reopen: %+v ok=%v", b, ok)
	}
	if err := s2.Consume(p.RequestID, sess, proj, OpCreateMR, payload("x"), rev, "state"); err != nil {
		t.Fatalf("consumption after reopen: %v", err)
	}
}

// TestCorruptStoreFailsClosed: a corrupt ledger must not silently boot.
func TestCorruptStoreFailsClosed(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "approvals.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("corrupt store must fail to open")
	}
}
