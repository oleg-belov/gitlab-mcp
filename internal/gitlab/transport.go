// Package gitlab implements the hardened HTTPS boundary to the self-managed
// GitLab deployment (GLM-06).
//
// Every request is built from the operator-configured origin only: typed
// methods own their endpoint paths, redirects are never followed, proxies are
// deliberate (nil disables them entirely, ignoring the environment), results
// are bounded, and errors never carry credentials.
package gitlab

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"time"
)

// Defaults for bounded operation.
const (
	DefaultTimeout   = 30 * time.Second
	DefaultMaxPages  = 10
	DefaultPerPage   = 20
	MaxResponseBytes = 4 << 20 // 4 MiB per response body
	defaultAPIRoot   = "/api/v4"
)

// Options configures the client. All fields come from validated organization
// policy (config package) plus the separately loaded token.
type Options struct {
	// Origin is the pinned https origin, e.g. https://gitlab.example.internal.
	Origin string
	// PathPrefix is the optional deployment path prefix, e.g. "/gitlab".
	PathPrefix string
	// CACert holds optional PEM bytes of the internal CA used to verify the
	// origin certificate. Hostname verification is never disabled.
	CACert []byte
	// Token is the GitLab credential; sent only as a request header and never
	// included in errors or logs.
	Token string
	// Timeout bounds a single request. Default DefaultTimeout.
	Timeout time.Duration
	// MaxPages bounds paginated collection. Default DefaultMaxPages.
	MaxPages int
	// PerPage is the page size requested. Default DefaultPerPage.
	PerPage int
	// Proxy selects an explicit forward proxy. nil means direct connection:
	// environment proxies (HTTP_PROXY &c.) are deliberately ignored.
	Proxy func(*http.Request) (*url.URL, error)
}

// Client is the bounded GitLab REST boundary. Create with New.
type Client struct {
	base     *url.URL // origin (+ optional path prefix), no API root
	http     *http.Client
	token    string
	maxPages int
	perPage  int
}

// WithToken binds a separate credential to the same immutable HTTP settings.
// Each request constructs its own headers and the HTTP client has no cookie jar.
func (c *Client) WithToken(token string) *Client {
	bound := *c
	bound.token = token
	return &bound
}

// New validates the options and constructs the client.
func New(opts Options) (*Client, error) {
	if !strings.HasPrefix(opts.Origin, "https://") {
		return nil, fmt.Errorf("gitlab client: origin must be https, got %q", opts.Origin)
	}
	u, err := url.Parse(opts.Origin)
	if err != nil {
		return nil, fmt.Errorf("gitlab client: parse origin: %w", err)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("gitlab client: origin is missing a host")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("gitlab client: origin must not carry query or fragment")
	}
	if opts.PathPrefix != "" {
		if !strings.HasPrefix(opts.PathPrefix, "/") || strings.HasSuffix(opts.PathPrefix, "/") {
			return nil, fmt.Errorf("gitlab client: path prefix must start with / and not end with /")
		}
		u = u.JoinPath(opts.PathPrefix)
	}

	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if len(opts.CACert) > 0 {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(opts.CACert) {
			return nil, fmt.Errorf("gitlab client: no usable certificates in CA bundle")
		}
		tlsCfg.RootCAs = pool
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	maxPages := opts.MaxPages
	if maxPages <= 0 {
		maxPages = DefaultMaxPages
	}
	perPage := opts.PerPage
	if perPage <= 0 {
		perPage = DefaultPerPage
	}

	transport := &http.Transport{
		// Deliberate proxy configuration only: a nil opts.Proxy means direct,
		// regardless of HTTP(S)_PROXY environment variables.
		Proxy:                  opts.Proxy,
		TLSClientConfig:        tlsCfg,
		MaxResponseHeaderBytes: 1 << 20,
		DisableKeepAlives:      false,
		MaxIdleConns:           4,
		IdleConnTimeout:        60 * time.Second,
	}
	return &Client{
		base:     u,
		http:     &http.Client{Transport: transport, Timeout: timeout, CheckRedirect: noRedirects},
		token:    opts.Token,
		maxPages: maxPages,
		perPage:  perPage,
	}, nil
}

// errRedirect is returned when GitLab answers a request with a redirect. The
// boundary never follows redirects: off-origin destinations are rejected.
var errRedirect = errors.New("gitlab client: redirect rejected (boundary is origin-pinned)")

func noRedirects(req *http.Request, via []*http.Request) error {
	_ = req
	_ = via
	return errRedirect
}

// APIError is a typed non-2xx response. Message comes from GitLab's JSON
// body when available and is length-bounded.
type APIError struct {
	Status  int
	Method  string
	Path    string
	Message string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("gitlab api: %s %s -> %d: %s", e.Method, e.Path, e.Status, e.Message)
}

func (e *APIError) NotFound() bool     { return e.Status == http.StatusNotFound }
func (e *APIError) Unauthorized() bool { return e.Status == http.StatusUnauthorized }
func (e *APIError) Forbidden() bool    { return e.Status == http.StatusForbidden }

// apiURL joins the pinned base with an operation-owned path and query values.
// Path is a constant from the calling method; fields fill query parameters
// only, so caller-controlled values cannot alter the endpoint.
func (c *Client) apiURL(path string, query url.Values) string {
	u := c.base.JoinPath(defaultAPIRoot, path)
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}
	return u.String()
}

