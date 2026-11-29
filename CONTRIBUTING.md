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

## Workflow

1. Open an issue first for anything larger than a small fix.
2. Keep pull requests to one vertical slice or one fix.
3. Run `make test` and `make lint` before pushing; CI runs both.
4. Include, in the PR description, the steps a reviewer can run to see the
   change working (see the slice checklists in [docs/ROADMAP.md](docs/ROADMAP.md)).
