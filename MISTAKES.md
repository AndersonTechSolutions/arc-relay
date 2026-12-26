# MISTAKES.md

Repo-specific, code-level traps. Promotion ratchet: Observations (1 hit) →
Patterns (2) → Enforced Rules (3, stable ID). Increment the hit count when an
entry saves you; promotions never demote.

## Enforced Rules (check every task)

- **ARC-01** — Open PRs with `gh api repos/AndersonTechSolutions/arc-relay/pulls --input -` (or `--repo AndersonTechSolutions/arc-relay --head AndersonTechSolutions:<branch>`), and pin `--repo` on `gh pr checks/merge`. Never bare `gh pr create`: this clone is a fork and `gh` can default to the public upstream `comma-compliance/arc-relay`. Every `gh` command takes `-R AndersonTechSolutions/arc-relay` (e.g. `gh pr create -R AndersonTechSolutions/arc-relay -B main`). (hits: 5)
- **ARC-02** — Run tests, vet, govulncheck and gosec with `-tags sqlite_fts5` (`make test` or `CGO_ENABLED=1 go test -tags sqlite_fts5 ./...`); without it the memory migrations fail with "no such module: fts5". (hits: 3)
- **ARC-03** — In a `golang:*-alpine` container, `apk add gcc musl-dev sqlite-dev git` and set git `safe.directory` and user before `go test`; the `internal/web` CheckDrift tests shell out to git. From a git worktree, also mount the main checkout's `.git` at its original absolute path, or git fails with "gitfile does not point to a valid repository". (hits: 3)

## Patterns (promote at 3 hits)

## Observations (first sightings)

- 2026-09-17: A `store.Open(":memory:", …)` test DB looked empty ("no such table: memory_sessions") from a goroutine → `database/sql` opens a new pool connection per concurrent caller and every new connection to `:memory:` is a *separate* empty SQLite database → any test that exercises goroutines (queue workers, cron, handlers under load) must open a file DB under `t.TempDir()`; `:memory:` is only safe for single-goroutine tests. (hits: 1)
- 2026-09-17: Wrote a migration with `ON CONFLICT(session_id, uuid)` against a *partial* unique index (`WHERE uuid IS NOT NULL`) → SQLite rejects the clause unless the index predicate is repeated or the index is non-partial → keep `idx_memory_messages_session_uuid` non-partial (multiple NULLs are allowed under a unique index) and add a regression test that exercises the conflict clause. (hits: 1)
- 2026-10-24: Bumping `golang.org/x/crypto` to v0.56.0 silently raised the `go` directive in go.mod to 1.26.0 → the official `golang:*-alpine` images pin `GOTOOLCHAIN=local`, so a 1.25 builder can't build it → when a dep bump raises the `go` line, bump `Dockerfile` (`golang:X-alpine`) and every `go-version:` in `.github/workflows/*.yml` in the same commit. (hits: 1)
- 2026-10-24: HTTPS `git push` of a branch touching `.github/workflows/*` was rejected ("refusing to allow an OAuth App to create or update workflow … without `workflow` scope") → the gh OAuth token lacks `workflow` scope → push over SSH with the ATECHPCS key from 1Password (see the `github-ssh-push-key` memory). (hits: 1)
