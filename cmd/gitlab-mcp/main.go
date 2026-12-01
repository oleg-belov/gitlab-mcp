// Command gitlab-mcp is a policy-gated MCP server for self-managed GitLab.
//
// It speaks MCP over stdio only: stdout is reserved for protocol traffic and
// all diagnostics go to stderr. The organization policy file is loaded with
// GLM-15; until then --config is only validated for existence.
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

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const serverName = "gitlab-mcp"

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})))

	configPath := flag.String("config", "", "path to the organization policy file (enforced from GLM-15)")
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
		if err := checkConfigPath(configPath); err != nil {
			return err
		}
		slog.Info("organization policy loading lands with GLM-15; running with defaults", "config", configPath)
	}
	v := version()
	slog.Info("serving MCP over stdio", "name", serverName, "version", v)
	return newServer(v).Run(ctx, &mcp.StdioTransport{})
}

func newServer(v string) *mcp.Server {
	return mcp.NewServer(&mcp.Implementation{Name: serverName, Version: v}, nil)
}

// checkConfigPath fails fast on an obviously wrong --config value so operators
// get a clear startup error before any MCP traffic starts.
func checkConfigPath(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if fi.IsDir() {
		return fmt.Errorf("config: %s is a directory, expected a file", path)
	}
	return nil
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
