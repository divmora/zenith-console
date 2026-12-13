# Zenith Console

Self-hosted control plane for [Zenith](https://github.com/divmora/zenith), Divmora's autonomous coding agent. Give it a task from the UI, the API or an issue; the console runs the Zenith agent in a sandbox, shows you its plan and its work live, and opens the pull request when you approve.

> **Status: early development (C1).** Sign in, add a code host and repositories, give the agent tasks, follow them
> live and read the diff, in the web UI or the API. Opening the pull request comes next (C2). The plan is in [docs/DESIGN.md](docs/DESIGN.md) and progress in [ROADMAP.md](ROADMAP.md).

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
| `ZENITH_CONSOLE_ZENITH_IMAGE` | | The zenith image tasks run in, default `ghcr.io/divmora/zenith:0.1.1`. |
| `ZENITH_CONSOLE_DEFAULT_MODEL` | | zenith model spec for tasks that name none, e.g. `bedrock:<model-id>`. |
| `ZENITH_CONSOLE_SANDBOX_PASS_ENV` | | Variables copied into every sandbox for the model (e.g. `AWS_REGION,AWS_ACCESS_KEY_ID,AWS_SECRET_ACCESS_KEY,AWS_SESSION_TOKEN` or `ANTHROPIC_API_KEY`). Until the model proxy (C4) the agent can read these. |
| `ZENITH_CONSOLE_SANDBOX_NETWORK` | | Docker network for sandboxes (default bridge). |
| `ZENITH_CONSOLE_SANDBOX_CPUS`, `_SANDBOX_MEMORY`, `_SANDBOX_PIDS` | | Per-sandbox limits, default `2`, `4g`, `1024`. |
| `ZENITH_CONSOLE_TASK_TIMEOUT` | | Default `1h`. |
| `ZENITH_CONSOLE_MAX_CONCURRENCY` | | Cap on tasks at once, on top of the licence (free core: 1). |
| `ZENITH_CONSOLE_DOCKER` | | The docker CLI, default `docker`. |

Health checks: `GET /healthz` (process) and `GET /readyz` (database).

## Running tasks

1. Put a code host token in the console's environment (for example `GITHUB_TOKEN`, read access to the repositories is
   enough) and restart. As an admin, open **Repositories**, add the host (it names the variable; the token itself is
   never stored) and allow repositories.
2. **New task**: pick a repository, describe the change, optionally pick a persona or a model.
3. The task page follows the agent live (steps, tool calls, checks), then shows the result, whether zenith verified
   it, and the diff.

The same through the API: `POST /api/v1/hosts`, `POST /api/v1/repos`, `POST /api/v1/tasks`, then
`GET /api/v1/tasks/{id}/events` (server-sent events) and `GET /api/v1/tasks/{id}/diff`.

Each task gets its own Docker volume. A short-lived container clones the repository with the host token; zenith
then runs in a separate container without it, with all capabilities dropped and CPU, memory and process limits. The
diff and a git bundle of the commit are kept; the sandbox is removed. Opening the pull request comes in C2.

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
