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
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime/debug"
	"syscall"

	"github.com/gitlab-mcp/gitlab-mcp/internal/config"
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
	showVersion := flag.Bool("version", false, "print the version to stdout and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(version())
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, *configPath); err != nil && !errors.Is(err, context.Canceled) {
		slog.Error("gitlab-mcp exited with error", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, configPath string) error {
	if configPath != "" {
		eff, err := config.Load(configPath)
		if err != nil {
			return err
		}
		slog.Info("organization policy loaded",
			"revision", eff.Revision, "projects", len(eff.Projects))
	} else {
		slog.Info("no organization policy configured; running with defaults")
	}
	v := version()
	slog.Info("serving MCP over stdio", "name", serverName, "version", v)
	return newServer(v).Run(ctx, &mcp.StdioTransport{})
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

func newServer(v string) *mcp.Server {
	return mcp.NewServer(&mcp.Implementation{Name: serverName, Version: v}, nil)
}

func usage() {
	fmt.Fprintf(os.Stderr, `usage:
  gitlab-mcp serve --config <org-policy.yaml>     MCP server over stdio (default)
  gitlab-mcp validate --config <org-policy.yaml>  preflight policy validation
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
