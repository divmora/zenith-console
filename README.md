# Zenith Console

Self-hosted control plane for [Zenith](https://github.com/divmora/zenith), Divmora's autonomous coding agent. Give it a task from the UI, the API or an issue; the console runs the Zenith agent in a sandbox, shows you its plan and its work live, and opens the pull request when you approve.

> **Status: design.** Nothing is built yet. The plan is in [docs/DESIGN.md](docs/DESIGN.md).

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
