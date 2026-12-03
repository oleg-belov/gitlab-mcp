package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oleg-belov/gitlab-mcp/internal/config"
	"github.com/oleg-belov/gitlab-mcp/internal/gitlab"
	"github.com/oleg-belov/gitlab-mcp/internal/tools"
)

const gitlabUserTokenHeader = "X-GitLab-MCP-User-Token"

type requestGitLabClient struct{}

func runHTTP(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("serve-http", flag.ContinueOnError)
	configPath := flags.String("config", "", "organization policy file (required)")
	listen := flags.String("listen", "127.0.0.1:8443", "HTTPS backend listen address")
	cert := flags.String("tls-cert", "", "HTTPS server certificate (required)")
	key := flags.String("tls-key", "", "HTTPS server private key (required)")
	gatewayCA := flags.String("gateway-ca", "", "dedicated gateway client certificate CA (required)")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if *configPath == "" || *cert == "" || *key == "" || *gatewayCA == "" || flags.NArg() != 0 {
		return errors.New("serve-http requires --config, --tls-cert, --tls-key and --gateway-ca")
	}
	if host, port, err := net.SplitHostPort(*listen); err != nil || host == "" || port == "" {
		return errors.New("serve-http --listen must specify a host and port")
	}
	eff, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	// The shared HTTPS backend honors the shared-review profile and, for
	// migration, the retired schema 1 layout (which predates profiles and
	// keeps its historical service-credential precedence on this path). It
	// is a read-only review service: a policy that grants write operations
	// is refused rather than silently ignored.
	if err := requireSharedReadPolicy(eff); err != nil {
		return err
	}
	if eff.LegacySchema() {
		note := "migrate to profile shared-review for strict per-user delegation"
		if eff.Connection.TokenEnv != "" {
			note = "the configured service credential keeps precedence over per-user gateway credentials; " + note
		}
		warnLegacySchema(eff, "serve-http", note)
	}
	client, err := newGitLabClient(eff, "")
	if err != nil {
		return err
	}
	pem, err := os.ReadFile(*gatewayCA)
	if err != nil {
		return fmt.Errorf("load gateway CA: %w", err)
	}
	tlsConfig, err := gatewayTLSConfig(pem)
	if err != nil {
		return err
	}
	server := &http.Server{
		Addr:              *listen,
		Handler:           newHTTPHandler(eff, client, os.Getenv(eff.Connection.TokenEnv)),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      2 * time.Minute,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
		BaseContext:       func(net.Listener) context.Context { return ctx },
		TLSConfig:         tlsConfig,
	}
	stopped := make(chan struct{})
	shutdown := context.AfterFunc(ctx, func() {
		defer close(stopped)
		deadline, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(deadline); err != nil {
			_ = server.Close()
		}
	})
	slog.Info("serving read-only MCP over HTTPS with gateway authentication", "address", *listen)
	err = server.ListenAndServeTLS(*cert, *key)
	if !shutdown() {
		<-stopped
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// requireSharedReadPolicy accepts the shared-review profile and, for
// migration, the retired schema 1 layout; it refuses write operations on
// either path so the shared backend stays a read-only review service.
func requireSharedReadPolicy(eff *config.Effective) error {
	if !eff.LegacySchema() && eff.Profile != config.ProfileSharedReview {
		return fmt.Errorf("serve-http requires profile: shared-review; this policy declares %q", eff.Profile)
	}
	for _, p := range eff.Projects {
		for _, op := range p.Operations {
			if op != config.OpRead {
				return fmt.Errorf("serve-http is read-only; remove write operation %q from project %q in the policy", op, p.ID)
			}
		}
	}
	return nil
}

func gatewayTLSConfig(pem []byte) (*tls.Config, error) {
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("gateway CA contains no usable certificates")
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs:  pool,
	}, nil
}

func newHTTPHandler(eff *config.Effective, client *gitlab.Client, serverToken string) http.Handler {
	stream := mcp.NewStreamableHTTPHandler(func(req *http.Request) *mcp.Server {
		bound, ok := req.Context().Value(requestGitLabClient{}).(*gitlab.Client)
		if !ok {
			return nil
		}
		server := newServer(version())
		deps := newToolDeps(eff, bound)
		tools.Register(server, deps)
		tools.RegisterPrompts(server, deps)
		return server
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})

	router := http.NewServeMux()
	router.Handle("/mcp", http.NewCrossOriginProtection().Handler(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.TLS == nil || len(req.TLS.VerifiedChains) == 0 {
			http.Error(w, "authenticated organization gateway required", http.StatusForbidden)
			return
		}
		token := serverToken
		if token == "" {
			values := req.Header.Values(gitlabUserTokenHeader)
			if len(values) != 1 || values[0] == "" || strings.ContainsAny(values[0], " ,\t") {
				http.Error(w, "a GitLab user credential from the gateway is required", http.StatusForbidden)
				return
			}
			token = values[0]
		}
		// The gateway authenticated the MCP caller separately. The downstream
		// credential stays out of the SDK request and all MCP parameters.
		ctx, cancel := context.WithTimeout(req.Context(), 2*time.Minute)
		defer cancel()
		forward := req.Clone(context.WithValue(ctx, requestGitLabClient{}, client.WithToken(token)))
		forward.Header.Del(gitlabUserTokenHeader)
		forward.Header.Del("Authorization")
		stream.ServeHTTP(w, forward)
	})))
	return router
}
