package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/oleg-belov/gitlab-mcp/internal/config"
)

// projectList collects repeated --project flags for init.
type projectList []string

func (p *projectList) String() string { return strings.Join(*p, ",") }

func (p *projectList) Set(value string) error {
	*p = append(*p, value)
	return nil
}

// runInit implements the config generator: print a minimal, valid starter
// policy to stdout. It never writes files, starts services, contacts GitLab
// or asks for credentials, and its output carries no secret values — for the
// stdio profile it names the environment variable, never a token.
func runInit(args []string) {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	profile := fs.String("profile", "", "launch profile: stdio, local-review or shared-review (required)")
	gitlabURL := fs.String("gitlab-url", "", "self-managed GitLab HTTPS origin (required)")
	var projects projectList
	fs.Var(&projects, "project", "exact project path to list; repeatable; without it the policy grants no project access")
	format := fs.String("format", "yaml", "output format: yaml or json")
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}
	out, err := generateConfig(*profile, *gitlabURL, projects, *format)
	if err != nil {
		slog.Error("init failed", "err", err)
		os.Exit(2)
	}
	fmt.Print(out)
}

// generateConfig renders the starter policy and proves it revalidates: the
// output parses through the same strict loader the operator will run, so an
// invalid profile, origin or project path fails here with the parser's own
// field-path diagnostic.
func generateConfig(profile, gitlabURL string, projects []string, format string) (string, error) {
	switch format {
	case "", "yaml", "json":
	default:
		return "", fmt.Errorf("unsupported --format %q (use yaml or json)", format)
	}
	switch p := config.Profile(profile); p {
	case config.ProfileStdio, config.ProfileLocalReview, config.ProfileSharedReview:
	default:
		return "", fmt.Errorf("--profile must be stdio, local-review or shared-review, got %q", profile)
	}
	for _, project := range projects {
		if strings.ContainsAny(project, " \t") {
			return "", fmt.Errorf("--project must be an exact \"group/project\" path, got %q", project)
		}
	}

	var raw string
	switch format {
	case "json":
		raw = initJSON(profile, gitlabURL, projects)
	default:
		raw = initYAML(profile, gitlabURL, projects)
	}
	// The generated file must revalidate before it reaches stdout.
	if _, err := config.Parse([]byte(raw)); err != nil {
		return "", fmt.Errorf("generated config does not validate: %w", err)
	}
	return raw, nil
}

func initYAML(profile, gitlabURL string, projects []string) string {
	var b strings.Builder
	b.WriteString("schemaVersion: 2\n\n")
	fmt.Fprintf(&b, "profile: %s\n\n", profile)
	b.WriteString("connection:\n")
	fmt.Fprintf(&b, "  gitlabUrl: %s\n", gitlabURL)
	if config.Profile(profile) == config.ProfileStdio {
		b.WriteString("  # The stdio server reads the credential from this environment variable.\n")
		b.WriteString("  tokenEnv: GITLAB_MCP_TOKEN\n")
	}
	b.WriteString("\npolicy:\n  projects:\n")
	if len(projects) == 0 {
		// An empty allowlist is explicit: no project access until a path is
		// listed here.
		b.WriteString("    {}\n")
		return b.String()
	}
	for _, project := range projects {
		fmt.Fprintf(&b, "    %s: {}\n", project)
	}
	return b.String()
}

func initJSON(profile, gitlabURL string, projects []string) string {
	conn := map[string]any{"gitlabUrl": gitlabURL}
	if config.Profile(profile) == config.ProfileStdio {
		conn["tokenEnv"] = "GITLAB_MCP_TOKEN"
	}
	projectMap := map[string]any{}
	for _, project := range projects {
		projectMap[project] = map[string]any{}
	}
	doc := map[string]any{
		"schemaVersion": config.SupportedSchemaVersion,
		"profile":       profile,
		"connection":    conn,
		"policy":        map[string]any{"projects": projectMap},
	}
	buf, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		// Marshaling a plain-data literal cannot fail; keep the shape honest.
		panic(errors.New("init: json marshal failed: " + err.Error()))
	}
	return string(buf) + "\n"
}

