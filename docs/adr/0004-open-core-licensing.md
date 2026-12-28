# 4. Open core licensing

Date: 2026-11-28 · Status: superseded by [ADR 0032](0032-open-source.md)

> There is no commercial edition and no CLA. All of Writ is open source, and
> contributions are welcome under the same license.

## Context

Writ is both a portfolio project and a candidate commercial product. Security
tooling earns adoption through inspectable source, and open-source
auth/security work is directly valuable to the author's career. A future
commercial edition still needs something that is not freely available.

Options considered: Apache-2.0 alone, open core, AGPL-3.0 with a commercial
license, FSL, BSL 1.1, and Elastic License 2.0.

## Decision

Open core.

- **This repository is Apache-2.0** and contains the complete self-hosted
  gateway: proxy, adapters (generic, Render, others), policy engine,
  approvals, audit log, agent identity, Kubernetes controllers, a local
  least-privilege report, and a single-tenant dashboard.
- **Commercial features live in a separate private repository** and are
  licensed separately. Candidates: a hosted multi-tenant control plane,
  SSO/SCIM for the dashboard, continuous org-wide least-privilege analysis
  (including Render audit-log import), compliance reporting (SOC 2 / ISO 27001
  evidence), and long-term audit retention.
- Contributors sign a CLA so the maintainer can keep
  offering commercial licenses.

## Rules for the boundary

1. The open-source gateway must be fully useful on its own. Never cripple it
   to sell the commercial edition.
2. Security fixes always go into the open-source repository.
3. Commercial code depends on the open-source code, never the reverse. The
   open-source repository must not import anything from the commercial one.
4. Features that serve one team on one cluster belong in open source; features
   that serve an organization across many teams belong in the commercial
   edition.

## Consequences

- Everything planned so far ships in this repository, with the
  least-privilege report limited to one gateway and the dashboard to one
  tenant.
- Competitors may host the open-source gateway. The commercial edition has to
  win on the organization-level features above.
