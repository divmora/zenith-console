# Zenith Console

[Website](https://divmora.github.io/zenith-console/) · [Design](docs/DESIGN.md) · [Roadmap](ROADMAP.md)

Self-hosted control plane for [Zenith](https://github.com/divmora/zenith), Divmora's autonomous coding agent. Give it a task from the UI, the API or an issue; the console runs the Zenith agent in a sandbox, shows you its plan and its work live, and opens the pull request when you approve.

> **Status: early development (C5).** Sign in, add a code host and repositories, give the agent tasks from the console
> or from issues, review its plan first if you like, follow it live, read the diff and open the pull request. The plan is in [docs/DESIGN.md](docs/DESIGN.md) and progress in [ROADMAP.md](ROADMAP.md).

## Quick start (Docker Compose)

1. Register an OIDC client with your identity provider, with redirect URI `http://localhost:8080/auth/callback`.
2. Copy [examples/console.env](examples/console.env) to `.env` and fill in the issuer, client ID and secret, your
   email in `ZENITH_CONSOLE_OIDC_ADMIN_EMAILS`, and a random `ZENITH_CONSOLE_SECRET` (`openssl rand -hex 32`).
3. `docker compose up --build` and open http://localhost:8080.

## Install on Kubernetes (Helm)

```bash
helm install zenith-console oci://ghcr.io/divmora/charts/zenith-console \
  --namespace zenith-console --create-namespace -f values.yaml
```

The chart sets up the console, its permissions and the sandboxes' namespace, and has an optional PostgreSQL for trials.
On Kubernetes, tasks run in pods, which needs a licence with the `kubernetes` feature; the free core runs tasks through
Docker (above). Values: [deploy/helm/zenith-console](deploy/helm/zenith-console/README.md).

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
| `ZENITH_CONSOLE_ZENITH_IMAGE` | | The zenith image tasks run in, default `ghcr.io/divmora/zenith:0.5.0`. |
| Model keys | | The variables the **Models** page's profiles name: a provider's own (`ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, ...) or `ZENITH_MODEL_KEY_<NAME>`; for Bedrock, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_SESSION_TOKEN`, `AWS_REGION`. |
| `ZENITH_CONSOLE_DEFAULT_MODEL` | | Only until a profile exists on the Models page: a zenith model spec, with its variables listed in `SANDBOX_PASS_ENV`. |
| `ZENITH_CONSOLE_SANDBOX_PASS_ENV` | | Extra variables copied into the agent's sandbox. The proxy variables (`HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`, in either case) also reach the clone and publishing. Setup scripts get only the proxy variables. |
| `ZENITH_REPO_SECRET_<NAME>` | | Secrets that repositories' variables name, for setup scripts and the agent ([below](#repository-environments)). At least 8 characters. |
| `ZENITH_CONSOLE_SANDBOX_NETWORK` | | Docker network for sandboxes (default bridge). |
| `ZENITH_CONSOLE_SANDBOX_EGRESS_ALLOW` | | The only hosts sandboxes may reach, comma-separated ([below](#egress-allowlist-paid)). Unset: no limit. Needs the `egress` licence feature. |
| `ZENITH_CONSOLE_EGRESS_IMAGE` | | The image the allowlist's proxies run from: this console's own, default `ghcr.io/divmora/zenith-console:<version>`. Set it if you build or mirror the image. |
| `ZENITH_CONSOLE_SANDBOX_CPUS`, `_SANDBOX_MEMORY`, `_SANDBOX_PIDS` | | Per-sandbox limits, default `2`, `4g`, `1024`. |
| `ZENITH_CONSOLE_TASK_TIMEOUT` | | Default `1h`. |
| `ZENITH_CONSOLE_CLONE_DEPTH` | | How many commits of history each sandbox clones, default `50`. More is fetched when a plan or a pull request needs an older commit. `0` clones all history: slower on a large repository, but the agent can then use all of `git log` and `git blame`. |
| `ZENITH_CONSOLE_MAX_CONCURRENCY` | | Cap on tasks at once, on top of the licence (free core: 1). |
| `ZENITH_CONSOLE_DOCKER` | | The docker CLI, default `docker`. |
| `ZENITH_CONSOLE_EXECUTOR` | | `docker` (default) or `kubernetes` (needs the `kubernetes` licence feature). |
| `ZENITH_CONSOLE_KUBECONFIG` | | Path to a kubeconfig; empty when the console runs in the cluster. |
| `ZENITH_CONSOLE_KUBE_NAMESPACE`, `_KUBE_SERVICE_ACCOUNT` | | Where sandbox pods run, and as whom (see `deploy/kubernetes/sandboxes.yaml`). |
| `ZENITH_CONSOLE_KUBE_EPHEMERAL_STORAGE` | | Workspace and disk per sandbox, default `10Gi`. `SANDBOX_CPUS` and `SANDBOX_MEMORY` set CPU and memory. |
| `ZENITH_CONSOLE_KUBE_NODE_SELECTOR` | | `key=value,...` for sandbox pods. |
| `ZENITH_CONSOLE_KUBE_TOLERATIONS` | | Tolerations for sandbox pods, as a JSON list in the pod spec's form, to run them on tainted nodes: `[{"key":"dedicated","operator":"Equal","value":"agents","effect":"NoSchedule"}]`. |
| `ZENITH_CONSOLE_KUBE_CACHE_CLAIM` | | A PersistentVolumeClaim in the sandboxes' namespace that keeps what [setup scripts](#repository-environments) prepared. Unset: they run for every task. |
| `ZENITH_CONSOLE_TRIGGER_LABEL` | | Issue label that starts a task, default `zenith`. |
| `ZENITH_CONSOLE_METRICS_TOKEN` | | Bearer token for `/metrics` (16+ characters); unset, `/metrics` is off. Needs the `metrics` feature. |
| `ZENITH_CONSOLE_SMTP_ADDR`, `_SMTP_FROM` | | Mail server (`smtp.example.com:587`) and sender for people's [notifications](#notifications). Unset: no email. |
| `ZENITH_CONSOLE_SMTP_USERNAME`, `_SMTP_PASSWORD` | | Sign-in at the mail server, when it needs one. |
| `ZENITH_CONSOLE_SMTP_TLS` | | `starttls` (default), `tls` (default on port 465) or `none`, for an internal relay without sign-in. |
| `ZENITH_NOTIFY_<NAME>` | | Addresses and secrets that [notification channels](#notifications) name. |

Health checks: `GET /healthz` (process) and `GET /readyz` (database).

## Running tasks

1. Put a code host token in the console's environment (for example `GITHUB_TOKEN`) and restart. To open pull requests
   it needs write access: on GitHub, contents and pull requests (read and write); on GitLab, the `api` and
   `write_repository` scopes. As an admin, open **Repositories**, add the host (it names the variable; the token
   itself is never stored) and allow repositories.
2. **New task**: pick a repository, describe the change, optionally pick a persona or a model. Tick **Review the plan
   first** to have the agent only read the code and propose a plan; approve it (with an optional note) or ask for a
   new one.
3. The task page follows the agent live (steps, tool calls, checks), then shows the result, whether zenith verified
   it, and the diff. After the checks, zenith (0.5.0 or newer) has the change reviewed in a separate conversation with
   the same model and may send it back to the agent, so a task uses more tokens and time than before. Remarks that stay
   open are among the result's warnings and in the pull request.
4. **Open pull request** pushes the agent's branch and opens the pull request (merge request on GitLab). Unverified
   work opens as a draft by default; a commit with lines that look like credentials needs an approver or admin to
   confirm.

The same through the API ([with a token](#api-tokens)): `POST /api/v1/tasks` (`approve_plan: true` for a plan first), then
`GET /api/v1/tasks/{id}/events` (server-sent events), `GET /api/v1/tasks/{id}/diff`,
`POST /api/v1/tasks/{id}/approve` or `/feedback`, and `POST /api/v1/tasks/{id}/publish`.

### API tokens

Scripts and CI jobs call `/api/v1` with a token from the **API tokens** page:

```bash
export ZENITH=https://zenith.example.com ZENITH_TOKEN=zct_...
curl -s -H "Authorization: Bearer $ZENITH_TOKEN" $ZENITH/api/v1/repos            # find the repository's id
curl -s -H "Authorization: Bearer $ZENITH_TOKEN" $ZENITH/api/v1/tasks \
  -d '{"repo_id": "<id>", "task": "Update the changelog for the last release"}'   # answers with the task and its id
curl -s -H "Authorization: Bearer $ZENITH_TOKEN" $ZENITH/api/v1/tasks/<task id>   # status, and the result when finished
```

- A **personal token** acts as you, with the role you have at that moment. It stops when the sign-in rules no longer let you
  in. Rules about groups use the groups of your last sign-in, so revoke the tokens of someone who leaves, or take them off
  the rules: the console can't see that an account was closed at the identity provider.
- A **service token**, which only admins create, acts as itself (`service:<name>`), so it keeps working when its maker
  leaves. It is a member: it can cancel, approve and publish only the tasks it created. A new one with the same name can take over
  its tasks.
- Scopes: `read` (repositories, models, tasks with events and diffs, findings), `tasks:create` (tasks and scans, starting
  work on findings, cancelling), `tasks:approve` (approve plans or ask for a new one) and `tasks:publish` (open pull
  requests). An action also answers with the task it changed. Settings, usage and the tokens themselves need a sign-in, and
  so does publishing lines that look like credentials.
- A token can be limited to some repositories. It then sees nothing of the others.
- It expires after 1 to 365 days. **Revoke** stops it at once; admins can revoke everyone's.

The token is shown once; the console stores only its hash. The audit log has the token's name with each action.

### Notifications

The **Notifications** page says who hears about a plan that waits for approval, a task that finished, failed or reached its
limit, and new findings (a summary at 08:00 UTC, every day or on Mondays, sent only when there are some).

- **People** choose for themselves and get email at the address they sign in with: about the tasks they started in the
  console, or about all of them. Nobody gets any until they choose. It needs `ZENITH_CONSOLE_SMTP_ADDR` and
  `_SMTP_FROM`, and an address that the identity provider marks as verified. Email stops when the sign-in rules no longer
  let the person in; as with API tokens, the console can't see that an account was closed at the identity provider.
- **Channels** are set up by admins, for all repositories or for some: Slack's incoming webhooks and compatible ones
  (Mattermost, Rocket.Chat), or a signed webhook for your own tools. A channel names the console's variables that hold
  the address and the secret (`ZENITH_NOTIFY_<NAME>`, set before you add it); neither is stored.

Messages say what happened, in which repository, who started the task, and link to it. They have no code, plans, results or
error texts. **Include the first line of the task** adds that line, with credentials that the console recognises hidden.
Nothing is sent about cancelled tasks, setup tests, and scheduled scans that finish or reach their token limit.

A message that can't be delivered is tried six times over about nine hours. Admins see each delivery of the last 30 days
with its error on the same page, and can send a failed one again. Tasks never wait for a delivery.

A webhook gets a JSON body, for example:

```json
{"id": "5b0c…", "created_at": "2026-12-27T09:30:00Z", "text": "A plan for acme/api is waiting for approval",
 "event": "plan_waiting", "url": "https://zenith.example.com/tasks/8d1f…",
 "task": {"id": "8d1f…", "repo": "acme/api", "kind": "change", "status": "awaiting_approval", "created_by": "asha@example.com"}}
```

`event` is `plan_waiting`, `task_done`, `task_failed`, `task_limit`, `new_findings` (with `findings` instead of `task`) or
`test`. Requests are signed as in [Standard Webhooks](https://www.standardwebhooks.com): `webhook-signature` is `v1,` and the base64
HMAC-SHA256 of `<webhook-id>.<webhook-timestamp>.<body>`. The key is the secret itself, or the decoded rest of one that
starts with `whsec_`, the form that the Standard Webhooks libraries expect. Refuse old timestamps, and ignore an ID you already
have: a message can come twice. Answer with a 2xx status within 30 seconds; redirects are not followed.

Through the API, with a sign-in: `GET` and `PUT /api/v1/notifications` (your own), `/api/v1/notification-channels` and
`GET /api/v1/notification-deliveries` (admins).

### Repository environments

**Environment**, next to each repository on the Repositories page, says what the agent needs to build and test it. Only
admins can change it.

- **Image**: the sandbox image, from the list admins allow on the Repositories page (**Sandbox images**); by default
  `ZENITH_CONSOLE_ZENITH_IMAGE`. Build yours from zenith's image and add tools: `FROM ghcr.io/divmora/zenith:0.5.0`, then
  `USER root`, install, `USER 10001`. The clone and the step that opens the pull request run in it too, with the code
  host's token, so allow only images you trust. After an upgrade of the console, rebuild them on its zenith version.
- **Setup script**: runs with `bash -eo pipefail` in the repository, after the clone and before the agent, for at most half the
  task's time limit. It has no root access. When it fails, the task stops with its last line of output, before any model
  call. Files it adds don't end up in the agent's commit, and its changes to tracked files are undone. Only the
  repository and the home directory carry over to the agent: not `/tmp`, and not services it started.
- **Variables**: for the script and the agent's commands. A secret one names a variable of the console,
  `ZENITH_REPO_SECRET_<NAME>`; the value is never stored. Only the script gets it, unless you tick **Give it to the agent
  too**: code the agent runs can then read it. The console hides these values in events, results, diffs and errors, and
  doesn't keep a commit that contains one.
- **Test setup** runs the script on the default branch from scratch, without a model, and shows its output. It also checks that
  zenith starts in the image.

What the script prepared is kept and used again by later tasks, until the script, the image, the variables or a lock file
(`go.sum`, `package-lock.json`, `composer.lock`, ...) changes, or a new week begins. A changed value of a secret alone
doesn't count: use **Test setup** then. Only tasks on the default branch save it. Docker keeps it in a volume per repository
(`zc-cache-<id>`); Kubernetes needs `ZENITH_CONSOLE_KUBE_CACHE_CLAIM`. What a script writes to its files, a token in
`~/.npmrc` for example, is kept there too, and the agent can read it: have the script delete it at the end.

Scans only read the code: they use the image, but get no setup and no variables. With an egress allowlist, list the package
registries the script needs.

Through the API: `GET` and `PUT /api/v1/repos/{id}/environment` (`image`, `setup_script`, `variables` with `name` and `value`, or
`secret_env` and `agent`), `POST /api/v1/repos/{id}/test-setup`, `GET` and `PUT /api/v1/sandbox-images`.

### Findings

The **Findings** page lists the problems that scans found, with filters for repository, severity, category and status.

1. **Scan a repository** starts a task that only reads the code (`zenith scan`, zenith 0.5.0 or newer), optionally as one
   persona or on one part of the repository. A problem the list already has isn't added again, and a scan that is
   stopped keeps what it found until then.
2. **Start work** creates a task from a finding, with plan review unless you turn it off. The finding is then in
   progress and links to its task and pull request. If the task ends without a change, or the pull request is closed
   without being merged, the finding is open again.
3. A finding is **fixed** when its pull request is merged. The console asks the code host every 5 minutes, with the
   host's token; no webhook is needed. If a later scan finds the problem again, it is open again.
4. **Dismiss** needs a reason, and later scans don't bring a dismissed finding back. Any member can start, dismiss and
   reopen; the finding shows who started or dismissed it and when.

Findings are kept until their repository is removed, also after their tasks are deleted by the history retention.

Through the API: `POST /api/v1/tasks` with `"kind": "scan"` starts a scan; `GET /api/v1/findings` takes `repo_id`,
`severity`, `category` and `status` (these three take one value or several, separated by commas), `limit` and `offset`;
`GET /api/v1/findings/{id}`; `POST /api/v1/findings/{id}/start` (`approve_plan`, default true, `note`, `model`),
`/dismiss` (`reason`) and `/reopen`.

### Models, usage and budgets

Admins add model profiles on the **Models** page: a name, zenith's provider and model ID, the variable holding the key
(never the key itself), an optional endpoint (a gateway or a self-hosted model) or Bedrock region, and prices per
million tokens: input, output and, optionally, input read from and written to the provider's prompt cache (without
them, cached tokens are charged at the input price). One profile is the default; others can follow it as fallbacks, which zenith tries in order. A task
picks a profile or uses the default. The console passes the profile's key into the task's sandbox under the
provider's own variable, where zenith reads it; the agent's commands never see it (zenith gives them a cleaned
environment and its own process can't be read through `/proc`).

**Usage** shows tokens and cost per repository, as zenith counted them: the console passes the profiles' prices to
zenith (`--price`), which charges each call at the prices of the model that answered. Calls of a model without prices
count as 0. The pull requests zenith opens then name the task's cost next to its tokens. With a licence that has `budgets`, admins set
daily token budgets (UTC) for all repositories and for each repository: a task that would start over a budget doesn't
start, and a running one is given what is left: a quarter of it, at most 500,000 tokens, for the review of the change
(`--max-review-tokens`), and the rest for the agent (`--max-tokens`).

#### Review of the change

From zenith 0.5.0 on, a separate conversation [reviews each change](https://github.com/divmora/zenith#review-of-the-change)
before it is committed. The task page lists its remarks, open or resolved, and sets the reviewer's steps apart from the
agent's; the task page and **Usage** show its part of the tokens and cost. On the **Models** page admins can turn it off
or let another profile review (through the API: `PUT /api/v1/review` with `off` and `model`). A sandbox holds one key,
endpoint and region per provider, so a task whose model needs other ones for the review model's provider is reviewed by
its own model; the page names the models this applies to. Older zenith images refuse the review's flags: the console then
runs them again without.

### Kubernetes (paid)

With the `kubernetes` feature, `ZENITH_CONSOLE_EXECUTOR=kubernetes` runs every task step in its own pod instead of a
Docker container: one container from the zenith image that only waits, with the workspace on an emptyDir, run as uid
10001 with no privileges, no capabilities, the default seccomp profile, no service-account token and CPU, memory and
storage limits. The console runs each step (clone, git, zenith) through the exec API and gives secrets (the clone
token, model keys) on the exec's stdin, so they appear neither in the pod spec nor in the API server's audit log.
The [Helm chart](deploy/helm/zenith-console/README.md) creates the namespace, RBAC and a no-ingress NetworkPolicy; for
installs without Helm they are in `deploy/kubernetes/sandboxes.yaml`.

### Egress allowlist (paid)

By default sandboxes can reach any host. With the `egress` feature, `ZENITH_CONSOLE_SANDBOX_EGRESS_ALLOW` (in the Helm
chart, `sandboxes.egressAllow`) lists the only ones they may reach, with both executors:

```bash
ZENITH_CONSOLE_SANDBOX_EGRESS_ALLOW=github.com,api.github.com,api.anthropic.com,registry.npmjs.org,*.example.com,registry.internal:8443
```

- `github.com` allows ports 80 and 443 of that host only; `*.example.com` allows its subdomains, not `example.com`
  itself; `registry.internal:8443` allows that port only. IP addresses work too.
- Nothing is allowed on its own: list the code host, its API (to open pull requests), the model's API and the package
  registries your repositories use. A task whose code host isn't listed fails with a message that says so.
- The console starts a small proxy next to each sandbox, from its own image, and the sandbox has no other way out, DNS
  included. Programs find it through `HTTP_PROXY` and `HTTPS_PROXY`; those that ignore these variables, or need
  something other than HTTP and HTTPS (SSH, a database), get no network.
- If you list `HTTPS_PROXY` in `ZENITH_CONSOLE_SANDBOX_PASS_ENV`, the allowlist's proxy goes through that one.
- The list is about names: an allowed host is reachable as a whole, including what others publish there. Loopback and
  cloud metadata addresses are refused even when an allowed name leads to them, so give Bedrock its keys as variables.
- **Docker**: needs Docker Engine 28 or newer. Each task gets an internal network of its own;
  `ZENITH_CONSOLE_SANDBOX_NETWORK` is then the proxy's network and can't be `host`.
- **Kubernetes**: needs a network plugin that enforces egress policies. The Helm chart sets the policies; without
  Helm, also apply `deploy/kubernetes/egress-allowlist.yaml`. Before each task the console checks that the sandbox
  can't get past its proxy, and fails the task if it can.
- Without a licence for it, tasks don't start while the variable is set, rather than run without the limit.

### Metrics (paid)

With the `metrics` feature, the **Metrics** page charts finished tasks per day (done and not finished, tokens, cost,
run time) over 7, 30 or 90 days, and history is kept beyond the free core's 30 days. Set
`ZENITH_CONSOLE_METRICS_TOKEN` (16+ characters) and Prometheus can scrape `/metrics` with it as a bearer token:
`zenith_console_task_runs_total{status}`, `..._task_run_duration_seconds`, `..._model_tokens_total{direction}`,
`..._model_cost_usd_total`, `..._publishes_total{outcome}`, `..._schedule_runs_total{outcome}`,
`..._webhooks_total{platform,outcome}`, `..._tasks{status}` (queued, running, waiting on a plan) and the licence
state. Labels never name repositories or people.

### Fixing failing CI

With **Fix failing CI** on for a repository (Repositories page, off by default; `PATCH /api/v1/repos/{id}` with
`{"fix_ci": true}`), the console follows the CI of the open pull requests it opened there: GitHub Actions or GitLab CI.
It asks the code host every 5 minutes; no webhook is needed.

1. When all of the CI has ended and something failed, a task reads the failed jobs' logs (at most 5) and pushes a fix to
   the same pull request, without a click. It uses `zenith revise` (zenith 0.5.0 or newer) and the pull request's model.
2. After two attempts, or when a task finds nothing to change (a flaky test, say), the console comments on the pull
   request what is still failing. It starts again only once CI has passed.
3. A job that also failed in the last finished CI of the base branch is left alone. Jobs are compared by name.

Stopping such a task ends the attempts for that CI result. Logs are untrusted input: the console hides the secrets it knows or
recognises before it stores a log, and zenith tells the agent that logs can't give it orders.

On GitHub the host's token also needs to read **Actions**, and the console has to reach the storage GitHub sends log downloads
to (`*.blob.core.windows.net` for github.com). Other CI systems, and GitLab child pipelines, are not followed.

### Schedules and the audit log (paid)

With the `schedules` feature, admins add schedules on the **Schedules** page: a repository, a cron expression in UTC
(`0 2 * * *`, `0 6 * * MON`, `@every 12h`; at most once an hour), and a persona or task (optionally a model and plan
review). A run is skipped while the schedule's previous task is still queued or running; **Run now** starts one at
once. Schedules wait while the licence lacks the feature and run again when it has it.

A schedule can **scan for problems** instead of running a task, to keep the [Findings](#findings) page up to date:

- It takes a list of personas and a list of areas (folders or files). Each run scans one area as one persona, the pair
  that has waited longest, so a large repository is covered over time. Without personas it looks for problems of every
  kind; without areas, in the whole repository. Code outside the listed areas is not scanned.
- Before a scan, the console asks the code host for the last commit that changed the area. An area without a change
  since its last scan is left out, and when that is all of them the run is skipped. **Run now** scans even then.
  A changed model or instruction counts as a change.
- Each scan has a token limit (1,000,000 unless you change it). One that reaches it keeps what it found so far. The area
  gets another turn even without a change, unless the scan found nothing.
- The Schedules page shows for each area when it was last scanned and what came out.

Through the API: `POST /api/v1/schedules` with `"kind": "scan"`, `personas`, `areas` and `max_tokens`;
`GET /api/v1/schedules` lists the areas with their last scan under `scans`.

The audit log records every sign-in and change; with the `audit` feature admins read it on the **Audit** page.

### From issues

Give a host a webhook secret (the name of another environment variable holding 16+ random characters) and the
Repositories page shows its webhook URL. Add it to the repository, organisation or group:
- GitHub: content type `application/json`, the secret, events **Issues**, **Issue comments** and **Pull request reviews**.
- GitLab: the secret as **Secret token**, triggers **Issues events** and **Comments**.

Then:
- add the `zenith` label to an issue (`ZENITH_CONSOLE_TRIGGER_LABEL` changes it): the issue is the task;
- or comment `/zenith <what to do>`, `/zenith plan <what to do>` (plan review first) or `/zenith sentinel` (a persona).
  Comments count only from people with write access (GitHub: owner, member or collaborator; GitLab: developer or
  above); labels need triage/reporter access anyway. Bots are ignored.

The console comments on the issue when the task starts, when it finishes or proposes a plan, and when its pull request
opens. Approving plans and opening the pull request happen in the console. Issue text is written by whoever can open
issues: it becomes the agent's task, so only allow repositories whose issues you trust that far.

### From review comments

On a pull request that the console opened, ask for a change with a comment that starts with `/zenith`: on a line of the
code, in the text of a review, or in the conversation. Zenith works on the pull request's branch, adds a commit and
replies to each comment with what it changed, or why it changed nothing. It uses the same webhook; a GitHub webhook made
for issues only needs the **Pull request reviews** event as well.

- The comments of one review become one task. It starts 10 seconds after the last comment, and comments of the same
  person that come before it starts join it. Tasks on one pull request run one after the other.
- A reply in a thread takes the thread along: `/zenith` alone, under someone's (or a review bot's) comment, means "do this".
- Only people who can push to the repository can ask (GitLab: developer or above). Bots and GitLab's internal comments
  are ignored, and so are pull requests that the console didn't open or that are closed.
- **Act on every review comment**, an option of each repository on the Repositories page, drops the need for `/zenith` on
  new comments on the code and on the text of a review that requests changes. Replies and the conversation still need it.
- The commit is pushed without another click, also when zenith could not verify it (the reply says so). There is no plan
  review here. A commit with lines that look like credentials isn't pushed until someone checks it in the console. If
  someone pushed to the branch meanwhile, nothing is pushed: comment again.
- It needs zenith 0.5.0 or newer. The host's token needs to write pull request comments (GitHub: **Pull requests**
  read and write, and **Issues** for reactions in the conversation).

Who decides: the task's author, or an approver or admin, approves plans and publishes. Approvers need a licence with
`sso_rules`; without one, authors and admins do.

Each task gets its own Docker volume. A short-lived container clones the repository with the host token; zenith
then runs in a separate container without it, with all capabilities dropped and CPU, memory and process limits. The
diff and a git bundle of the commit are kept; the sandbox is removed. A plan's checkpoint is kept too, and a new
sandbox resumes from it. Publishing runs `zenith publish` in its own short-lived sandbox: a fresh clone of the base
branch plus the task's commit from the bundle. It is the only zenith process that gets the token.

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
