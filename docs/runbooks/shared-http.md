# Run a shared HTTPS MCP backend

Use `serve-http` to provide review reads for users of one organization. The
organization gateway authenticates each MCP request and manages user consent
and access. It connects to the backend over mutual TLS. The repository
provides the backend and its gateway interface.

## Prerequisites

- An MCP gateway that validates caller credentials issued for its MCP endpoint
  and authorizes access to this organization profile. Forward the MCP
  `2026-07-28` request envelope and routing headers to the backend.
- An HTTPS server certificate and key for the backend. Use a dedicated client
  CA for gateway certificates. Install the backend CA at the gateway and
  configure the gateway to verify the backend hostname.
- A GitLab HTTPS origin, project policy, and any necessary GitLab CA bundle.
  Use the [configuration reference](../config/reference.md).

## Start and configure the gateway

```sh
gitlab-mcp validate --config /etc/gitlab-mcp/organization.yaml
gitlab-mcp serve-http --config /etc/gitlab-mcp/organization.yaml \
  --listen 127.0.0.1:8443 \
  --tls-cert /etc/gitlab-mcp/tls/server.pem \
  --tls-key /etc/gitlab-mcp/tls/server-key.pem \
  --gateway-ca /etc/gitlab-mcp/tls/gateway-ca.pem
```

Keep the backend private to the gateway. For a separate container network,
set `--listen` to the private listener address. Serve the backend `/mcp`
route through the gateway as stateless Streamable HTTP.

1. Authenticate and authorize each incoming MCP request. Verify its MCP token
   audience. Remove inbound `X-GitLab-MCP-User-Token` from client requests and
   redact that header from gateway logs and tracing.
2. Choose the GitLab identity. The policy file must set `profile: shared-review`
   and the backend refuses write operations in the policy. Schema 2 is strictly
   per-user: the parser rejects `connection.tokenEnv` under this profile, and
   the backend requires the gateway-supplied per-user credential on every
   request. Have the gateway obtain a separate
   GitLab access token for the authenticated user from its OAuth or credential
   service and set `X-GitLab-MCP-User-Token` on the gateway-to-backend request.
   (A retired schema 1 policy keeps its historical service-credential
   precedence on `serve-http` and warns at startup; migrate to
   `profile: shared-review` to remove the shared GitLab access.)
3. Present the gateway client certificate to the backend. The MCP client uses
   the gateway's public MCP URL and authentication flow. Keep credentials in
   the gateway or runtime secret provider.

The MCP authorization token and GitLab token have separate audiences. The
backend uses only the selected GitLab token for its outbound calls. MCP policy
and GitLab project permissions are applied for each request.
[MCP authorization specification](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization#token-handling)

## Verify and recover

- Connect through the gateway as two users with different GitLab permissions.
  List tools, then read branches for an allowlisted project. The listing
  contains review tools only. Each read reflects the selected GitLab identity.
- A gateway request missing the GitLab credential header returns HTTP 403.
  Check the user credential provider and gateway header replacement. GitLab
  project denials are returned as tool errors.
- On a TLS handshake failure, verify the gateway's client certificate chain,
  the backend's certificate name, and the trust bundle on each side.
- To roll back, stop `serve-http`, remove the gateway route, and use the
  established stdio launch with a token injected at process start.

## Last verified

2026-12-03 · Local Go HTTPS fixtures and the built CLI · Mutual TLS, strict
per-user schema 2 credentials (a service token cannot parse under
`shared-review`; a missing gateway credential is a 403), the preserved
schema 1 service-credential precedence on the legacy path, and read-only tool
registration exercised. Organization OAuth gateway and live GitLab deployment
qualification are tracked
in [GLM-18](../backlog/README.md#glm-18--serve-shared-https-review-with-user-credentials).
