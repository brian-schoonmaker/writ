# Slice N: Title

**Status:** planned | in progress | done · **Cost:** offline | free account | paid, optional · **Script:** [`scripts/validate/slice-NN.sh`](../../scripts/validate/slice-NN.sh)

## Goal

One paragraph: what a user can do after this slice that they couldn't before.

## What shipped

| Piece | Where | Why it matters |
|---|---|---|

## Validate automatically

```sh
cd ~/repos/writ
make validate SLICE=N
```

Expected: `All <n> checks passed.`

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
