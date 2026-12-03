package main

import (
	"bufio"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLocalSessionDurationBounds(t *testing.T) {
	config := filepath.Join(t.TempDir(), "missing.yaml")
	for _, mode := range []string{"serve-local-review", "serve-local-publish"} {
		t.Run(mode, func(t *testing.T) {
			err := runLocalSession(t.Context(), mode, []string{"--config", config, "--session-duration=8h"})
			if !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("8h must pass duration validation and reach config loading: %v", err)
			}
			for _, duration := range []string{"0s", "-1s", "8h1s"} {
				err := runLocalSession(t.Context(), mode, []string{"--config", config, "--session-duration=" + duration})
				if err == nil || !strings.Contains(err.Error(), "at most 8h") {
					t.Errorf("duration %s must fail before config loading: %v", duration, err)
				}
			}
		})
	}
}

func TestLocalReviewCredentialFrame(t *testing.T) {
	const initialize = "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\"}\n"
	const token = "fixture-approved"
	input := bufio.NewReaderSize(strings.NewReader(token+"\n"+initialize), maxLocalTokenBytes+1)
	got, err := awaitLocalReviewToken(t.Context(), input)
	if err != nil || got != token {
		t.Fatalf("could not read the approved credential: %v", err)
	}
	message, err := input.ReadString('\n')
	if err != nil || message != initialize {
		t.Fatal("credential handoff lost or changed the first MCP message")
	}

	for _, tc := range []struct{ name, input string }{
		{"missing credential", ""},
		{"empty credential", "\n"},
		{"MCP sent without Keychain approval", initialize},
		{"unterminated credential", token},
		{"oversized credential", strings.Repeat("x", maxLocalTokenBytes+1) + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := bufio.NewReaderSize(strings.NewReader(tc.input), maxLocalTokenBytes+1)
			if _, err := readLocalReviewToken(input); err == nil {
				t.Fatal("invalid credential allowed")
			}
		})
	}
}

func TestLocalReviewCredentialDeadlineWithOpenPipe(t *testing.T) {
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	defer writer.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := awaitLocalReviewToken(ctx, bufio.NewReader(reader))
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waiting for credential: got %v, want deadline exceeded", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("credential wait depended on the writer closing the pipe")
	}
}
