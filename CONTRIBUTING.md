# Contributing to Writ

Thanks for your interest. Writ is in early development and is not yet
accepting outside contributions. This file describes how it will work.

## Licensing

Writ is **open core**:

- Everything in this repository is licensed under [Apache-2.0](LICENSE).
- Commercial features are developed separately and are not in this
  repository. See [ADR 0004](docs/adr/0004-open-core-licensing.md) for what
  belongs where.

To keep that model possible, every contributor must agree to the
[Contributor License Agreement](CLA.md) before a pull request can be merged.

## Security problems

Report them privately, as [SECURITY.md](SECURITY.md) describes, not in an
issue or pull request.

## Workflow

1. Open an issue first for anything larger than a small fix.
2. Keep pull requests to one vertical slice or one fix.
3. Run `make test` and `make lint` before pushing (`make vuln` too, if you
   changed dependencies). `make ci` runs everything, including the suites
   below; see [GitHub Actions](#github-actions).
4. Include, in the PR description, the steps a reviewer can run to see the
   change working (see the slice checklists in [docs/ROADMAP.md](docs/ROADMAP.md)).

## Tests

Put a test in the first place on this list that can catch the bug:

| Where | What it covers | Run it |
|---|---|---|
| `*_test.go` beside the code, `policies/writ/*_test.rego` | What one package decides, with every edge case | `make test` |
| `scenarios/*.yaml` | A guarantee, end to end: agent, policy, approval, audit. Readable without knowing Go, and runs in the lab too | `make test` |
| `cmd/writ/*_test.go` | The `writ` program: flags, files, startup and shutdown, policy reloads. Runs the real binary against simulators in the test process | `make test` |
| `web/lab` | The lab console: Vitest for components, Playwright in a browser | `make test-web` |
| `test/compose` | The images, `docker-compose.yml`, a real third-party server, sign-in and approvals, Jaeger | `make test-compose` |
| `test/kind` | What needs a real API server, kubelet, and pods | `make test-kind` |

The last two have a build tag, so plain `go test ./...` needs no Docker.

## GitHub Actions

Actions is switched off for now, to save its cost while the repository is
private. Until it's back on, run `make ci` before merging and say so in the
pull request. It runs the same checks, one after another, and needs Docker,
kind, and Node 22.

```sh
make ci-on     # let the workflow in .github/workflows/ci.yml run again
make ci-off    # stop it
```

Both need the `gh` CLI and write access to the repository. The switch is a
setting on GitHub, so there's no file to change.
