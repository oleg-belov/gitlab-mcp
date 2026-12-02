package main

import (
	"bufio"
	"strings"
	"testing"
)

func TestLocalReviewCredentialFrame(t *testing.T) {
	const initialize = "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"initialize\"}\n"
	const token = "fixture-approved"
	input := bufio.NewReaderSize(strings.NewReader(token+"\n"+initialize), maxLocalTokenBytes+1)
	got, err := readLocalReviewToken(input)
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
