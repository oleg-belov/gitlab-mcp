package gitlab

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const testToken = "glpat-boundary-test-token"

func newTLSGitLab(t *testing.T, handler http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func caPEM(srv *httptest.Server) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
}

func newClientFor(t *testing.T, srv *httptest.Server, mutate func(*Options)) *Client {
	t.Helper()
	opts := Options{
		Origin:   srv.URL,
		CACert:   caPEM(srv),
		Token:    testToken,
		Timeout:  5 * time.Second,
		MaxPages: 3,
		PerPage:  2,
	}
	if mutate != nil {
		mutate(&opts)
	}
	c, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

// TestTransportOriginAuthAndPathHandling proves requests hit the pinned
// origin, carry the token only as a header, and honor the path prefix.
func TestTransportOriginAuthAndPathHandling(t *testing.T) {
	var gotPath, gotAuth, gotQuery string
	srv := newTLSGitLab(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth, gotQuery = r.URL.EscapedPath(), r.Header.Get("Authorization"), r.URL.RawQuery
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"name": "main", "merged": false})
	}))
	c := newClientFor(t, srv, func(o *Options) { o.PathPrefix = "/gitlab" })

	if _, err := c.Branch(context.Background(), "group/proj", "main"); err != nil {
		t.Fatalf("Branch: %v", err)
	}
	if gotPath != "/gitlab/api/v4/projects/group%2Fproj/repository/branches/main" {
		t.Fatalf("path = %q", gotPath)
	}
	if gotAuth != "Bearer "+testToken {
		t.Fatalf("authorization header = %q", gotAuth)
	}
	if strings.Contains(gotQuery, "token") {
		t.Fatalf("token leaked into query: %q", gotQuery)
	}
}

// TestInvalidCertificateRejected proves an untrusted certificate fails and
// the internal-CA bundle restores trust. Hostname verification stays on.
func TestInvalidCertificateRejected(t *testing.T) {
	srv := newTLSGitLab(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"version": "18.6.0"})
	}))

	// No CA configured: self-signed certificate must be rejected.
	c, err := New(Options{Origin: srv.URL, Token: testToken})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := c.Ping(context.Background()); err == nil {
		t.Fatal("invalid certificate accepted")
	}

	// With the internal CA bundle: succeeds.
	c = newClientFor(t, srv, nil)
	if err := c.Ping(context.Background()); err != nil {
		t.Fatalf("Ping with CA: %v", err)
	}

	// A valid but different CA (httptest shares one cached cert, so generate
	// a fresh unrelated one): rejected.
	c2, err := New(Options{Origin: srv.URL, CACert: unrelatedCAPEM(t), Token: testToken})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := c2.Ping(context.Background()); err == nil {
		t.Fatal("wrong CA accepted")
	}
}

// TestRedirectsRejected proves a redirect — the off-origin escape hatch — is
// rejected instead of followed.
func TestRedirectsRejected(t *testing.T) {
	evil := newTLSGitLab(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("redirect target was followed to %s", r.URL)
	}))
	defer evil.Close()

	srv := newTLSGitLab(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", evil.URL+"/steal")
		w.WriteHeader(http.StatusFound)
	}))
	c := newClientFor(t, srv, nil)
	if _, err := c.Branch(context.Background(), "g/p", "main"); err == nil {
		t.Fatal("redirect was not rejected")
	}
}

// TestEnvProxyIgnoredExplicitProxyConsulted proves the boundary ignores
// environment proxies and consults only the deliberate configuration.
func TestEnvProxyIgnoredExplicitProxyConsulted(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1") // closed port: would fail if used
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")

	var proxySeen int
	srv := newTLSGitLab(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"version": "18.6.0"})
	}))
	c := newClientFor(t, srv, func(o *Options) {
		o.Proxy = func(*http.Request) (*url.URL, error) {
			proxySeen++
			return nil, nil // deliberate config: direct connection
		}
	})
	if err := c.Ping(context.Background()); err != nil {
		t.Fatalf("Ping with environment proxy set: %v", err)
	}
	if proxySeen == 0 {
		t.Fatal("explicit proxy function was never consulted")
	}
}

