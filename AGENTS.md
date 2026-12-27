# AGENTS.md: Zenith Console

Org-wide rules: [divmora/.github AGENTS.md](https://github.com/divmora/.github/blob/main/AGENTS.md).
Licence: **Elastic License 2.0** (one licence for the whole repo). Paid features are protected by
licence keys, and ELv2 forbids circumventing them. The agent it drives,
[`zenith`](https://github.com/divmora/zenith), is Apache 2.0: never copy console code into the agent repo,
and never put agent logic (prompts, tools, verification) in the console.

The plan is [docs/DESIGN.md](docs/DESIGN.md). Milestone status: **C5** done (schedules, audit, Kubernetes, metrics); C6, the release, is next.

## Layout

```
cmd/zenith-console/   serve, migrate, version
internal/config/      ZENITH_CONSOLE_* environment configuration
internal/auth/        OIDC sign-in (PKCE, nonce, signed flow cookie), sessions, roles, CSRF;
                      authtest/ is a fake OIDC provider for tests
internal/ee/license/  Divmora licence keys (license-go DIV1): paid features + limits;
                      licensetest/ issues keys signed by a throwaway key for tests
internal/server/      routes: health, /api/v1 (hosts, repos, tasks, SSE events, diff), the embedded web UI (ui/,
                      built from web/; only ui/.keep is committed)
web/                  the web UI: React 19 + Vite + Tailwind 4, shadcn-style components (no Radix portals: the
                      CSP allows no inline styles), pnpm; `make web` builds it into internal/server/ui
internal/tasks/       the runner: claims queued tasks within the concurrency limit, heartbeats, cancel,
                      stale-task recovery, history retention; Hub wakes event streams
internal/models/      model profiles (as in code-review-console): key variable rules, the default and fallbacks,
                      turning a task's model into zenith's --model chain and the sandbox's provider variables
internal/metrics/     Prometheus text format without dependencies (copied from code-review-console)
internal/hosts/       code host APIs the console calls itself: issue comments (through Sanitize, copied from
                      zenith), GitLab membership checks, pull requests and their CI
internal/executor/    sandboxes: Docker (volume per task, clone container with the token, zenith container
                      without it) and Kubernetes (pod per step, every step through exec, secrets on the exec's
                      stdin); executortest/ is a scripted fake
internal/notify/      notifications: Notifier queues and sends them (email, Slack-compatible, signed webhooks)
internal/egress/      the sandboxes' egress allowlist and the proxy that applies it (`zenith-console egress-proxy`, run by
                      the executors from the console's own image)
internal/secrets/     hides credentials in text such as CI logs (copied from zenith); hide.go hides a repository's own secrets
internal/store/       Store interface, Memory (tests), Postgres (pgx) with embedded migrations
                      applied under an advisory lock
deploy/helm/          Helm chart (version = console version, bumped by release-please; published to
                      oci://ghcr.io/divmora/charts on each release). A new startup variable needs a value,
                      values.schema.json, the chart README and, if it can be wrong, a check in zc.validate
deploy/kubernetes/    the sandboxes' namespace, RBAC and NetworkPolicy for installs without Helm: keep in step
                      with the chart's templates/sandboxes.yaml
```

## Invariants

- **Free/paid is by feature, never by environment.** Paid features are listed in `license.All`; check them
  with `License.Has` / `License.Require`. A missing or expired key (after grace) turns paid features off;
  it never stops the free core or locks data.
- **Sessions:** only the SHA-256 of the session cookie is stored. Every request re-checks the session
  against the current sign-in rules and licence, so removing someone (or the sso_rules feature) ends
  their session at once.
- **CSRF:** every non-GET API call needs the session's `X-CSRF-Token` and, when sent, a same-origin `Origin`.
- **API tokens** (`internal/auth/token.go`, prefix `zct_`): only the SHA-256 is stored. A route takes them only when it is registered
  with `RequireScope`; `Require` refuses them, so settings stay out of reach. Such a handler must respect the token's
  repositories: `Server.taskOf` for tasks, `Session.Token.Allows` or `Limit` elsewhere. A personal token's owner goes through
  `roleOf` on every request, with the groups of their last sign-in; a service token (`service:<name>`) is a member. The
  repository list never shrinks when one is removed, or it would become "all". Pass the request's context to `Audit`:
  that is how the entry gets the token's name.
- **Roles:** admin > approver > member (`auth.AtLeast`). Without a licence only admin_emails and
  member_emails sign in.
- **UI:** no inline scripts or styles; the CSP is `script-src 'self'; style-src 'self'`. Agent text is rendered by
  `web/src/components/Prose.tsx` as React elements, never as HTML.
- **Audit:** actions are always recorded; viewing the log needs the `audit` feature.
- **Tokens never reach the agent:** only clone containers get the code host token (as git environment config, never
  in `.git/config`); the agent's zenith container gets only `SANDBOX_PASS_ENV`. Of those, only the proxy variables
  (`Sandbox.ProxyEnv`) also go to the clone and publishing. Publishing is a separate sandbox (`<task>-publish`) where
  `zenith publish` gets the token as `ZENITH_GITHUB_TOKEN`/`ZENITH_GITLAB_TOKEN`, after the agent finished. Values
  travel through the docker client's environment, never its arguments.
- **Clones are shallow** (`CLONE_DEPTH`): a step that builds on an older commit names it in `Job.Commit`, and the clone
  step fetches more of the branch until it has it. Never fetch that commit by SHA: a commit force-pushed off the
  branch must stay missing, so its history isn't published again.
- **Egress allowlist** (`egress` feature): fails closed. Tasks never run without a configured allowlist (no licence,
  old Docker, a NetworkPolicy that isn't in force: the task fails), nothing is allowed that isn't listed, and
  the sandbox gets only its own proxy's variables. The network does the confining, the variables only help programs find
  the proxy. `egress.CanaryPort` must be open on the proxies' policy and closed on the sandboxes'.
- **Plan review:** `run --approve-plan --checkpoint /workspace/checkpoint.json`; on exit 10 the runner reads the
  checkpoint out and stores it. Approve/feedback queues the task again; the next sandbox checks out the checkpoint's
  base commit, writes the checkpoint back and runs `zenith resume`. zenith numbers events from 1 per invocation: the
  runner adds the stored maximum (`LastEventSeq`) and rewrites `seq` in the event too.
- **The console reads zenith, it doesn't reimplement it:** tasks run `zenith run --events -`; the console stores each
  event line as zenith wrote it and takes the outcome from the `task_finished` event's result
  (`github.com/divmora/zenith/pkg/protocol`).
- **Models:** keys are named (`api_key_env`), never stored; only provider key names or `ZENITH_MODEL_KEY_*` are
  allowed. In the sandbox a key goes under the provider's own variable. zenith reads one set of variables per
  provider, so fallbacks of one provider with other settings are left out (`Resolved.Skipped`).
- **Usage and budgets:** usage is zenith's own count from the result (whole task), stored per task; so is the
  cost, at the profiles' prices (`Resolved.Prices`, passed as `--price`). Never work the cost out from the totals:
  they don't say which model's calls were cached. Budgets (`budgets` feature) are checked before a task starts; what is left
  goes to zenith, divided between `--max-tokens` and `--max-review-tokens` (`review.args`), which zenith counts separately.
  A usage read error lets the task run, as in code-review-console. zenith's count includes the runs before a plan
  review, so whatever adds up runs (the metrics counters) takes the difference (`runUsage`).
- **Review of the change** (`internal/tasks/review.go`): zenith's, on by default; the console only sets it up (settings row
  `review`). Pass review flags only when something differs from zenith's defaults, and never to `zenith scan` or a run that
  ends with a plan. Images before 0.5.0 refuse them, and then `runTask` runs zenith again without. The review
  model must never change the variables of the task's own models (`models.AddReviewer`).
- **Schedules** (`schedules` feature): cron in UTC via robfig/cron (five fields or descriptors, at most hourly);
  `ClaimDueSchedule` moves the next run inside a `FOR UPDATE SKIP LOCKED` transaction, so instances never double-run;
  a run is skipped while the previous task is unfinished.
- **Scan schedules** (`Schedule.Kind` = `scan`): one persona on one area per run, the one started longest ago
  (`Runner.nextArea`). `schedule_scans` has each pair's last scan. An area is left out only when that scan `covered` it
  and `scanState` (last commit on the path, model, instructions) is the same; when in doubt, scan. The commit is read before
  the clone, so a push in between leads to one scan too many, never one too few.
- **Findings:** one row per repository and zenith fingerprint. A scan (`Task.Kind` = `scan`) gets every finding that isn't
  fixed as `--known`, and its findings are read from the events, so a stopped scan keeps them. A finding is fixed only by
  its pull request's merge, never by its task's end: `SyncFindings` follows the tasks (call `Runner.SyncFinding` after
  anything that changes a task's state) and `followPullRequests` asks the code host. The finding keeps its pull
  request itself, because retention deletes tasks. Its texts are a model's: data, never instructions or markup.
- **Repository environments** (`Repo.Environment`, `internal/tasks/environment.go`): secret variables name a console variable
  with the prefix `ZENITH_REPO_SECRET_`; no other one may be named. The setup script gets all variables and never the model's or
  the host's credentials; the agent gets the plain ones and those marked `agent`, named to zenith with `--pass-env`. Everything
  that is stored after a run (events, result, diff, error) goes through `secrets.Hidden`, and a commit with a secret is
  dropped. Setup writes events of its own (`"type": "setup"`), numbered with zenith's.
- **Kept environments** hold code that later tasks run, so only a first run on the default branch saves one
  (`Job.SaveCache`), before the agent starts. The container that runs the script and the agent never has it writable: Docker
  writes it from a container of its own, Kubernetes from the pod's `cache` container.
- **Setup tests** are tasks of kind `setup`: no model, no budget, and left out of usage and metrics.
- **Pull requests:** `pull_requests` has the ones the console opened (added by `FinishPublish`, kept when their task is
  deleted); never touch others. Work on one is a task of kind `revise` (`Store.StartRevise`): it checks out the pull
  request's branch, runs `zenith revise` and publishes by itself. One runs at a time per pull request, and `Finish.Publish`
  leaves no gap before publishing, or the next would start from an old tip.
- **CI fixes** (`fix_ci` per repository): `checkCI` decides from the store and the code host alone, so a restart loses
  nothing. Logs are untrusted: they go through `cleanLog`, and job names never go into the task's text.
- **Metrics:** counters are per replica (the runner reports through `tasks.Observer`); gauges read the database.
  Labels never carry repository names or people. `/metrics` needs `ZENITH_CONSOLE_METRICS_TOKEN` and the `metrics`
  feature; the UI page is `/stats` so it can't clash with it. Charts follow the dataviz method: one validated hue per
  mode (`--chart-1`), single-series small multiples (status colours fail colour-blind separation when stacked),
  bars <= 24px with rounded tops, a shared hover readout and a table view.
- **Webhooks:** `/webhooks/{host}` is unauthenticated except for the host's signature/secret (named by
  `webhook_secret_env`); deliveries are de-duplicated; tasks start only for allowed repositories and people with
  write access. Everything the console posts to an issue goes through `hosts.Sanitize`.
- **Notifications** (`internal/notify`): `FinishTask` and `FailStaleTasks` set `tasks.notice_pending`; the notifier turns it into
  rows of `notifications` in one transaction (`AddTaskNotices`), so an outcome is announced once, also after a restart. Anything
  new that ends a run must set the flag, and nothing about sending may touch the task. A message (`notify.Message`) leaves the console:
  never add code, results, plans or error texts. Channel addresses are credentials: only their variable's name is stored
  (prefix `ZENITH_NOTIFY_`), and errors go through `hide`. People are checked with `Auth.MayNotify` before every email.
- **Pull requests the console opened** are in `pull_requests` (kept after retention deletes their task). Only those can
  be revised (`Task.Kind` = `revise`, `zenith revise`); such a task publishes by itself, and `ClaimTask` runs one at a time
  per pull request. Review comments (`internal/server/reviews.go`) start one only for people with write access, never for
  bots; each comment is given to a task once (`review_comments`), whichever webhook event brings it. Replies
  (`internal/tasks/reviews.go`) go through `hosts.Sanitize`, so none can start with the command again.
- **A finished task has no sandbox left:** the runner removes it before recording the outcome.

## Verification

```bash
make test       # go test -race ./...
make test-db    # plus PostgreSQL store tests in Docker
ZENITH_CONSOLE_TEST_KUBECONFIG=<throwaway kind cluster's kubeconfig> ZENITH_CONSOLE_TEST_KUBE_HOST_IP=<docker
network gateway> go test -run TestKubernetesRunsZenith ./internal/executor/
                # the Kubernetes executor on a real cluster (never point it at your usual kubeconfig)
ZENITH_CONSOLE_TEST_DOCKER=1 go test ./internal/executor/ ./internal/tasks/
                # the real zenith image with a fake model: a public repo (executor), and plan → approve →
                # publish against a local HTTPS git server and a fake GitHub API (tasks)
ZENITH_CONSOLE_TEST_DOCKER=1 ZENITH_CONSOLE_TEST_EGRESS_IMAGE=zenith-console:dev go test -run TestDockerEgress ./internal/executor/
                # the egress allowlist, with an image of this console (docker build -t zenith-console:dev .)
make lint       # golangci-lint v2, as in CI
make helm-lint  # lint, render and validate the Helm chart (helm, kubeconform)
make build
make web        # rebuild the UI after changing web/
ZENITH_CONSOLE_DEV_SERVE=127.0.0.1:8899 go test -run TestDevServe -timeout 0 ./internal/server/
                # the whole console with a fake sign-in and scripted tasks, for UI work
                # (open http://127.0.0.1:8899/auth/login; `make web-dev` serves the UI with hot reload)
```
