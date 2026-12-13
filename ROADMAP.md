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

## Next

- [ ] **C3 Triggers**: webhooks; issue label and `/zenith` comment; status and PR link posted back to the issue.
- [ ] **C4 Model proxy**: per-task tokens; cost per task and repository; decide OpenAI-compatible vs pass-through.
- [ ] **C5 Paid features**: Kubernetes executor, parallel tasks, scheduled runs, budgets, audit log view, metrics.
- [ ] **C6 Release**: license-portal product entry, Zoho items, docs site, image.