// validateConfigured loads the policy file and renders the summary in the
// requested format. It performs no GitLab access and never includes a token
// value: the summary names the token environment variable and whether it is
// set, nothing more.
func validateConfigured(path, format string) (string, error) {
	switch format {
	case "", "text", "json":
	default:
		return "", fmt.Errorf("unsupported --format %q (use text or json)", format)
	}
	eff, err := config.Load(path)
	if err != nil {
		return "", err
	}
	s := eff.Summarize()
	if format == "json" {
		buf, err := json.MarshalIndent(s, "", "  ")
		if err != nil {
			return "", err
		}
		return string(buf) + "\n", nil
	}
	rendered := s.Render()
	if s.DeprecatedSchema {
		rendered = "note: this file uses the deprecated schema 1 layout, accepted for migration this release.\n" +
			"note: " + config.V1MigrationHint + "\n" + rendered
	}
	return rendered, nil
}

// runDoctor prints the policy intent loaded from the file and states exactly
// which checks have and have not run. It is offline by default: no GitLab
// request, no TLS handshake and no Keychain prompt. Runtime status, GitLab
// access and the running server's revision are labeled not checked.
func runDoctor(args []string) {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	cfgPath := fs.String("config", "", "path to the organization policy file (required)")
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}
	if *cfgPath == "" {
		fs.Usage()
		os.Exit(2)
	}
	eff, err := config.Load(*cfgPath)
	if err != nil {
		slog.Error("policy validation failed", "err", err)
		os.Exit(1)
	}
	fmt.Print(doctorReport(eff, os.Getenv(eff.Connection.TokenEnv) != ""))
}

// doctorReport renders the offline doctor report. Load failures are handled
// by the caller; this function only describes a successfully loaded policy.
func doctorReport(eff *config.Effective, tokenEnvSet bool) string {
	var b strings.Builder
	s := eff.Summarize()
	fmt.Fprintf(&b, "schema:             %d\n", s.SchemaVersion)
	if s.DeprecatedSchema {
		fmt.Fprintf(&b, "profile:            %s (implied by the deprecated schema 1 layout; schema 1 stays accepted for migration)\n", s.Profile)
	} else {
		fmt.Fprintf(&b, "profile:            %s\n", s.Profile)
	}
	fmt.Fprintf(&b, "credential source:  %s\n", s.CredentialSource)
	fmt.Fprintf(&b, "policy from file:   revision %s\n", s.Revision)
	if s.TokenEnv != "" {
		fmt.Fprintf(&b, "token env:          %s (set: %v)\n", s.TokenEnv, tokenEnvSet)
	}
	for _, p := range s.Projects {
		fmt.Fprintf(&b, "project %s: operations %v, target %s\n", p.ID, p.Operations, p.DefaultTarget)
	}
	if len(s.Projects) == 0 {
		b.WriteString("projects:           none listed — no project access until policy.projects names one\n")
	}
	fmt.Fprintf(&b, "anything not listed above is blocked by policy; a denied request makes no GitLab call\n")
	fmt.Fprintf(&b, "runtime status:     not checked (offline doctor)\n")
	fmt.Fprintf(&b, "gitlab access:      not checked (offline doctor)\n")
	fmt.Fprintf(&b, "running revision:   not checked (compare after restart)\n")
	fmt.Fprintf(&b, "next: %s\n", doctorNextStep(eff.Profile))
	return b.String()
}

// doctorNextStep names the precise launch step for the profile. It never
// instructs pasting a token; the existing runbooks own the secret handling.
func doctorNextStep(p config.Profile) string {
	switch p {
	case config.ProfileStdio:
		return "set the environment variable named by connection.tokenEnv from your secret store, then start gitlab-mcp serve --config <file>"
	case config.ProfileLocalReview:
		return "launch through the local Keychain runbook (docs/runbooks/local-review.md); the launcher supplies the credential"
	default:
		return "start serve-http with the TLS material from the gateway runbook (docs/runbooks/shared-http.md); the gateway supplies user credentials"
	}
}
