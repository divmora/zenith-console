# Roadmap

Milestones from [docs/DESIGN.md](docs/DESIGN.md#7-milestones). Remove items once implemented, tested and merged.

## Done

- [x] **C0 Scaffold**: repo files, CI, release-please; licence package; PostgreSQL store and migrations; OIDC
  sign-in with roles; `zenith-console version`.

## Next

- [x] **C1 backend**: code hosts (token by env var name), repository allowlist, task queue with the licence's
  concurrency limit, Docker executor running `zenith run`, events stored and streamed (SSE), diff and bundle kept,
  cancel, stale-task recovery, history retention.

## Next

- [ ] **C1 UI**: the React app replaces the placeholder page: task form, task list, live task view, diff view,
  hosts and repositories for admins, licence page.
- [ ] **C2 Plan and publish**: checkpoint storage; approve and feedback in the UI; resume in a new sandbox; publish
  with the host credential.
- [ ] **C3 Triggers**: webhooks; issue label and `/zenith` comment; status and PR link posted back to the issue.
- [ ] **C4 Model proxy**: per-task tokens; cost per task and repository; decide OpenAI-compatible vs pass-through.
- [ ] **C5 Paid features**: Kubernetes executor, parallel tasks, scheduled runs, budgets, audit log view, metrics.
- [ ] **C6 Release**: license-portal product entry, Zoho items, docs site, image.
