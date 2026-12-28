# Contributing to Writ

Thanks for your interest. Bug reports, ideas, and pull requests are welcome.
Report security problems privately instead, as [SECURITY.md](SECURITY.md)
describes.

- **Open an issue first** for anything bigger than a small fix, so nobody spends a
  weekend on something that doesn't fit. Writ is a small project, and a reply can
  take a while.
- **Add a test** that fails without your change.
- **Record a decision** in [docs/adr/](docs/adr/) if a later reader would ask why.
- **Contributions are under [Apache-2.0](LICENSE)**, like the rest of Writ (section
  5 of the license). There is no agreement to sign, and you keep your copyright.
  Only send what you have the right to.

## Working on the code

Start with
[the architecture](docs/architecture.md). Run `make test` and `make lint` before
pushing, and `make vuln` too if you changed dependencies. `make ci` runs
everything. `make lint` checks the console too, so run `npm ci` in `web/lab`
once first (Node 22.22.2 or newer).

The linters look for mistakes, not style: a promise nobody waits for, a React
effect that misses what it depends on, a database read whose error is dropped.
If one is wrong about a line, turn it off for that line and say why.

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

Every pull request, and every push to `main`, runs all of these checks
([checks.yml](.github/workflows/checks.yml) and
[vuln.yml](.github/workflows/vuln.yml), which also runs every day). `make ci` runs the same ones on your
machine, one after another. It needs Docker, kind, and Node 22.

Dependabot opens pull requests with updates once a week
([dependabot.yml](.github/dependabot.yml)).

On a pull request from outside the project, a maintainer starts the checks.

## Making a release

1. In a pull request, add the version and what changed to
   [CHANGELOG.md](CHANGELOG.md), and update the version in
   [Installing](docs/operations.md#installing) and
   [Kubernetes](docs/operations.md#kubernetes). To see what would be released,
   run `make dist VERSION=0.2.0` and look in `dist/`.
2. When it is merged and the checks on `main` have passed, tag that commit:
   `git tag v0.2.0 && git push origin v0.2.0`.
3. [release.yml](.github/workflows/release.yml) pushes the image and drafts the
   release on GitHub. Read the draft, then publish it.

Released versions don't change. To fix one, release the next.