// do performs one authenticated request and decodes the JSON body into out.
func (c *Client) do(ctx context.Context, method, path string, query url.Values, out any) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.apiURL(path, query), nil)
	if err != nil {
		return nil, fmt.Errorf("gitlab client: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gitlab-mcp")

	resp, err := c.http.Do(req)
	if err != nil {
		// err.Text does not include headers, but strip anything unexpected.
		msg := c.sanitize(err.Error())
		return nil, fmt.Errorf("gitlab client: %s %s: %s", method, path, msg)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp, c.apiError(method, path, resp)
	}
	if out != nil {
		dec := json.NewDecoder(io.LimitReader(resp.Body, MaxResponseBytes))
		if err := dec.Decode(out); err != nil {
			return resp, fmt.Errorf("gitlab client: %s %s: decode response: %w", method, path, err)
		}
	}
	return resp, nil
}

// doJSON performs one authenticated request with a JSON body.
func (c *Client) doJSON(ctx context.Context, method, path string, body []byte, out any) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.apiURL(path, nil), bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("gitlab client: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "gitlab-mcp")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gitlab client: %s %s: %s", method, path, c.sanitize(err.Error()))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp, c.apiError(method, path, resp)
	}
	if out != nil {
		dec := json.NewDecoder(io.LimitReader(resp.Body, MaxResponseBytes))
		if err := dec.Decode(out); err != nil {
			return resp, fmt.Errorf("gitlab client: %s %s: decode response: %w", method, path, err)
		}
	}
	return resp, nil
}

// getPaged collects a paginated endpoint up to the client's page bound,
// appending JSON entries into out (a *[]T). It returns true when the result
// was truncated by the bound.
func (c *Client) getPaged(ctx context.Context, method, path string, query url.Values, out any) (bool, error) {
	q := url.Values{}
	for k, vs := range query {
		for _, v := range vs {
			q.Set(k, v)
		}
	}
	q.Set("per_page", fmt.Sprintf("%d", c.perPage))

	truncated := false
	for page := 1; page <= c.maxPages; page++ {
		q.Set("page", fmt.Sprintf("%d", page))
		var batch json.RawMessage
		resp, err := c.do(ctx, method, path, q, &batch)
		if err != nil {
			return false, err
		}
		if err := mergeBatch(out, batch); err != nil {
			return false, fmt.Errorf("gitlab client: %s %s: %w", method, path, err)
		}
		next := resp.Header.Get("X-Next-Page")
		if next == "" {
			return truncated, nil
		}
		if page == c.maxPages {
			truncated = true
			return truncated, nil
		}
	}
	return truncated, nil
}

// mergeBatch appends JSON array entries into *out, a pointer to a slice.
func mergeBatch(out any, batch json.RawMessage) error {
	rv := reflect.ValueOf(out)
	if rv.Kind() != reflect.Pointer || rv.Elem().Kind() != reflect.Slice {
		return fmt.Errorf("paged destination must be a pointer to slice")
	}
	slice := rv.Elem()
	elemType := slice.Type().Elem()
	var items []json.RawMessage
	if err := json.Unmarshal(batch, &items); err != nil {
		return fmt.Errorf("decode entries: %w", err)
	}
	for _, it := range items {
		elem := reflect.New(elemType)
		if err := json.Unmarshal(it, elem.Interface()); err != nil {
			return fmt.Errorf("decode entry: %w", err)
		}
		slice = reflect.Append(slice, elem.Elem())
	}
	rv.Elem().Set(slice)
	return nil
}

// apiError builds an APIError from a non-2xx response, reading GitLab's
// message field when present. Body reading is bounded.
func (c *Client) apiError(method, path string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	msg := strings.TrimSpace(c.sanitize(decodeMessage(body)))
	if msg == "" {
		msg = http.StatusText(resp.StatusCode)
	}
	return &APIError{Status: resp.StatusCode, Method: method, Path: path, Message: truncate(msg, 256)}
}

func decodeMessage(body []byte) string {
	var m struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(body, &m); err != nil {
		return ""
	}
	if m.Message != "" {
		return m.Message
	}
	return m.Error
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// sanitize redacts the credential and strips control characters before error
// text reaches logs or tool output.
func (c *Client) sanitize(s string) string {
	if c.token != "" {
		s = strings.ReplaceAll(s, c.token, "[redacted]")
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 {
			return -1
		}
		return r
	}, s)
}

// Ping verifies that the pinned origin answers an authenticated request.
// It uses the version endpoint: cheap and read-only.
func (c *Client) Ping(ctx context.Context) error {
	var v struct {
		Version  string `json:"version"`
		Revision string `json:"revision"`
	}
	if _, err := c.do(ctx, http.MethodGet, "/version", nil, &v); err != nil {
		return err
	}
	return nil
}
