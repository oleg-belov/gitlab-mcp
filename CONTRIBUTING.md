# Contributing to gitlab-mcp

Thanks for considering a contribution. This project follows a simplified
Gitflow: short-lived feature branches, rebased onto the integration branch
(`main`), merged via GitHub pull requests.

## Setup

```sh
git clone https://github.com/oleg-belov/gitlab-mcp.git && cd gitlab-mcp
mise install        # pinned Go toolchain and tools
mise run check      # formatting, vet, docs structure
mise run test       # unit tests (race detector on)
mise run build      # -> bin/gitlab-mcp
```

No GitLab instance, tokens or private tooling are required to build or run the
checks. See the [local validation runbook](docs/runbooks/local-validation.md)
for the full clean-checkout procedure.

Run `mise run ci` for the same sequence as GitHub Actions, including the MCP
smoke test and advisory scan.

## How to submit changes

1. **Open an issue first** for anything that is not an obvious bugfix, so the
   approach can be agreed before code lands. Reference the relevant backlog
   task ID (`GLM-xx`) when one exists — the
   [backlog](docs/backlog/README.md) is the work-selection index.
2. **Branch** from `main`: `git checkout -b feature/<topic>`.
3. **Rebase onto `main`** before review (`git fetch && git rebase origin/main`);
   the project's own product workflow is rebase-based and so is this repo's.
4. **Commit** with a focused message per logical change:
   `area(scope): summary`, e.g. `policy(GLM-15): reject unknown config keys`.
   Commits should each leave `mise run check` and `mise run test` green — they
   are the checkpoints of the change.
5. **Open a pull request** targeting `main`, describing motivation, approach
   and validation evidence.

## Review expectations

- **Tests required** for behavior changes: table-driven Go tests next to the
  package; transport behavior tested against `httptest` servers, not live
  GitLab. Fixtures use synthetic names only — never real hostnames, tokens or
  organization policy.
- **Security-sensitive code** (GitLab client, policy engine, capability gate,
  approval path) must fail closed and must not log credentials; reviewers will
  check denial paths explicitly.
- **Docs travel with code**: user-visible behavior updates
  [docs/arc42](docs/arc42/README.md), runbooks and the backlog acceptance
  evidence in the same change. Diagrams are edited in
  `docs/arc42/diagrams/*.mmd` and re-embedded in the arc42 record — the check
  enforces they stay in sync.
- Consequential, hard-to-reverse decisions get an ADR under
  `docs/arc42/adr/` (see ADR-0001 for the format and status conventions).
- CI runs the same `mise` tasks as your machine; a failing check fails CI.

## Architecture and knowledge

- [Go coding standards](docs/coding-standards.md) for contributors and reviewers.
- [Project skills](AGENTS.md#project-skills) for Go implementation and review.
  They are checked in for [Codex](https://learn.chatgpt.com/docs/build-skills#where-codex-loads-local-skills)
  and [Claude Code](https://code.claude.com/docs/en/skills#choose-where-skills-load).
  Both use the same repository-owned skill files under the project license.
- [Documentation map](docs/README.md) — canonical records and ownership
- [arc42 architecture record](docs/arc42/README.md) — including
  [architecture constraints](docs/arc42/README.md#2-architecture-constraints)
  that bind contributions (stdio-only, fail-closed, policy-narrowing-only)

## License

By contributing you agree your contributions are licensed under the
[Apache License 2.0](LICENSE). For reused third-party material, include
documented permission and attribution (see [NOTICE](NOTICE)).
