package main

import (
	"context"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oleg-belov/gitlab-mcp/internal/capabilities"
	"github.com/oleg-belov/gitlab-mcp/internal/config"
	"github.com/oleg-belov/gitlab-mcp/internal/gitlab"
	"github.com/oleg-belov/gitlab-mcp/internal/tools"
)

const gatePolicy = `
schemaVersion: 2
profile: stdio
connection:
  gitlabUrl: https://gitlab.example.internal
  tokenEnv: GITLAB_MCP_TOKEN
policy:
  defaults:
    operations: [read, comment, write_branch, create_mr]
    requiredApprovals: 1
  projects:
    platform/sandbox: {}
`

// TestValidateLaunchFlags: the write gate is fail closed — staged writes need
// the policy, the approval ledger and the explicit qualified-profile
// attestation together.
func TestValidateLaunchFlags(t *testing.T) {
	cases := []struct {
		name          string
		configPath    string
		approvalStore string
		enableWrites  bool
		workspaceDir  string
		wantErr       string // empty = must validate
	}{
		{"read only launch", "policy.yaml", "", false, "", ""},
		{"defaults without config", "", "", false, "", ""},
		{"store alone refuses", "policy.yaml", "/tmp/store", false, "", "--enable-writes"},
		{"attestation alone refuses", "policy.yaml", "", true, "", "--approval-store"},
		{"workspace alone refuses", "policy.yaml", "", false, "/tmp/ws", "--enable-writes"},
		{"writes without config refuse", "", "/tmp/store", true, "", "require --config"},
		{"attested write launch", "policy.yaml", "/tmp/store", true, "", ""},
		{"attested write launch with workspace", "policy.yaml", "/tmp/store", true, "/tmp/ws", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateLaunchFlags(tc.configPath, tc.approvalStore, tc.enableWrites, tc.workspaceDir)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("expected the launch to validate, got: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected an error containing %q, got: %v", tc.wantErr, err)
			}
		})
	}
}

// gateSession builds a stdio server exactly as run() wires it and returns an
// in-memory client session for tool-list assertions.
func gateSession(t *testing.T, enableWrites, withWorkspace bool) *mcp.ClientSession {
	t.Helper()
	eff, err := config.Parse([]byte(gatePolicy))
	if err != nil {
		t.Fatal(err)
	}
	client, err := gitlab.New(gitlab.Options{Origin: eff.Connection.GitlabURL, Token: "gate-test"})
	if err != nil {
		t.Fatal(err)
	}
	deps := tools.Deps{
		Effective: eff,
		GitLab:    client,
		Gate:      capabilities.NewGate(eff, client),
	}

	server := newServer("gate-test")
	tools.Register(server, deps)
	if enableWrites {
		workspace := ""
		if withWorkspace {
			workspace = t.TempDir()
		}
		if err := enableWriteTools(server, &deps, t.TempDir(), workspace); err != nil {
			t.Fatal(err)
		}
	}

	st, ct := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = server.Run(ctx, st) }()
	mc := mcp.NewClient(&mcp.Implementation{Name: "gate-test-client", Version: "0"}, nil)
	session, err := mc.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func toolNames(t *testing.T, sess *mcp.ClientSession) map[string]bool {
	t.Helper()
	res, err := sess.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	names := make(map[string]bool, len(res.Tools))
	for _, tool := range res.Tools {
		names[tool.Name] = true
	}
	return names
}

var writeTools = []string{
	"stage_create_mr", "stage_update_mr", "stage_add_discussion",
	"stage_reply", "stage_resolve_thread", "execute_write",
}

// TestWriteGateRegistration: write tools are advertised only after the double
// opt-in, and rebase only with a managed workspace attached.
func TestWriteGateRegistration(t *testing.T) {
	t.Run("read-only launch advertises no write tools", func(t *testing.T) {
		names := toolNames(t, gateSession(t, false, false))
		if !names["get_branch"] {
			t.Fatal("read tools must stay registered")
		}
		for _, want := range append(append([]string{}, writeTools...), "stage_rebase_publish") {
			if names[want] {
				t.Fatalf("%s must not be advertised on a read-only launch", want)
			}
		}
	})

	t.Run("attested launch registers writes without rebase", func(t *testing.T) {
		names := toolNames(t, gateSession(t, true, false))
		for _, want := range writeTools {
			if !names[want] {
				t.Fatalf("%s must be advertised on an attested write launch", want)
			}
		}
		if names["stage_rebase_publish"] {
			t.Fatal("stage_rebase_publish must not be advertised without a managed workspace")
		}
	})

	t.Run("workspace advertises rebase", func(t *testing.T) {
		names := toolNames(t, gateSession(t, true, true))
		if !names["stage_rebase_publish"] {
			t.Fatal("stage_rebase_publish must be advertised with a managed workspace")
		}
	})
}
