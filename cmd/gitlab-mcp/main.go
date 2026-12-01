// Command gitlab-mcp is a policy-gated MCP server for self-managed GitLab.
//
// It speaks MCP over stdio only: stdout is reserved for protocol traffic and
// all diagnostics go to stderr.
//
// Subcommands:
//
//	serve     run the MCP server over stdio (default)
//	validate  load and validate an organization policy file without GitLab
//	          access, printing the redacted effective policy summary
//	approve   operator-only confirmation of a staged write (outside the agent)
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/gitlab-mcp/gitlab-mcp/internal/approval"
	"github.com/gitlab-mcp/gitlab-mcp/internal/capabilities"
	"github.com/gitlab-mcp/gitlab-mcp/internal/config"
	"github.com/gitlab-mcp/gitlab-mcp/internal/gitlab"
	"github.com/gitlab-mcp/gitlab-mcp/internal/tools"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const serverName = "gitlab-mcp"

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})))

	// Subcommand dispatch: everything after argv[1] belongs to the command.
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "validate":
			runValidate(os.Args[2:])
			return
		case "approve":
			runApprove(os.Args[2:])
			return
		case "serve":
			os.Args = append(os.Args[:1], os.Args[2:]...)
		case "-h", "--help", "help":
			usage()
			return
		default:
			// Flags may precede the subcommand only for serve; treat any
			// leading "--…" as serve flags (default command).
			if !isFlag(os.Args[1]) {
				slog.Error("unknown subcommand", "cmd", os.Args[1])
				usage()
				os.Exit(2)
			}
		}
	}

	configPath := flag.String("config", "", "path to the organization policy file")
	approvalStore := flag.String("approval-store", "", "directory for the operator approval ledger; enables write tools (qualified Docker launch profile only)")
	showVersion := flag.Bool("version", false, "print the version to stdout and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(version())
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, *configPath, *approvalStore); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("gitlab-mcp exited with error", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, configPath, approvalStore string) error {
	server := newServer(version())

	if configPath != "" {
		deps, err := buildDeps(configPath)
		if err != nil {
			return err
		}
		tools.Register(server, deps)
		tools.RegisterPrompts(server, deps)
		slog.Info("review-read tools and workflow prompts registered",
			"projects", len(deps.Effective.Projects), "revision", deps.Effective.Revision)

		if approvalStore != "" {
			ledger, err := approval.Open(approvalStore)
			if err != nil {
				return err
			}
			deps.Ledger = ledger
			tools.RegisterWrites(server, deps)
			slog.Info("write tools registered (operator-approved writes)", "store", approvalStore)
		} else {
			slog.Info("no approval store configured; server stays read-only")
		}
	} else {
		slog.Info("no organization policy configured; running with defaults and no tools")
	}

	v := version()
	slog.Info("serving MCP over stdio", "name", serverName, "version", v)
	return server.Run(ctx, &mcp.StdioTransport{})
}

// buildDeps resolves policy, secrets and the GitLab boundary once at startup.
// Secrets come from the environment only; missing secrets fail closed.
func buildDeps(configPath string) (tools.Deps, error) {
	eff, err := config.Load(configPath)
	if err != nil {
		return tools.Deps{}, err
	}
	token := os.Getenv(eff.File.Gitlab.TokenEnv)
	if token == "" {
		return tools.Deps{}, fmt.Errorf(
			"secret: environment variable %s is not set (reads require a dedicated GitLab token)",
			eff.File.Gitlab.TokenEnv)
	}
	var caCert []byte
	if path := eff.File.Gitlab.CACertificate; path != "" {
		if caCert, err = os.ReadFile(path); err != nil { //nolint:gosec // operator-configured path
			return tools.Deps{}, fmt.Errorf("ca certificate: %w", err)
		}
	}
	var proxy func(*http.Request) (*url.URL, error)
	if proxyURL := eff.File.Gitlab.Proxy; proxyURL != "" {
		u, err := url.Parse(proxyURL)
		if err != nil {
			return tools.Deps{}, fmt.Errorf("gitlab.proxy: %w", err)
		}
		proxy = http.ProxyURL(u)
	}
	client, err := gitlab.New(gitlab.Options{
		Origin:     eff.File.Gitlab.Origin,
		PathPrefix: eff.File.Gitlab.PathPrefix,
		CACert:     caCert,
		Token:      token,
		Proxy:      proxy,
	})
	if err != nil {
		return tools.Deps{}, err
	}
	return tools.Deps{
		Effective: eff,
		GitLab:    client,
		Gate:      capabilities.NewGate(eff, client),
	}, nil
}

// runValidate implements the preflight command: full policy validation and a
// redacted effective-policy summary without any GitLab access.
func runValidate(args []string) {
	fs := flag.NewFlagSet("validate", flag.ExitOnError)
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
	fmt.Print(eff.Summarize().Render())
}

// runApprove implements the operator-only approval channel (GLM-10, ADR-0001):
// it runs on the operator's shell, outside the agent's tools and execution
// context, and confirms exactly one staged write binding.
func runApprove(args []string) {
	fs := flag.NewFlagSet("approve", flag.ExitOnError)
	storeDir := fs.String("store", "", "approval store directory the server was started with (required)")
	id := fs.String("id", "", "request id from the staged preview (required)")
	operator := fs.String("operator", "", "operator identity recorded in the audit trail (required)")
	policyRev := fs.String("policy-revision", "", "policy revision the server is running (required; printed at startup and by validate)")
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}
	if *storeDir == "" || *id == "" || *operator == "" || *policyRev == "" {
		fs.Usage()
		os.Exit(2)
	}
	store, err := approval.Open(*storeDir)
	if err != nil {
		slog.Error("approval store unavailable", "err", err)
		os.Exit(1)
	}
	if err := store.Approve(*id, *operator, *policyRev); err != nil {
		slog.Error("approval refused", "err", err)
		os.Exit(1)
	}
	b, ok := store.Get(*id)
	if !ok {
		slog.Error("request vanished", "id", *id)
		os.Exit(1)
	}
	fmt.Printf("approved %s: operation=%s project=%s expires=%s\n",
		b.RequestID, b.Operation, b.Project, b.ExpiresAt.Format(time.RFC3339))
}

func newServer(v string) *mcp.Server {
	return mcp.NewServer(&mcp.Implementation{Name: serverName, Version: v}, nil)
}

func usage() {
	fmt.Fprintf(os.Stderr, `usage:
  gitlab-mcp serve --config <org-policy.yaml>     MCP server over stdio (default)
  gitlab-mcp validate --config <org-policy.yaml>  preflight policy validation
  gitlab-mcp approve --store <dir> --id <req> --operator <name> --policy-revision <rev>
                                                  operator-only write approval (outside the agent)
  gitlab-mcp --version
`)
}

func isFlag(s string) bool {
	return len(s) > 1 && s[0] == '-'
}

// version reports the module version from build info (go install), or "dev"
// for plain builds.
func version() string {
	if info, ok := debug.ReadBuildInfo(); ok &&
		info.Main.Version != "" && info.Main.Version != "(devel)" {
		return info.Main.Version
	}
	return "dev"
}
