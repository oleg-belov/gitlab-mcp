# ADR-0002 · Shared HTTPS review and delegated GitLab access

**Status** Accepted for the read-only backend. Local fixtures verified. Live
gateway qualification is tracked in GLM-18.

An organization needs one MCP service that can run with each caller's GitLab
permissions without provisioning a shared GitLab token. The existing stdio
profile resolves its credential at process startup.

Run Streamable HTTP as a stateless backend. The organization gateway validates
the MCP caller and uses mutual TLS on its private connection to the backend.
Use a configured server credential when present. Otherwise the gateway supplies
a separate GitLab-issued credential for the authenticated user in a private
request header. This keeps MCP and GitLab credentials bound to their respective
services. Each call gets fresh identity and role evidence. The fixed outbound
GitLab transport remains shared and tool registration is read-only.

Operators own gateway authorization, upstream delegation, client certificate
rotation and route isolation. The [runbook](../../runbooks/shared-http.md)
defines that boundary. This decision extends the transport scope in
[ADR-0001](0001-first-supported-profile.md) for shared review access.
