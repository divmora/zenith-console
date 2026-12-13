# AGENTS.md: Zenith Console

Org-wide rules: [divmora/.github AGENTS.md](https://github.com/divmora/.github/blob/main/AGENTS.md).
Licence: **Elastic License 2.0** (one licence for the whole repo). Paid features are protected by
licence keys, and ELv2 forbids circumventing them. The agent it drives,
[`zenith`](https://github.com/divmora/zenith), is Apache 2.0: never copy console code into the agent repo,
and never put agent logic (prompts, tools, verification) in the console.

The plan is [docs/DESIGN.md](docs/DESIGN.md). Milestone status: **C0 (scaffold)**.

## Layout

```
cmd/zenith-console/   serve, migrate, version
internal/config/      ZENITH_CONSOLE_* environment configuration
internal/auth/        OIDC sign-in (PKCE, nonce, signed flow cookie), sessions, roles, CSRF;
                      authtest/ is a fake OIDC provider for tests
internal/ee/license/  Divmora licence keys (license-go DIV1): paid features + limits;
                      licensetest/ issues keys signed by a throwaway key for tests
internal/server/      routes: health, /api/v1, the embedded UI (ui/, placeholder until C1)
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

## Verification

```bash
make test       # go test -race ./...
make test-db    # plus PostgreSQL store tests in Docker
make lint       # golangci-lint v2, as in CI
make build
```
