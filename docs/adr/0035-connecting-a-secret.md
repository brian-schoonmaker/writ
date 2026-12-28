# 35. Connecting a Secret needs access to it

Date: 2026-12-28 · Status: accepted

## Context

An `MCPUpstream` names a Secret and a URL, and its gateway sends the Secret to that
URL. So anyone who could write an `MCPUpstream` could get any Secret in the
namespace, by naming it with a server of their own as the URL. Kubernetes RBAC
treats writing a custom resource and reading Secrets as separate permissions, and a
cluster admin who gave a team only the first wouldn't expect it to include the
second.

## Decision

- **The API server checks the author.** A ValidatingAdmissionPolicy asks whether
  whoever writes the `MCPUpstream` may `get` the Secret it names. The controller
  doesn't check: by the time it sees the object it can't tell who wrote it, and it
  still can't read Secrets itself.
- **`use` on the Secret is enough too.** It's a verb of Writ's own, for authors who
  shouldn't read Secrets with `kubectl`.
- **It's checked on create, and when the Secret, its key, the URL, or the preset
  changes.** The preset decides the URL if there's none. Other edits, such as the
  number of replicas, need no access to the Secret, and neither does removing it.

## Consequences

- `use` isn't weaker than `get` against someone determined: they choose the URL, so
  they can send the Secret to themselves. It keeps Secrets out of everyday reach. Give
  it only to those you'd trust with the value.
- With GitOps the author is the tool, such as Argo CD, which usually may read
  everything. Who can merge to its repository then decides who can connect a Secret.
- An `MCPUpstream` from before the policy keeps working. Nobody checks who wrote it.
- Someone without access to the Secret can still change who may call its gateway
  (`serviceAccountGrants`). Those calls go through the policy and the audit log, and
  don't show the Secret.
- Someone who can create pods in the namespace can mount its Secrets anyway. That's
  Kubernetes, and the policy doesn't change it.
