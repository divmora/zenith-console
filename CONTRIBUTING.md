# Contributing

## Prerequisites

Go 1.27+, Node.js 26 with pnpm (the release `web/package.json` pins), Docker (for `make test-db`) and golangci-lint v2.

## Workflow

```bash
make build
make test
make test-db
make lint
```

Use [Conventional Commits](https://www.conventionalcommits.org/) for PR titles: pull requests are squash-merged
and the PR title becomes the commit on `main`, which release-please reads. Read [AGENTS.md](AGENTS.md) for the
invariants every change must keep, and [docs/DESIGN.md](docs/DESIGN.md) for the plan. Contributions are licensed
under the Elastic License 2.0 in [LICENSE](LICENSE). Before your first pull request is merged, sign the
[Contributor License Agreement](CLA.md): the CLA bot asks on the pull request, and you sign by replying
`I have read the CLA Document and I hereby sign the CLA`.
