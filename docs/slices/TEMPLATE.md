# Slice N: Title

**Status:** planned | in progress | done · **Cost:** offline | free account | paid, optional

## Goal

One paragraph: what a user can do after this slice that they couldn't before.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|

## Automated tests

Which packages, scenarios, or suites cover it, and the make target that runs
them. Where each kind of test goes: [CONTRIBUTING.md](../../CONTRIBUTING.md#tests).

## Validate by hand

Rules for this section:

- One `###` heading per step, then one fenced block, then an `Expected:` line.
- Never put commands inside list items; indentation breaks copy-paste.
- One command per line; no `\` continuations.
- Any HTTP call gets a raw curl command (see [curl.md](../curl.md)).
- Include at least one negative case that must fail, and say how it fails.
- Start servers with `make start`; end with `make stop`.

### 1. Step title

```sh
command
```

Expected: exact output, or the part of it that matters.

## Troubleshooting

- **Symptom:** cause and fix.
