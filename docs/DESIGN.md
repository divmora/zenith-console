# Zenith Console: design

Status: agreed 2026-12-13; C0 to C5 built. Covers the **console repo only** (`divmora/zenith-console`, Elastic
License 2.0). The agent is [`divmora/zenith`](https://github.com/divmora/zenith) (Apache 2.0); its design is in
that repo's `docs/DESIGN.md`.

## 1. What it is

A self-hosted control plane that gives a team the "hand a task to an agent, review the PR" experience on their own
infrastructure. One Go binary with an embedded React UI and PostgreSQL. It drives the `zenith` CLI inside sandboxes
and **never reimplements the agent**: the boundary between the repos is the CLI contract in zenith's
`pkg/protocol` (flags, events, result file, checkpoint, exit codes).

It follows the [code-review-console](https://github.com/divmora/code-review-console) model: free core, paid
features behind a Divmora licence key (license-go DIV1 tokens), split by feature, never by environment.

## 2. Non-goals

- Divmora does not host it. ELv2 forbids third parties offering it as a service; Divmora may offer a hosted
  version later, but that is a separate decision.
- No agent logic in the console: prompts, tools, verification and compaction stay in `zenith`.
- No `local` executor. The agent runs code from the repository it works on; it always runs in a container.

## 3. How a task flows

```
 intake ──► queue ──► executor (sandbox) ──► plan? ──► approve / feedback ──► resume ──► review ──► publish
 UI/API/issue   Postgres   docker | kubernetes      events (SSE) to the UI                 trusted step
```

1. **Intake.** UI form, `/api/v1/tasks`, or an issue trigger: a `zenith` label, or a `/zenith <task>` comment from
   an allowed user. A task names repository, base branch, task text, optional persona and model, and whether a plan
   needs approval.
2. **Queue.** Durable queue in PostgreSQL (`FOR UPDATE SKIP LOCKED`), so pending tasks survive restarts and several
   console instances can share work. Global and per-repository concurrency caps; one running task per target branch.
3. **Executor.** Starts a container from `ghcr.io/divmora/zenith:<version>` with a fresh clone of the base branch.
   The clone has only recent history (`ZENITH_CONSOLE_CLONE_DEPTH`); more is fetched when a resumed plan or
   publishing needs an older commit. It uses a short-lived read-only token, removed from the workspace before the
   agent starts. The console picks the zenith image version, or the repository names another allowed image; tasks
   record it. The repository's setup script then runs, before the agent and without the model's key; what it prepared
   is kept for later tasks.
4. **Live view.** The executor runs `zenith run --events -` and streams events to the console, which stores them and
   forwards them to the UI over SSE: steps, tool calls, checks, warnings, cost.
5. **Plan approval.** With approval on, the console runs `zenith run --approve-plan --checkpoint FILE`. On exit
   code 10 it stores the checkpoint and shows the plan. Approve or send feedback in the UI; the console starts a new
   sandbox and runs `zenith resume --approve | --feedback` from the stored checkpoint.
6. **Review.** The UI shows the result: status, `verified`, checks, warnings, uncovered files, secret findings, the
   diff and the commit. The work stays as a commit in the sandbox's repository until published (step 7). The
   result's `commit_sha` and the repository bundle are kept by the console.
7. **Publish.** `zenith publish` runs in a separate, trusted step with the host credential (GitHub App installation
   token or GitLab token). The agent's sandbox never has push credentials. Unverified work and secret findings
   follow zenith's rules: draft PR, refusal without an explicit override by an approver.

## 4. Security model

- **Model keys (decided 2026-12-13: as in code-review-console).** Admins keep model profiles that name the console's
  key variables; the console passes the task's key into its sandbox under the provider's own variable. zenith keeps it
  from the agent's commands (cleaned environment) and its process unreadable through `/proc` (zenith #13). Cost and
  budgets come from zenith's own usage count. A model proxy (a pass-through per provider, with Bedrock requests
  re-signed, so keys never enter sandboxes) stays a later hardening option.
- **No secrets in the workspace.** Clone tokens are removed before the agent runs; host tokens exist only in the
  publish step.
- **Sandbox limits.** CPU, memory, process count and run time per task; network egress allowlist (paid): a proxy
  next to each sandbox (`zenith-console egress-proxy`, from the console's image) lets through the listed host names,
  and the sandbox can reach only that proxy: an internal Docker network per task, or a NetworkPolicy the console
  checks from inside the sandbox before using it.
- **Sign-in.** OIDC only, as in code-review-console. Roles: admin, approver, member.
- **API tokens.** For scripts and CI, stored as a hash. A personal token acts as its owner, whose role is worked out again
  on every request; a service token is a member of its own. Scopes and repositories only narrow that.
- **Redaction.** zenith redacts results and events by default; the console keeps that default and never stores
  unredacted output.

## 5. Free core and paid features

Paid features need a licence key in every environment (dev and CI included), listed in `internal/ee/license`.
A missing or expired key (after the grace period) turns paid features off; it never stops the free core.

| Free | Paid (Enterprise) |
|---|---|
| One code host connection | Multiple code hosts and bot identities |
| UI, API (with tokens) and issue-label/comment triggers | Scheduled and recurring persona runs (for example Sentinel nightly) and scans |
| Plan approval, live view, publish | Kubernetes executor |
| Docker executor, **one task at a time** | Parallel tasks, priorities, per-repository caps |
| Model proxy | Per-team and per-repository token and cost budgets |
| Built-in personas, findings list and manual scans, fixing failing CI | Organisation-wide custom personas and task policies |
| Image, setup script and variables per repository | |
| Notifications: email, Slack-compatible and signed webhooks | |
| OIDC sign-in | SSO domain and group rules, approver roles |
| 30-day history | Long history and metrics, audit log, sandbox egress allowlist |

Unlike code-review-console, the Docker executor is free: the free tier must still run the agent in a sandbox.

**Pricing** (per instance, before GST; Enterprise only plus trial, the plans license-portal issues today):
₹2,40,000/year, ₹66,000/quarter, ₹24,000/month. Onboarding is included with the first annual term. Licence product
ID `zenith-console`. Zoho items are created at the first paid release.

## 6. Architecture

```
cmd/zenith-console/        main: serve, migrate, version
internal/server/           HTTP: /api/v1, webhooks, SSE, embedded UI
internal/config/           ZENITH_CONSOLE_* environment configuration
internal/auth/             OIDC sessions and roles
internal/hosts/            GitHub App and GitLab: repos, issues, tokens, webhooks
internal/tasks/            task model, state machine, queue
internal/executor/         docker and kubernetes (from code-review-console)
internal/modelproxy/       per-task tokens, provider calls, cost accounting
internal/notify/           notifications: queue, email, Slack-compatible and signed webhooks
internal/egress/           the sandboxes' egress allowlist and its proxy
internal/store/            PostgreSQL, migrations
internal/ee/license/       licence key, features, grace (license-go)
web/                       React UI, built into the binary
```

Shared code is **copied** from code-review-console (OIDC, admin, store, executor, hosts, secrets, licence) rather
than extracted into a shared module now; extract once both have settled. The console imports zenith's public
`pkg/protocol` and `pkg/llm` packages.

**Task states:** `queued → running → awaiting_approval → queued → running → done | failed | budget_exceeded |
cancelled | error`. Publishing is tracked beside the status (`publish_state`: running, done with the PR's URL, or
failed and retryable), so the status keeps saying what the agent did. Every change is audited with who caused it.

## 7. Milestones

| # | Name | Done when |
|---|---|---|
| C0 | Scaffold | Repo files, CI, release-please; licence package; Postgres store and migrations; OIDC sign-in; `zenith-console version` |
| C1 | Run a task | Code host and repository allowlist; task form; Docker executor runs `zenith run`; events stored and streamed; result and diff view |
| C2 | Plan and publish | Checkpoint stored; approve and feedback in the UI; resume in a new sandbox; publish with the host credential |
| C3 | Triggers | Webhooks; issue label and `/zenith` comment; status and PR link posted back to the issue |
| C4 | Models and usage | Model profiles with named keys, default and fallbacks; cost per task and repository; daily budgets (paid) |
| C5 | Paid features | Kubernetes executor, parallel tasks, scheduled runs, budgets, audit log, metrics |
| C6 | Release | license-portal product entry, Zoho items, docs site, `ghcr.io/divmora/zenith-console` image |

C0–C2 can be built while the agent is tested. The console is not sold before the agent's go/no-go (zenith
`docs/DESIGN.md` section 8): about ten real tasks that come out mostly mergeable at an acceptable cost.

## 8. Before the first paid key

- The agent's go/no-go is met (Pixelvide's test counts towards it), and the zenith image is published.
- The license-go signing key is rotated.
- license-portal has a `zenith-console` product.

## 9. Open questions

- Model proxy shape (section 4).
- Bitbucket: zenith `publish` supports GitHub and GitLab only.
- Where sandboxes keep the workspace between plan and resume (fresh clone plus checkpoint is the default).
- Repository bundles for unpublished work: retention, and size limits.