// TestPagingBoundsAndTruncation proves pagination follows X-Next-Page and
// reports truncation at the configured bound.
func TestPagingBoundsAndTruncation(t *testing.T) {
	mux := http.NewServeMux()
	srv := newTLSGitLab(t, mux)

	// 5 discussions total, per_page=2 → 3 pages; client MaxPages=3.
	pages := map[string][][]map[string]any{
		"1": {{}, {}},
		"2": {{}, {}},
		"3": {{}},
	}
	total := 0
	for _, p := range pages {
		total += len(p)
	}
	mux.HandleFunc("/api/v4/projects/g%2Fp/merge_requests/7/discussions", func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		if r.URL.Query().Get("per_page") != "2" {
			t.Errorf("per_page = %q, want 2", r.URL.Query().Get("per_page"))
		}
		batch, ok := pages[page]
		if !ok {
			t.Fatalf("unexpected page %q", page)
		}
		out := make([]map[string]any, 0, len(batch))
		for i := range batch {
			out = append(out, map[string]any{"id": fmt.Sprintf("disc-%s-%d", page, i), "notes": []any{}})
		}
		if page != "3" {
			w.Header().Set("X-Next-Page", fmt.Sprintf("%d", atoi(page)+1))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})

	c := newClientFor(t, srv, nil)
	discs, truncated, err := c.MRDiscussions(context.Background(), "g/p", 7)
	if err != nil {
		t.Fatalf("MRDiscussions: %v", err)
	}
	if len(discs) != total || truncated {
		t.Fatalf("got %d discussions truncated=%v, want %d not truncated", len(discs), truncated, total)
	}

	// Now exceed the bound: 4 pages with MaxPages=3 must truncate.
	mux.HandleFunc("/api/v4/projects/g%2Fp/merge_requests/9/discussions", func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		w.Header().Set("X-Next-Page", fmt.Sprintf("%d", atoi(page)+1)) // always more
		_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "x", "notes": []any{}}})
	})
	discs, truncated, err = c.MRDiscussions(context.Background(), "g/p", 9)
	if err != nil {
		t.Fatalf("MRDiscussions(9): %v", err)
	}
	if !truncated || len(discs) != 3 {
		t.Fatalf("truncation not reported: n=%d truncated=%v", len(discs), truncated)
	}
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return n
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// TestTypedErrorsAndRedaction proves typed non-2xx handling and that no
// error path ever carries the token.
func TestTypedErrorsAndRedaction(t *testing.T) {
	srv := newTLSGitLab(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/v4/projects/g%2Fp/repository/branches/missing":
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]any{"message": "404 Branch Not Found"})
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid token"})
		}
	}))
	c := newClientFor(t, srv, nil)

	_, err := c.Branch(context.Background(), "g/p", "missing")
	var api *APIError
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.As(err, &api) {
		t.Fatalf("error is not *APIError: %T", err)
	}
	if !api.NotFound() || !strings.Contains(api.Message, "Branch Not Found") {
		t.Fatalf("api error = %+v", api)
	}

	err = c.Ping(context.Background())
	if err == nil || !strings.Contains(err.Error(), "invalid token") {
		t.Fatalf("unauthorized error = %v", err)
	}
	if strings.Contains(err.Error(), testToken) {
		t.Fatal("error message leaked the token")
	}
}

// TestQueryValuesCannotAlterEndpoint proves caller-controlled values stay in
// the query string and cannot escape the operation-owned path.
func TestQueryValuesCannotAlterEndpoint(t *testing.T) {
	var gotPath, gotRawQuery string
	srv := newTLSGitLab(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotRawQuery = r.URL.EscapedPath(), r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(map[string]any{})
	}))
	c := newClientFor(t, srv, nil)

	if _, err := c.Compare(context.Background(), "g/p", "../../evil", "main"); err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if gotPath != "/api/v4/projects/g%2Fp/repository/compare" {
		t.Fatalf("path altered: %q", gotPath)
	}
	if !strings.Contains(gotRawQuery, "from=..%2F..%2Fevil") {
		t.Fatalf("from value not encoded: %q", gotRawQuery)
	}
}

// TestRepoFileDecodesBase64 exercises the files endpoint end to end.
func TestRepoFileDecodesBase64(t *testing.T) {
	srv := newTLSGitLab(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/api/v4/projects/g%2Fp/repository/files/docs%2Freadme.md" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if r.URL.Query().Get("ref") != "release/18.6" {
			t.Errorf("ref = %q", r.URL.Query().Get("ref"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"file_name": "readme.md",
			"file_path": "docs/readme.md",
			"size":      5,
			"encoding":  "base64",
			"content":   "aGVsbG8=", // "hello"
			"ref":       "release/18.6",
		})
	}))
	c := newClientFor(t, srv, nil)
	f, err := c.RepoFile(context.Background(), "g/p", "release/18.6", "docs/readme.md")
	if err != nil {
		t.Fatalf("RepoFile: %v", err)
	}
	if f.Content != "hello" || f.Encoding != "plain" {
		t.Fatalf("file = %+v", f)
	}
}

// TestContextCancellationBoundsRequests proves cancellation propagates.
func TestContextCancellationBoundsRequests(t *testing.T) {
	release := make(chan struct{})
	srv := newTLSGitLab(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer close(release)
	c := newClientFor(t, srv, func(o *Options) { o.Timeout = time.Minute })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := c.Branch(ctx, "g/p", "main")
		done <- err
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancelled request succeeded")
	}
}

// TestNewRejectsInvalidConfiguration proves construction fails closed.
func TestNewRejectsInvalidConfiguration(t *testing.T) {
	cases := []Options{
		{Origin: "http://gitlab.internal", Token: "t"},                        // not https
		{Origin: "https://", Token: "t"},                                      // no host
		{Origin: "https://g.internal?x=1", Token: "t"},                        // query
		{Origin: "https://g.internal", PathPrefix: "gitlab", Token: "t"},      // bad prefix
		{Origin: "https://g.internal", CACert: []byte("not pem"), Token: "t"}, // bad CA
	}
	for i, o := range cases {
		if _, err := New(o); err == nil {
			t.Fatalf("case %d: invalid options accepted", i)
		}
	}
}

// unrelatedCAPEM generates a throwaway self-signed certificate that is valid
// PEM but not the certificate of any test server.
func unrelatedCAPEM(t *testing.T) []byte {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IsCA:         true,
		DNSNames:     []string{"unrelated.example.internal"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
