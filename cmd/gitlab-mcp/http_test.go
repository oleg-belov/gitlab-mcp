package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/oleg-belov/gitlab-mcp/internal/config"
	"github.com/oleg-belov/gitlab-mcp/internal/gitlab"
)

type gatewayTestTransport struct {
	upstream http.RoundTripper
	token    atomic.Value
}

func (g *gatewayTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	forward := req.Clone(req.Context())
	forward.Header.Set("Authorization", "Bearer mcp-audience-only")
	if token := g.token.Load().(string); token != "" {
		forward.Header.Set(gitlabUserTokenHeader, token)
	}
	return g.upstream.RoundTrip(forward)
}

func TestSharedHTTPGitLabCredentials(t *testing.T) {
	policy, err := config.Parse([]byte(`
schemaVersion: 2
profile: shared-review
connection: {gitlabUrl: "https://gitlab.example.internal"}
policy:
  defaults: {operations: [read]}
  projects: {org/repo: {}}
`))
	if err != nil {
		t.Fatal(err)
	}
	gitlabServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		credential := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch credential {
		case "alice-gitlab", "bob-gitlab", "no-project-gitlab":
		case "rejected-gitlab":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"message":"invalid token rejected-gitlab"}`))
			return
		default:
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var result string
		switch r.URL.Path {
		case "/api/v4/personal_access_tokens/self":
			result = `{"id":1,"user_id":2,"scopes":["api"]}`
		case "/api/v4/projects/org/repo":
			if credential == "no-project-gitlab" {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			result = `{"permissions":{"project_access":{"access_level":30}}}`
		case "/api/v4/projects/org/repo/repository/branches":
			result = `[{"name":` + jsonString(strings.TrimSuffix(credential, "-gitlab")) + `}]`
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(result))
	}))
	t.Cleanup(gitlabServer.Close)
	gitlabClient, err := gitlab.New(gitlab.Options{
		Origin: gitlabServer.URL,
		CACert: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: gitlabServer.Certificate().Raw}),
	})
	if err != nil {
		t.Fatal(err)
	}

	server, gateway := startGatewayTestServer(t, newHTTPHandler(policy, gitlabClient, ""))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "gateway-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: server.URL + "/mcp", HTTPClient: &http.Client{Transport: gateway},
		DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	listing, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(listing.Tools, func(tool *mcp.Tool) bool { return tool.Name == "list_branches" }) ||
		slices.ContainsFunc(listing.Tools, func(tool *mcp.Tool) bool {
			return strings.HasPrefix(tool.Name, "stage_") || tool.Name == "execute_write"
		}) {
		t.Fatal("shared endpoint must advertise review reads only")
	}
	params := &mcp.CallToolParams{Name: "list_branches", Arguments: map[string]string{"project": "org/repo"}}
	for _, choice := range []struct{ credential, want string }{
		{"alice-gitlab", "alice"}, {"bob-gitlab", "bob"},
	} {
		gateway.token.Store(choice.credential)
		result, err := session.CallTool(ctx, params)
		if err != nil {
			t.Fatal(err)
		}
		out := jsonString(result.StructuredContent)
		if result.IsError || !strings.Contains(out, `"names":["`+choice.want+`"]`) {
			t.Fatalf("wanted %q branch through the selected credential, got %+v", choice.want, result)
		}
	}
	gateway.token.Store("no-project-gitlab")
	result, err := session.CallTool(ctx, params)
	if err != nil || !result.IsError {
		t.Fatalf("GitLab project denial must apply to this request: result=%+v err=%v", result, err)
	}
	gateway.token.Store("rejected-gitlab")
	result, err = session.CallTool(ctx, params)
	if err != nil || !result.IsError || strings.Contains(jsonString(result), "rejected-gitlab") {
		t.Fatalf("upstream rejection should redact the request credential: result=%+v err=%v", result, err)
	}
	gateway.token.Store("")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/mcp", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Transport: gateway}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("MCP bearer alone should fail with HTTP 403: %s", resp.Status)
	}
}

// TestSharedHTTPPolicyGate: serve-http accepts the shared-review profile and
// the retired schema 1 layout, and refuses write operations on both paths.
func TestSharedHTTPPolicyGate(t *testing.T) {
	for _, tt := range []struct {
		name    string
		policy  string
		wantErr string
	}{
		{
			name: "shared-review accepted",
			policy: `
schemaVersion: 2
profile: shared-review
connection: {gitlabUrl: "https://gitlab.example.internal"}
policy:
  defaults: {operations: [read]}
  projects: {org/repo: {}}
`,
		},
		{
			name: "retired schema 1 accepted for migration",
			policy: `
schemaVersion: 1
gitlab:
  origin: https://gitlab.example.internal
  tokenEnv: GITLAB_MCP_SERVICE_TOKEN
defaults: {permittedOperations: [read]}
projects: [{id: org/repo}]
`,
		},
		{
			name: "other profiles refused",
			policy: `
schemaVersion: 2
profile: stdio
connection: {gitlabUrl: "https://gitlab.example.internal", tokenEnv: GITLAB_MCP_TOKEN}
policy:
  defaults: {operations: [read]}
  projects: {org/repo: {}}
`,
			wantErr: "requires profile: shared-review",
		},
		{
			name: "schema 2 write operations refused",
			policy: `
schemaVersion: 2
profile: shared-review
connection: {gitlabUrl: "https://gitlab.example.internal"}
policy:
  defaults: {operations: [read, comment]}
  projects: {org/repo: {}}
`,
			wantErr: "serve-http is read-only",
		},
		{
			name: "schema 1 write operations refused",
			policy: `
schemaVersion: 1
gitlab:
  origin: https://gitlab.example.internal
  tokenEnv: GITLAB_MCP_SERVICE_TOKEN
defaults: {permittedOperations: [read, comment]}
projects: [{id: org/repo}]
`,
			wantErr: "serve-http is read-only",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			eff, err := config.Parse([]byte(tt.policy))
			if err != nil {
				t.Fatal(err)
			}
			err = requireSharedReadPolicy(eff)
			if tt.wantErr == "" && err != nil {
				t.Fatalf("policy must be accepted, got: %v", err)
			}
			if tt.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tt.wantErr)) {
				t.Fatalf("error %v does not contain %q", err, tt.wantErr)
			}
		})
	}
}

// TestLegacySharedHTTPKeepsServiceCredentialPrecedence: the retired schema 1
// layout keeps its historical serve-http behavior — a configured service
// credential is preferred and the gateway header is the fallback — until the
// operator migrates to schema 2 shared-review. No caller's identity changes
// silently on the legacy path.
func TestLegacySharedHTTPKeepsServiceCredentialPrecedence(t *testing.T) {
	policy, err := config.Parse([]byte(`
schemaVersion: 1
gitlab:
  origin: https://gitlab.example.internal
  tokenEnv: GITLAB_MCP_SERVICE_TOKEN
defaults: {permittedOperations: [read]}
projects: [{id: org/repo}]
`))
	if err != nil {
		t.Fatal(err)
	}
	gitlabServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		credential := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if credential != "service-gitlab" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/v4/personal_access_tokens/self":
			_, _ = w.Write([]byte(`{"id":1,"user_id":2,"scopes":["api"]}`))
			return
		case "/api/v4/projects/org/repo":
			_, _ = w.Write([]byte(`{"permissions":{"project_access":{"access_level":30}}}`))
			return
		case "/api/v4/projects/org/repo/repository/branches":
			_, _ = w.Write([]byte(`[{"name":"service"}]`))
			return
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
	}))
	t.Cleanup(gitlabServer.Close)
	gitlabClient, err := gitlab.New(gitlab.Options{
		Origin: gitlabServer.URL,
		CACert: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: gitlabServer.Certificate().Raw}),
	})
	if err != nil {
		t.Fatal(err)
	}

	server, gateway := startGatewayTestServer(t, newHTTPHandler(policy, gitlabClient, "service-gitlab"))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "gateway-fixture", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: server.URL + "/mcp", HTTPClient: &http.Client{Transport: gateway},
		DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = session.Close() })
	params := &mcp.CallToolParams{Name: "list_branches", Arguments: map[string]string{"project": "org/repo"}}
	for _, caller := range []string{"alice-gitlab", "bob-gitlab"} {
		gateway.token.Store(caller)
		result, err := session.CallTool(ctx, params)
		if err != nil {
			t.Fatal(err)
		}
		out := jsonString(result.StructuredContent)
		if result.IsError || !strings.Contains(out, `"names":["service"]`) {
			t.Fatalf("legacy serve-http must keep serving the configured service credential, got %+v", result)
		}
	}
}

func startGatewayTestServer(t *testing.T, handler http.Handler) (*httptest.Server, *gatewayTestTransport) {
	t.Helper()
	public, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, KeyUsage: x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, public, key)
	if err != nil {
		t.Fatal(err)
	}
	tlsConfig, err := gatewayTLSConfig(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(handler)
	server.TLS = tlsConfig
	server.StartTLS()
	t.Cleanup(server.Close)
	unauthenticated := server.Client()
	resp, err := unauthenticated.Get(server.URL + "/mcp")
	if err == nil {
		resp.Body.Close()
		t.Fatal("mutual TLS must reject a client without a gateway certificate")
	}
	transport := unauthenticated.Transport.(*http.Transport).Clone()
	transport.TLSClientConfig.Certificates = []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}
	t.Cleanup(transport.CloseIdleConnections)
	gateway := &gatewayTestTransport{upstream: transport}
	gateway.token.Store("alice-gitlab")
	return server, gateway
}

func jsonString(value any) string {
	data, _ := json.Marshal(value)
	return string(data)
}
