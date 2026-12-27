# Roadmap

Milestones from [docs/DESIGN.md](docs/DESIGN.md#7-milestones). Remove items once implemented, tested and merged.

## Done

- [x] **C0 Scaffold**: repo files, CI, release-please; licence package; PostgreSQL store and migrations; OIDC
  sign-in with roles; `zenith-console version`.
- [x] **C1 backend**: code hosts (token by env var name), repository allowlist, task queue with the licence's
  concurrency limit, Docker executor running `zenith run`, events stored and streamed (SSE), diff and bundle kept,
  cancel, stale-task recovery, history retention.
- [x] **C1 UI**: task list, new task form, live task view (activity, result, checks, warnings), diff view, code
  hosts and repositories, licence page, dark mode.
- [x] **C2 Plan and publish**: plan review (approve with a note, or feedback for a new plan) resumed from the stored
  checkpoint in a new sandbox; opening the pull request with `zenith publish` in its own sandbox; drafts for unverified
  work; credential-looking lines need an approver; optional API address per host.
- [x] **C3 Triggers**: GitHub and GitLab webhooks per host (signature / secret token, delivery de-duplication); the
  issue label and `/zenith` comments (with `plan` and personas) from people with write access; comments back on the
  issue when the task starts, finishes or proposes a plan, and when its pull request opens.
- [x] **C4 Models and usage** (the code-review-console approach, decided 2026-12-13): model profiles with named keys,
  a default and fallbacks; tokens and cost per task and repository; daily token budgets (paid). A model proxy that
  keeps keys out of sandboxes entirely is a later hardening option.

## Next

- [x] **C5a Schedules and audit**: scheduled persona runs (cron, UTC, run now, skipped while the previous run is
  unfinished) and the audit log page. Parallel tasks already come with a licence (no one-at-a-time limit).
- [x] **C5b Kubernetes executor** (paid): a pod per task step running the same steps through exec, secrets on the
  exec's stdin, restricted pod security, RBAC and a no-ingress NetworkPolicy in `deploy/kubernetes`.
- [x] A Helm chart for the console itself (`deploy/helm/zenith-console`), published with each release.
- [x] **C5c Metrics** (paid): Prometheus `/metrics` with a bearer token, a Metrics page (daily charts, table view),
  long history through the licence's retention.
- [x] **Egress allowlist** (paid): sandboxes reach only the listed hosts, through a proxy next to each, with Docker and
  Kubernetes.
- [x] **Findings**: manual scans (`zenith scan`), a findings list per repository, start work and dismiss, fixed when the
  pull request is merged. Scheduled scans (paid, with schedules) go through personas and areas in
  turn, with a token limit each, and leave out areas without a change.
- [x] **Fixing failing CI** on the console's own pull requests, an option per repository: `zenith revise` with the failed
  jobs' logs, at most two attempts.
- [x] **Repository environments**: an image from a list admins allow, a setup script (tested with one click, its work kept
  between tasks) and variables, secret ones by name, per repository.
- [x] **API tokens**: personal and service tokens with scopes, a limit to chosen repositories and an expiry date, named in
  the audit log.
- [x] **Notifications**: waiting plans, ended tasks and summaries of new findings, by email for each person and to Slack-compatible
  or signed webhook channels per repository, with retries and a list of deliveries.
- [ ] **Later**: a model proxy (pass-through per provider, Bedrock re-signed) so model keys never enter sandboxes.
- [ ] **C6 Release**: docs site and the licence-portal product (done); Zoho items (when the first customer needs
  them); the 0.1.0 release and its image.
