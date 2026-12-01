# AGENTS.md — working agreements for agents and maintainers

Concise entry point. The full public rules live in
[docs/coding-standards.md](docs/coding-standards.md); contribution process in
[CONTRIBUTING.md](CONTRIBUTING.md); architecture and records in
[docs/README.md](docs/README.md).

## Commands

| Task | Command |
| --- | --- |
| Install pinned toolchain | `mise install` |
| Structural checks (gofmt, vet, docs) | `mise run check` |
| Tests (race detector) | `mise run test` |
| Build binary | `mise run build` → `bin/gitlab-mcp` |
| MCP initialize smoke test | `mise run smoke` |
| Dependency advisory scan | `mise run advisories` |

Run `mise run check && mise run test` before declaring work done; both must pass,
and each commit should leave them green (commits are checkpoints).

## Where knowledge lives (owners)

| Record | Path | Owner |
| --- | --- | --- |
| Work selection + acceptance evidence | [docs/backlog/README.md](docs/backlog/README.md) | task owners named per entry |
| Architecture record (arc42, all areas) | [docs/arc42/README.md](docs/arc42/README.md) | Architecture maintainer |
| Architecture decisions (ADRs) | [docs/arc42/adr/](docs/arc42/adr/) | Architecture maintainer |
| C4 / sequence / deployment diagrams | [docs/arc42/diagrams/](docs/arc42/diagrams/) | Architecture maintainer |
| Operator runbooks | [docs/runbooks/](docs/runbooks/) | Release maintainer |
| Coding rules | [docs/coding-standards.md](docs/coding-standards.md) | Go maintainer |
| Default MR workflow prompts (editable sources) | [internal/tools/prompts.go](internal/tools/prompts.go) + [examples/workflow/review.md](examples/workflow/review.md) | Agent workflow maintainer |
| Licensing/conduct/security | [LICENSE](LICENSE) · [SECURITY.md](SECURITY.md) · [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md) | Repository maintainer |

Diagrams are edited in `docs/arc42/diagrams/*.mmd` and embedded in the arc42
record; `mise run check` fails when they drift. Do not hand-edit the fenced
`mermaid` blocks in `docs/arc42/README.md`.

## Review expectations

- Reviews are **read-only by default**; only edit with authorization.
- Judge contracts and behavior, not style preferences; a smell is a question,
  not an automatic defect. Cite the specific rule or code location per finding,
  with the reachable condition and consequence.
- Security-sensitive areas (GitLab HTTPS boundary, policy engine, capability
  gate, approval path, Git worker) must **fail closed**, never log credentials,
  and reviewers check denial paths explicitly.
- Mechanical rules belong in CI (`mise run check`, `go vet`, govulncheck), not
  in review checklists.
- Report executed checks and unreviewed scope honestly; a green check is not
  proof of correctness.

## For maintainers with the Engineering kit (optional)

This public checkout is self-contained: nothing requires the private kit.
Maintainers who have it installed may use its skills where applicable —
`code-review` / `engineering-review` for review, `tdd` and `test-audit` for
tests, wiki upkeep and writing guidance for docs — following the kit's own
onboarding (`AGENTS.md` in the kit) and its documented `doctor` setup check.
Project rules in `docs/coding-standards.md` take precedence; the kit provides
method, not overrides. Record the kit revision used for derivation in
`docs/coding-standards.md`.
