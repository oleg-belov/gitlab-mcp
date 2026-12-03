// Package config loads and validates the operator-owned organization policy
// for gitlab-mcp (GLM-15).
//
// The canonical schema is version 2 (v2.go): a strict, profile-based contract
// with narrowing-only project overrides, offline validation and a policy
// revision. The retired version 1 layout is still parsed for migration
// (v1.go) with its original semantics and revision algorithm. Loading rejects
// unknown keys, duplicate keys, multiple documents, explicit nulls, scalar
// type drift and prohibited YAML constructs before any runtime resource is
// opened. Secrets never live in this file — connection.tokenEnv only names
// the environment variable that carries the GitLab token, and the local
// profiles keep it unset.
package config

import (
	"regexp"
	"sort"
)

// SupportedSchemaVersion is the canonical schema version this release writes
// and qualifies. The retired version 1 layout remains readable for migration
// with its own parser, semantics and revision (v1.go).
const SupportedSchemaVersion = 2

// Operation is a permitted operation class. The organization policy baseline
// gates every tool; project policy may narrow it, never widen it.
type Operation string

const (
	// OpRead covers review reads (branches, compare, MRs, discussions, templates).
	OpRead Operation = "read"
	// OpComment covers MR discussion writes (comments, replies, resolution).
	OpComment Operation = "comment"
	// OpWriteBranch covers bounded fetch, rebase and lease-guarded push.
	OpWriteBranch Operation = "write_branch"
	// OpCreateMR covers merge request creation and edits.
	OpCreateMR Operation = "create_mr"
)

// AllOperations is the complete set, used to validate configured values.
var AllOperations = []Operation{OpRead, OpComment, OpWriteBranch, OpCreateMR}

var (
	envVarRe   = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	projectRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*(/[A-Za-z0-9][A-Za-z0-9._-]*)*$`)
	branchRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	templateRe = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._/-]*$`)
)

func validOperation(op Operation) bool {
	for _, a := range AllOperations {
		if op == a {
			return true
		}
	}
	return false
}

func containsOp(ops []Operation, op Operation) bool {
	for _, o := range ops {
		if o == op {
			return true
		}
	}
	return false
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func sortStrings(ss []string) {
	sort.Strings(ss)
}
