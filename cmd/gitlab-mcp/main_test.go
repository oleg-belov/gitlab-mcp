package main

import (
	"context"
	"os"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestInitializeExchange verifies the GLM-04 acceptance rule at the protocol
// level: the served implementation answers an MCP initialize exchange and
// announces itself as gitlab-mcp.
func TestInitializeExchange(t *testing.T) {
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	server := newServer("test-1.0.0")

	ctx := context.Background()
	srvErr := make(chan error, 1)
	go func() { srvErr <- server.Run(ctx, serverTransport) }()

	// Connect performs the MCP initialize handshake and exposes its result.
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect (initialize exchange): %v", err)
	}
	defer session.Close()

	init := session.InitializeResult()
	if init == nil {
		t.Fatal("no initialize result after connect")
	}
	if init.ProtocolVersion == "" {
		t.Fatal("empty protocol version in initialize result")
	}
	if got := init.ServerInfo; got == nil || got.Name != serverName {
		t.Fatalf("server info = %+v, want name %q", got, serverName)
	}
	if got := init.ServerInfo.Version; got != "test-1.0.0" {
		t.Fatalf("server version = %q, want %q", got, "test-1.0.0")
	}
}

func TestVersionFallback(t *testing.T) {
	if v := version(); v == "" {
		t.Fatal("version() returned an empty string")
	}
}

func TestCheckConfigPath(t *testing.T) {
	t.Run("missing file fails", func(t *testing.T) {
		if err := checkConfigPath(t.TempDir() + "/nope.yaml"); err == nil {
			t.Fatal("expected error for missing config file")
		}
	})
	t.Run("directory fails", func(t *testing.T) {
		if err := checkConfigPath(t.TempDir()); err == nil {
			t.Fatal("expected error for directory config path")
		}
	})
	t.Run("existing file passes", func(t *testing.T) {
		path := t.TempDir() + "/org.yaml"
		if err := os.WriteFile(path, []byte("schemaVersion: 1"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := checkConfigPath(path); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
}
