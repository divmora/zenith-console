# Roadmap

Milestones from [docs/DESIGN.md](docs/DESIGN.md#7-milestones). Remove items once implemented, tested and merged.

## Done

- [x] **C0 Scaffold**: repo files, CI, release-please; licence package; PostgreSQL store and migrations; OIDC
  sign-in with roles; `zenith-console version`.

## Next

- [ ] **C1 Run a task**: code host and repository allowlist; task form; Docker executor runs `zenith run`; events
  stored and streamed (SSE); result and diff view; the React UI replaces the placeholder page.
- [ ] **C2 Plan and publish**: checkpoint storage; approve and feedback in the UI; resume in a new sandbox; publish
  with the host credential.
- [ ] **C3 Triggers**: webhooks; issue label and `/zenith` comment; status and PR link posted back to the issue.
- [ ] **C4 Model proxy**: per-task tokens; cost per task and repository; decide OpenAI-compatible vs pass-through.
- [ ] **C5 Paid features**: Kubernetes executor, parallel tasks, scheduled runs, budgets, audit log view, metrics.
- [ ] **C6 Release**: license-portal product entry, Zoho items, docs site, image.
