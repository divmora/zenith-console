# AGENTS.md: Zenith Console

Org-wide rules: [divmora/.github AGENTS.md](https://github.com/divmora/.github/blob/main/AGENTS.md).
Licence: **Elastic License 2.0** (one licence for the whole repo). Paid features are protected by
licence keys, and ELv2 forbids circumventing them. The agent it drives,
[`zenith`](https://github.com/divmora/zenith), is Apache 2.0: never copy console code into the agent repo,
and never put agent logic (prompts, tools, verification) in the console.

The plan is [docs/DESIGN.md](docs/DESIGN.md). Milestone status: **C1 backend** (the UI is next).

## Layout

```
cmd/zenith-console/   serve, migrate, version
internal/config/      ZENITH_CONSOLE_* environment configuration
internal/auth/        OIDC sign-in (PKCE, nonce, signed flow cookie), sessions, roles, CSRF;
                      authtest/ is a fake OIDC provider for tests
internal/ee/license/  Divmora licence keys (license-go DIV1): paid features + limits;
                      licensetest/ issues keys signed by a throwaway key for tests
internal/server/      routes: health, /api/v1 (hosts, repos, tasks, SSE events, diff), the embedded UI (ui/, placeholder)
internal/tasks/       the runner: claims queued tasks within the concurrency limit, heartbeats, cancel,
                      stale-task recovery, history retention; Hub wakes event streams
internal/executor/    sandboxes: Docker (volume per task, clone container with the token, zenith container
                      without it); executortest/ is a scripted fake
internal/store/       Store interface, Memory (tests), Postgres (pgx) with embedded migrations
                      applied under an advisory lock
```

## Invariants

- **Free/paid is by feature, never by environment.** Paid features are listed in `license.All`; check them
  with `License.Has` / `License.Require`. A missing or expired key (after grace) turns paid features off;
  it never stops the free core or locks data.
- **Sessions:** only the SHA-256 of the session cookie is stored. Every request re-checks the session
  against the current sign-in rules and licence, so removing someone (or the sso_rules feature) ends
  their session at once.
- **CSRF:** every non-GET API call needs the session's `X-CSRF-Token` and, when sent, a same-origin `Origin`.
- **Roles:** admin > approver > member (`auth.AtLeast`). Without a licence only admin_emails and
  member_emails sign in.
- **UI:** no inline scripts or styles; the CSP is `script-src 'self'`.
- **Audit:** actions are always recorded; viewing the log needs the `audit` feature.
- **Tokens never reach the agent:** only the clone container gets the code host token (as git environment
  config, never in `.git/config`); zenith's container gets only `SANDBOX_PASS_ENV`. Values travel through the
  docker client's environment, never its arguments.
- **The console reads zenith, it doesn't reimplement it:** tasks run `zenith run --events -`; the console stores each
  event line as zenith wrote it and takes the outcome from the `task_finished` event's result
  (`github.com/divmora/zenith/pkg/protocol`).
- **A finished task has no sandbox left:** the runner removes it before recording the outcome.

## Verification

```bash
make test       # go test -race ./...
make test-db    # plus PostgreSQL store tests in Docker
ZENITH_CONSOLE_TEST_DOCKER=1 go test ./internal/executor/   # the real zenith image, a public repo, a fake model
make lint       # golangci-lint v2, as in CI
make build
```
