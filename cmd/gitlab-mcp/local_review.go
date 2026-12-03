package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oleg-belov/gitlab-mcp/internal/approval"
	"github.com/oleg-belov/gitlab-mcp/internal/capabilities"
	"github.com/oleg-belov/gitlab-mcp/internal/config"
	"github.com/oleg-belov/gitlab-mcp/internal/gitwork"
	"github.com/oleg-belov/gitlab-mcp/internal/tools"
)

const (
	localApprovalWait      = 3 * time.Minute
	defaultLocalSessionTTL = 15 * time.Minute
	maxLocalSessionTTL     = 8 * time.Hour
	maxLocalTokenBytes     = 1024
)

var localReviewToken = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)

func runLocalSession(ctx context.Context, mode string, args []string) error {
	publish := mode == "serve-local-publish"
	flags := flag.NewFlagSet(mode, flag.ContinueOnError)
	configPath := flags.String("config", "", "policy for one project (required)")
	var store, prefix, name, email, workdaySocket string
	var enableWrites, clientApproval bool
	if publish {
		flags.StringVar(&store, "approval-store", "", "operator-only approval ledger directory")
		flags.StringVar(&prefix, "branch-prefix", "feature/", "required destination branch prefix")
		flags.StringVar(&name, "author-name", "", "operator-configured Git author name")
		flags.StringVar(&email, "author-email", "", "operator-configured Git author email")
		flags.BoolVar(&enableWrites, "enable-writes", false, "enable the approved local publish workflow")
		flags.BoolVar(&clientApproval, "client-approval", false, "request write confirmation from the trusted MCP client")
		flags.StringVar(&workdaySocket, "workday-socket", "", "owner-only Unix socket shared by Codex chats")
	}
	duration := flags.Duration("session-duration", defaultLocalSessionTTL, "approved connection lifetime, at most 8h")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *configPath == "" || flags.NArg() != 0 {
		return fmt.Errorf("%s requires --config", mode)
	}
	if *duration <= 0 || *duration > maxLocalSessionTTL {
		return fmt.Errorf("%s --session-duration must be greater than zero and at most 8h", mode)
	}
	if workdaySocket != "" && !clientApproval {
		return errors.New("--workday-socket requires --client-approval")
	}
	eff, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	// The local launcher paths honor the local-review profile and, for
	// migration, the retired schema 1 layout (which predates profiles): a
	// policy on the wrong entry point is refused rather than guessed.
	if !eff.LegacySchema() && eff.Profile != config.ProfileLocalReview {
		return fmt.Errorf("%s requires profile: local-review; this policy declares %q", mode, eff.Profile)
	}
	if eff.LegacySchema() {
		warnLegacySchema(eff, mode,
			"one readable project and an unset tokenEnv stay required; migrate to profile local-review")
	}
	if len(eff.Projects) != 1 || eff.Connection.TokenEnv != "" || !eff.Projects[0].Allows(config.OpRead) {
		return fmt.Errorf("%s requires one readable project and an unset connection.tokenEnv", mode)
	}
	rules := eff.Projects[0]
	if !publish && len(rules.Operations) != 1 {
		return errors.New("serve-local-review requires a read-only policy")
	}
	if publish {
		if !enableWrites || store == "" || name == "" || email == "" ||
			!strings.HasSuffix(prefix, "/") || gitwork.ValidateRef(prefix+"probe") != nil {
			return errors.New("serve-local-publish requires --enable-writes, an approval store, a valid branch prefix, and Git author identity")
		}
		if !rules.Allows(config.OpWriteBranch) ||
			!rules.Allows(config.OpCreateMR) || rules.RequiredApprovals != 1 {
			return errors.New("serve-local-publish requires read, write_branch and create_mr with one approval; comment is optional")
		}
		if !strings.Contains(rules.ID, "/") || eff.Connection.Proxy != "" || runtime.GOOS != "linux" {
			return errors.New("serve-local-publish requires a project path, direct HTTPS, and the Linux Docker image")
		}
	}

	// The Mac launcher writes an approved Keychain value before relaying
	// stdio. Reuse the same reader so any buffered MCP bytes are preserved.
	wait, stopWaiting := context.WithTimeout(ctx, localApprovalWait)
	input := bufio.NewReaderSize(os.Stdin, maxLocalTokenBytes+1)
	token, err := awaitLocalReviewToken(wait, input)
	stopWaiting()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return errors.New("timed out waiting for a local review credential")
		}
		return err
	}

	deadline := time.Now().UTC().Add(*duration)
	session, end := context.WithDeadline(ctx, deadline)
	defer end()
	client, err := newGitLabClient(eff, token)
	if err != nil {
		return err
	}
	deps := tools.Deps{
		Effective:      eff,
		GitLab:         client,
		Gate:           capabilities.NewLocalReviewGate(eff, client),
		LocalPublish:   publish,
		ClientApproval: clientApproval,
	}
	project := eff.Projects[0].ID
	check, cancel := context.WithTimeout(session, 12*time.Second)
	err = deps.Gate.Authorize(check, project, config.OpRead)
	cancel()
	if err != nil {
		return fmt.Errorf("could not verify read access to %q: %w", project, err)
	}

	server := newServer(version())
	tools.Register(server, deps)
	tools.RegisterPrompts(server, deps)
	if publish {
		deps.Ledger, err = approval.Open(store)
		if err != nil {
			return err
		}
		root, err := os.MkdirTemp("", "gitlab-mcp-publish-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(root)
		remote := strings.TrimRight(eff.Connection.GitlabURL, "/") + eff.Connection.PathPrefix + "/" + project + ".git"
		publisher, err := gitwork.NewLocalPublisher(session, root, remote, token, name, email, eff.Connection.CACertificate)
		if err != nil {
			return err
		}
		tools.RegisterLocalPublish(server, deps, publisher, prefix)
	}
	if workdaySocket != "" {
		listener, err := openWorkdayListener(workdaySocket)
		if err != nil {
			return err
		}
		defer listener.Close()
		slog.Info("GitLab workday enabled", "project", project, "expires", deadline.Local())
		return serveWorkday(session, deadline, listener.UnixListener, server)
	}
	slog.Info("local session started", "profile", mode, "project", project, "expires", deadline)
	err = server.Run(session, &mcp.IOTransport{
		Reader: struct {
			io.Reader
			io.Closer
		}{input, os.Stdin},
		Writer: nopCloseWriter{os.Stdout},
	})
	if session.Err() != nil && errors.Is(err, session.Err()) {
		return nil
	}
	return err
}

// A read on inherited stdin can stay blocked after another goroutine closes
// the descriptor. Let the launcher return on cancellation so process exit
// releases stdin and the pending read even when Docker keeps the pipe open.
func awaitLocalReviewToken(ctx context.Context, input *bufio.Reader) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	type result struct {
		token string
		err   error
	}
	ready := make(chan result, 1)
	go func() {
		token, err := readLocalReviewToken(input)
		ready <- result{token: token, err: err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case got := <-ready:
		if err := ctx.Err(); err != nil {
			return "", err
		}
		return got.token, got.err
	}
}

func readLocalReviewToken(input *bufio.Reader) (string, error) {
	line, err := input.ReadSlice('\n')
	defer clear(line)
	if err != nil || len(line) < 2 || len(line) > maxLocalTokenBytes+1 ||
		!localReviewToken.Match(line[:len(line)-1]) {
		return "", errors.New("expected an approved GitLab token on the local review input pipe")
	}
	return string(line[:len(line)-1]), nil
}

type nopCloseWriter struct{ io.Writer }

func (nopCloseWriter) Close() error { return nil }
