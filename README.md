# Zenith Console

Self-hosted control plane for [Zenith](https://github.com/divmora/zenith), Divmora's autonomous coding agent. Give it a task from the UI, the API or an issue; the console runs the Zenith agent in a sandbox, shows you its plan and its work live, and opens the pull request when you approve.

> **Status: early development (C0).** Sign-in, roles, licence keys and the database are in place; running tasks
> arrives in C1. The plan is in [docs/DESIGN.md](docs/DESIGN.md) and progress in [ROADMAP.md](ROADMAP.md).

## Quick start (Docker Compose)

1. Register an OIDC client with your identity provider, with redirect URI `http://localhost:8080/auth/callback`.
2. Copy [examples/console.env](examples/console.env) to `.env` and fill in the issuer, client ID and secret, your
   email in `ZENITH_CONSOLE_OIDC_ADMIN_EMAILS`, and a random `ZENITH_CONSOLE_SECRET` (`openssl rand -hex 32`).
3. `docker compose up --build` and open http://localhost:8080.

## Configuration

All settings are environment variables.

| Variable | Required | Meaning |
|---|---|---|
| `ZENITH_CONSOLE_DATABASE_URL` | yes | PostgreSQL connection string. Migrations run on start (or `zenith-console migrate`). |
| `ZENITH_CONSOLE_PUBLIC_URL` | yes | The URL people open, e.g. `https://zenith.example.com` (no path). |
| `ZENITH_CONSOLE_OIDC_ISSUER`, `_OIDC_CLIENT_ID`, `_OIDC_CLIENT_SECRET` | yes | OIDC provider and client. |
| `ZENITH_CONSOLE_OIDC_ADMIN_EMAILS` | yes* | Admins (comma-separated). *At least one sign-in rule is required. |
| `ZENITH_CONSOLE_OIDC_MEMBER_EMAILS` | | Members: create tasks and approve their own. |
| `ZENITH_CONSOLE_OIDC_APPROVER_EMAILS`, `_ADMIN_GROUPS`, `_APPROVER_GROUPS`, `_MEMBER_GROUPS`, `_MEMBER_DOMAINS` | | Need a licence with `sso_rules`. |
| `ZENITH_CONSOLE_OIDC_SCOPES` | | Default `openid email profile`. Add your provider's groups scope for group rules. |
| `ZENITH_CONSOLE_OIDC_GROUPS_CLAIM` | | Default `groups`. |
| `ZENITH_CONSOLE_OIDC_REQUIRE_EMAIL_VERIFIED` | | Default `true`. |
| `ZENITH_CONSOLE_SECRET` | recommended | 32+ characters; signs the sign-in cookie. Generated when unset. |
| `ZENITH_CONSOLE_SESSION_TTL` | | Default `12h`. |
| `ZENITH_CONSOLE_LICENSE_KEY` / `_LICENSE_FILE` | | A Divmora licence key. Without one, an admin can paste a key in the UI. |
| `ZENITH_CONSOLE_ADDR` | | Listen address, default `:8080`. |

Health checks: `GET /healthz` (process) and `GET /readyz` (database).

## How it fits with Zenith

- **[zenith](https://github.com/divmora/zenith)** (Apache 2.0) is the agent: a CLI that runs one task in one workspace and writes events and a result file. You can use it on its own.
- **zenith-console** (this repository, Elastic License 2.0) runs many tasks for a team: intake, queue, sandboxes, plan approval, publishing, history. It drives the `zenith` CLI and never reimplements the agent.

## Free and paid

The console is free to self-host. Some features need a Divmora licence key in every environment; see [docs/DESIGN.md](docs/DESIGN.md#5-free-core-and-paid-features).

## Contributing

Contributions need a signed [CLA](CLA.md); the CLA check on your first pull request explains how.

## License

[Elastic License 2.0](LICENSE). You may run, modify and self-host the console freely. You may not offer it to others as a hosted or managed service, or bypass the licence-key checks. The [Zenith agent](https://github.com/divmora/zenith) is separately licensed under Apache 2.0.

Commercial licences: [sales@divmora.com](mailto:sales@divmora.com). Licence keys: [licensing@divmora.com](mailto:licensing@divmora.com).
