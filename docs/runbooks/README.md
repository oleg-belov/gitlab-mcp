# Runbooks

Operator procedures. Each runbook lists commands, expected results, recovery steps
and a *last verified* line. Runbooks listed here exist; planned ones appear only once
their file lands (they are added by GLM-09 and GLM-14).

| Runbook | Purpose |
| --- | --- |
| [Local validation](local-validation.md) | Install prerequisites and run the full contributor check path on a clean checkout |
| [GitLab-only egress verification](egress.md) | Qualify the network boundary of the Docker launch profile (GLM-09) |
| [Shared HTTPS MCP](shared-http.md) | Deploy the backend behind an organization gateway with per-request GitLab access |
| [Local Keychain approval](local-review.md) | Start a Docker review session or publish an approved patch from macOS |

Planned (backlog): approval and audit troubleshooting plus release/rollback
procedures (GLM-14). Packaging and MCP client setup for both launch paths is
described in [packaging](../packaging.md). The
[documentation map](../README.md) links the architecture records that describe the
mechanisms these runbooks exercise.
