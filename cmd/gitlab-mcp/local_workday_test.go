package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestWorkdaySharesLifetimeButSeparatesSessions(t *testing.T) {
	root, err := os.MkdirTemp("", "mcp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(root)
	})
	path := filepath.Join(root, "session", "mcp.sock")
	listener, err := openWorkdayListener(path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if second, err := openWorkdayListener(path); err == nil {
		second.Close()
		t.Fatal("a second workday replaced the active socket")
	}
	if socket, err := os.Lstat(path); err != nil || socket.Mode().Perm() != 0o600 {
		t.Fatalf("socket is not private: %v (%v)", socket, err)
	}

	server := newServer("test")
	mcp.AddTool(server, &mcp.Tool{Name: "session"},
		func(_ context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, *struct{}, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: req.Session.ID()}}}, nil, nil
		})
	deadline := time.Now().UTC().Add(time.Second)
	done := make(chan error, 1)
	go func() { done <- serveWorkday(t.Context(), deadline, listener.UnixListener, server) }()
	connect := func() (*mcp.ClientSession, string) {
		t.Helper()
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "fixture", Version: "1"}, nil).Connect(t.Context(),
			&mcp.IOTransport{Reader: conn, Writer: nopCloseWriter{conn}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		result, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "session"})
		if err != nil || result.IsError {
			t.Fatalf("read workday session: %v (%v)", result, err)
		}
		return cs, result.Content[0].(*mcp.TextContent).Text
	}
	first, firstID := connect()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	second, secondID := connect()
	if firstID == "" || secondID == "" || firstID == secondID {
		t.Fatalf("connections need distinct approval bindings: %q and %q", firstID, secondID)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("workday did not end at its wall-clock deadline")
	}
	if _, err := second.CallTool(t.Context(), &mcp.CallToolParams{Name: "session"}); err == nil {
		t.Fatal("a chat could still use GitLab MCP after expiry")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired socket was not removed: %v", err)
	}
}
