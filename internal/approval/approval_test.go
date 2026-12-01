package approval

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	rev    = "policy-abc123"
	sess   = "sess-1"
	proj   = "platform/sandbox"
	osUser = "tester (uid=501)"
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

	if err := s.Approve(p.RequestID, "operator-a", osUser, rev); err != nil {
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
	if err := s.Approve(p.RequestID, "operator-a", osUser, rev); err != nil {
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
	if err := s.Approve(p.RequestID, "op", osUser, "policy-old"); !errors.Is(err, ErrPolicyChanged) {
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

	if err := s.Approve(p.RequestID, "op", osUser, rev); !errors.Is(err, ErrExpired) {
		t.Fatalf("late approval must fail: %v", err)
	}
	// A request approved in time still cannot be consumed late.
	s2 := newStore(t)
	s2.now = func() time.Time { return base }
	p2, err := s2.Stage(sess, proj, OpCreateMR, payload("x"), rev, "state")
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.Approve(p2.RequestID, "op", osUser, rev); err != nil {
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
	if err := s.Approve(p.RequestID, "op", osUser, rev); err != nil {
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

// TestSeparateHandlesShareState: the server's handle observes an approval
// recorded through a handle opened separately — the operator CLI topology.
func TestSeparateHandlesShareState(t *testing.T) {
	dir := t.TempDir()
	server, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := stage(t, server, "state", "x")

	cli, err := Open(dir) // fresh handle, like the approve CLI process
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.Approve(p.RequestID, "operator-a", osUser, rev); err != nil {
		t.Fatalf("approve: %v", err)
	}

	b, ok := server.Get(p.RequestID)
	if !ok || b.ApprovedBy != "operator-a" || b.ApprovedByOS != osUser {
		t.Fatalf("server handle must observe the CLI approval: %+v ok=%v", b, ok)
	}
	if err := server.Consume(p.RequestID, sess, proj, OpCreateMR, payload("x"), rev, "state"); err != nil {
		t.Fatalf("consume after separate-handle approval: %v", err)
	}
}

// TestCrossProcessApproval: the operator approve CLI runs as a separate
// process; the running server must observe its confirmation, and consumption
// before the operator approves stays refused.
func TestCrossProcessApproval(t *testing.T) {
	if os.Getenv("GITLAB_MCP_TEST_APPROVAL_HELPER") != "" {
		runApprovalHelper() // never returns
		return
	}
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := stage(t, s, "state", "x")

	// Before the operator acts: refused, binding unexecuted.
	if err := s.Consume(p.RequestID, sess, proj, OpCreateMR, payload("x"), rev, "state"); !errors.Is(err, ErrNotApproved) {
		t.Fatalf("consume before the operator approves must fail: %v", err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestCrossProcessApproval$") //nolint:gosec // re-executes this test binary as the operator CLI process
	cmd.Env = append(os.Environ(),
		"GITLAB_MCP_TEST_APPROVAL_HELPER=1",
		"GITLAB_MCP_TEST_STORE_DIR="+dir,
		"GITLAB_MCP_TEST_REQUEST_ID="+p.RequestID,
		"GITLAB_MCP_TEST_POLICY_REV="+rev,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("operator approve process: %v: %s", err, out)
	}

	if err := s.Consume(p.RequestID, sess, proj, OpCreateMR, payload("x"), rev, "state"); err != nil {
		t.Fatalf("consume after a separate-process approval: %v", err)
	}
}

// runApprovalHelper acts as the operator approve CLI inside a separate
// process; it never returns.
func runApprovalHelper() {
	s, err := Open(os.Getenv("GITLAB_MCP_TEST_STORE_DIR"))
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper: open: %v\n", err)
		os.Exit(1)
	}
	if err := s.Approve(os.Getenv("GITLAB_MCP_TEST_REQUEST_ID"), "operator-a", osUser, os.Getenv("GITLAB_MCP_TEST_POLICY_REV")); err != nil {
		fmt.Fprintf(os.Stderr, "helper: approve: %v\n", err)
		os.Exit(1)
	}
	os.Exit(0)
}

// TestConcurrentStagesAcrossHandles: staging through two handles at once
// persists every binding (no last-writer-wins loss across processes).
func TestConcurrentStagesAcrossHandles(t *testing.T) {
	dir := t.TempDir()
	a, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}

	const perHandle = 8
	ids := make([]string, 0, 2*perHandle)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, s := range []*Store{a, b} {
		for i := 0; i < perHandle; i++ {
			wg.Add(1)
			go func(s *Store) {
				defer wg.Done()
				p, err := s.Stage(sess, proj, OpCreateMR, payload("x"), rev, "state")
				if err != nil {
					t.Errorf("stage: %v", err)
					return
				}
				mu.Lock()
				ids = append(ids, p.RequestID)
				mu.Unlock()
			}(s)
		}
	}
	wg.Wait()

	fresh, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		if _, ok := fresh.Get(id); !ok {
			t.Fatalf("binding %s lost across concurrent staging", id)
		}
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
	if err := s.Approve(p.RequestID, "operator-a", osUser, rev); err != nil {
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
