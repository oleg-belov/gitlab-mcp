package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestDiscoverExchange(t *testing.T) {
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server := newServer("test-1.0.0")

	ctx := t.Context()
	go func() { _ = server.Run(ctx, serverTransport) }()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, clientTransport, &mcp.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
	if err != nil {
		t.Fatalf("client connect (discovery): %v", err)
	}
	defer session.Close()

	init := session.InitializeResult()
	if init == nil || init.ProtocolVersion != "2026-07-28" {
		t.Fatalf("expected MCP 2026-07-28 after discovery, got %+v", init)
	}
	if got := init.ServerInfo; got == nil || got.Name != serverName {
		t.Fatalf("server info = %+v, want name %q", got, serverName)
	}
	if got := init.ServerInfo.Version; got != "test-1.0.0" {
		t.Fatalf("server version = %q, want %q", got, "test-1.0.0")
	}
	for _, want := range []string{"get_merge_request", "get_mr_diff", "list_mr_discussions", "review_mr"} {
		if !strings.Contains(init.Instructions, want) {
			t.Errorf("server instructions missing %q", want)
		}
	}
}

func TestRejectLegacyProtocol(t *testing.T) {
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server := newServer("test")
	ctx := t.Context()
	go func() { _ = server.Run(ctx, serverTransport) }()

	client := mcp.NewClient(&mcp.Implementation{Name: "legacy-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, clientTransport, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err == nil {
		_ = session.Close()
		t.Fatal("server accepted the old initialize handshake")
	}
	var rpcErr *jsonrpc.Error
	if !errors.As(err, &rpcErr) || rpcErr.Code != mcp.CodeUnsupportedProtocolVersion {
		t.Fatalf("expected an unsupported protocol error, got %v", err)
	}
}

func TestVersionFallback(t *testing.T) {
	if v := version(); v == "" {
		t.Fatal("version() returned an empty string")
	}
}

func TestRunRejectsInvalidConfig(t *testing.T) {
	// run() loads the organization policy at startup; a malformed file must
	// fail before any MCP traffic starts.
	if err := run(context.Background(), t.TempDir()+"/missing.yaml", "", false, ""); err == nil {
		t.Fatal("expected error for missing config file")
	}
	bad := t.TempDir() + "/bad.yaml"
	if err := os.WriteFile(bad, []byte("schemaVersion: 7\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(context.Background(), bad, "", false, ""); err == nil {
		t.Fatal("expected error for unsupported schema version")
	}
}
