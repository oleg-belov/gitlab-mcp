// Command gitlab-mcp is a policy-gated MCP server for self-managed GitLab.
//
// The default transport is stdio. The shared HTTPS backend serves read tools
// behind an authenticated organization gateway. Diagnostics go to stderr.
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
	"os/user"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oleg-belov/gitlab-mcp/internal/approval"
	"github.com/oleg-belov/gitlab-mcp/internal/capabilities"
	"github.com/oleg-belov/gitlab-mcp/internal/config"
	"github.com/oleg-belov/gitlab-mcp/internal/gitlab"
	"github.com/oleg-belov/gitlab-mcp/internal/gitwork"
	"github.com/oleg-belov/gitlab-mcp/internal/tools"
)

const (
	serverName      = "gitlab-mcp"
	protocolVersion = "2026-07-28"
)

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
		case "init":
			runInit(os.Args[2:])
			return
		case "doctor":
			runDoctor(os.Args[2:])
			return
		case "approve":
			runApprove(os.Args[2:])
			return
		case "serve-local-review", "serve-local-publish":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := runLocalSession(ctx, os.Args[1], os.Args[2:]); err != nil && !errors.Is(err, context.Canceled) {
				slog.Error("gitlab-mcp local session exited with error", "err", err)
				os.Exit(1)
			}
			return
		case "connect-local":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := runLocalConnector(ctx, os.Args[2:]); err != nil && !errors.Is(err, context.Canceled) {
				slog.Error("gitlab-mcp connector exited with error", "err", err)
				os.Exit(1)
			}
			return
		case "serve-http":
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			if err := runHTTP(ctx, os.Args[2:]); err != nil {
				slog.Error("gitlab-mcp HTTPS server exited with error", "err", err)
				os.Exit(1)
			}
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
	approvalStore := flag.String("approval-store", "", "directory for the operator approval ledger; write tools additionally require --enable-writes")
	enableWrites := flag.Bool("enable-writes", false, "register staged write tools; asserts the qualified launch profile (GLM-09) — see docs/runbooks/egress.md")
	workspaceDir := flag.String("workspace-dir", "", "managed git workspace directory for rebase publication; requires --enable-writes")
	showVersion := flag.Bool("version", false, "print the version to stdout and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(version())
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, *configPath, *approvalStore, *enableWrites, *workspaceDir); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("gitlab-mcp exited with error", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, configPath, approvalStore string, enableWrites bool, workspaceDir string) error {
	if err := validateLaunchFlags(configPath, approvalStore, enableWrites, workspaceDir); err != nil {
		return err
	}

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

		if enableWrites {
			if err := enableWriteTools(server, &deps, approvalStore, workspaceDir); err != nil {
				return err
			}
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

// validateLaunchFlags enforces the fail-closed write gate: staged writes need
// the organization policy, the operator approval ledger, and the explicit
// qualified-profile attestation (--enable-writes) together.
func validateLaunchFlags(configPath, approvalStore string, enableWrites bool, workspaceDir string) error {
	if configPath == "" {
		if approvalStore != "" || enableWrites || workspaceDir != "" {
			return errors.New("--approval-store, --enable-writes and --workspace-dir require --config")
		}
		return nil
	}
	if enableWrites && approvalStore == "" {
		return errors.New("--enable-writes requires --approval-store: staged writes need the operator approval ledger")
	}
	if approvalStore != "" && !enableWrites {
		return errors.New("--approval-store alone does not enable writes: pass --enable-writes to attest the qualified launch profile (GLM-09; see docs/runbooks/egress.md)")
	}
	if workspaceDir != "" && !enableWrites {
		return errors.New("--workspace-dir requires --enable-writes")
	}
	return nil
}

// enableWriteTools attaches the operator approval ledger and, when a
// workspace directory is configured, the managed git workspace, then
// registers the staged write tools. The caller has already validated the
// double opt-in gate.
func enableWriteTools(server *mcp.Server, deps *tools.Deps, approvalStore, workspaceDir string) error {
	ledger, err := approval.Open(approvalStore)
	if err != nil {
		return err
	}
	deps.Ledger = ledger
	if workspaceDir != "" {
		ws, err := gitwork.NewWorkspace(workspaceDir, gitwork.Remote{
			URL:      deps.Effective.Connection.GitlabURL,
			TokenEnv: deps.Effective.Connection.TokenEnv,
		})
		if err != nil {
			return err
		}
		deps.Git = ws
		slog.Info("managed git workspace attached", "dir", workspaceDir)
	} else {
		slog.Info("no git workspace configured: rebase publication stays unavailable (pass --workspace-dir)")
	}
	tools.RegisterWrites(server, *deps)
	slog.Info("write tools registered: operator attests the qualified launch profile (GLM-09); see docs/runbooks/egress.md",
		"store", approvalStore, "revision", deps.Effective.Revision)
	return nil
}

// warnLegacySchema tells the operator on stderr that the loaded policy uses
// the retired schema 1 layout, which stays accepted for migration this
// release. The note names what still behaves differently on this entry
// point, so migration stays deliberate. It never carries policy values.
func warnLegacySchema(eff *config.Effective, entry, note string) {
	if !eff.LegacySchema() {
		return
	}
	slog.Warn("deprecated schema 1 policy accepted for migration; move to schemaVersion 2 (docs/config/reference.md carries the mapping)",
		"entry", entry, "note", note)
}

// buildDeps resolves policy, credentials and the GitLab boundary for stdio.
// The stdio entry point honors the stdio profile and, for migration, the
// retired schema 1 layout (which predates profiles and resolves to stdio).
func buildDeps(configPath string) (tools.Deps, error) {
	eff, err := config.Load(configPath)
	if err != nil {
		return tools.Deps{}, err
	}
	if !eff.LegacySchema() && eff.Profile != config.ProfileStdio {
		return tools.Deps{}, fmt.Errorf("serve (stdio) requires profile: stdio; this policy declares %q", eff.Profile)
	}
	warnLegacySchema(eff, "serve (stdio)",
		"connection.tokenEnv stays required and names the GitLab credential environment variable; migrate to profile stdio")
	tokenEnv := eff.Connection.TokenEnv
	if tokenEnv == "" {
		return tools.Deps{}, errors.New("stdio requires connection.tokenEnv to name the GitLab credential environment variable")
	}
	token := os.Getenv(tokenEnv)
	if token == "" {
		return tools.Deps{}, fmt.Errorf(
			"secret: environment variable %s is not set (stdio requires a GitLab token)", tokenEnv)
	}
	client, err := newGitLabClient(eff, token)
	if err != nil {
		return tools.Deps{}, err
	}
	return newToolDeps(eff, client), nil
}

func newGitLabClient(eff *config.Effective, token string) (*gitlab.Client, error) {
	var caCert []byte
	if path := eff.Connection.CACertificate; path != "" {
		var err error
		if caCert, err = os.ReadFile(path); err != nil { //nolint:gosec // operator-configured path
			return nil, fmt.Errorf("ca certificate: %w", err)
		}
	}
	var proxy func(*http.Request) (*url.URL, error)
	if proxyURL := eff.Connection.Proxy; proxyURL != "" {
		u, err := url.Parse(proxyURL)
		if err != nil {
			return nil, errors.New("connection.proxy must be a valid proxy URL")
		}
		proxy = http.ProxyURL(u)
	}
	return gitlab.New(gitlab.Options{
		Origin:     eff.Connection.GitlabURL,
		PathPrefix: eff.Connection.PathPrefix,
		CACert:     caCert,
		Token:      token,
		Proxy:      proxy,
	})
}

func newToolDeps(eff *config.Effective, client *gitlab.Client) tools.Deps {
	return tools.Deps{
		Effective: eff,
		GitLab:    client,
		Gate:      capabilities.NewGate(eff, client),
	}
}

// runValidate implements the preflight command: full policy validation and a
// redacted effective-policy summary without any GitLab access. Diagnostics
// go to stderr; the summary goes to stdout so it stays redirectable.
func runValidate(args []string) {
	fs := flag.NewFlagSet("validate", flag.ExitOnError)
	cfgPath := fs.String("config", "", "path to the organization policy file (required)")
	format := fs.String("format", "text", "summary format: text or json")
	if err := fs.Parse(args); err != nil {
		os.Exit(2)
	}
	if *cfgPath == "" {
		fs.Usage()
		os.Exit(2)
	}
	out, err := validateConfigured(*cfgPath, *format)
	if err != nil {
		slog.Error("policy validation failed", "err", err)
		os.Exit(1)
	}
	fmt.Print(out)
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
	osIdentity, err := operatorOSIdentity()
	if err != nil {
		slog.Error("operator OS identity unavailable", "err", err)
		os.Exit(1)
	}
	if err := store.Approve(*id, *operator, osIdentity, *policyRev); err != nil {
		slog.Error("approval refused", "err", err)
		os.Exit(1)
	}
	b, ok := store.Get(*id)
	if !ok {
		slog.Error("request vanished", "id", *id)
		os.Exit(1)
	}
	fmt.Printf("approved %s: operation=%s project=%s approved-by=%s (%s) expires=%s\n",
		b.RequestID, b.Operation, b.Project, b.ApprovedBy, b.ApprovedByOS, b.ExpiresAt.Format(time.RFC3339))
}

// operatorOSIdentity reports the shell identity of the approving operator
// for the audit trail. The CLI runs on the operator's shell, outside the
// agent's execution context; the identity is recorded alongside the
// operator-supplied name.
func operatorOSIdentity() (string, error) {
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s (uid=%s)", u.Username, u.Uid), nil
}

func newServer(v string) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: serverName, Version: v}, &mcp.ServerOptions{
		Instructions:              tools.ReviewInstructions,
		SupportedProtocolVersions: []string{protocolVersion},
	})
	// The SDK's version list constrains discovery, but its initialize handler
	// still accepts the older handshake. Require a current request envelope.
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if params := req.GetParams(); params != nil && params.GetMeta()[mcp.MetaKeyProtocolVersion] == protocolVersion {
				return next(ctx, method, req)
			}
			return nil, &jsonrpc.Error{
				Code:    mcp.CodeUnsupportedProtocolVersion,
				Message: "gitlab-mcp requires MCP " + protocolVersion,
			}
		}
	})
	return server
}

func usage() {
	fmt.Fprintf(os.Stderr, `usage:
  gitlab-mcp serve --config <org-policy.yaml>     MCP server over stdio (default)
                                                  add --approval-store <dir> --enable-writes
                                                  [--workspace-dir <dir>] for operator-approved
                                                  writes; --enable-writes attests the qualified
                                                  launch profile (GLM-09; docs/runbooks/egress.md)
  gitlab-mcp serve-http --help                    shared read-only HTTPS MCP backend
  gitlab-mcp serve-local-review --help            approved-credential pipe and read-only stdio session
  gitlab-mcp serve-local-publish --help           approved-credential pipe and staged local publishing
  gitlab-mcp connect-local --socket <path>       connect Codex to an active workday
  gitlab-mcp init --profile <p> --gitlab-url <url>
                                                  print a minimal valid starter policy to stdout
                                                  [--project <group/project>]... [--format yaml|json]
  gitlab-mcp validate --config <org-policy.yaml>  preflight policy validation
                                                  [--format text|json]
  gitlab-mcp doctor --config <org-policy.yaml>    offline policy intent, next steps, not-checked labels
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
