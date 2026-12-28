# 36. The controller serves the policy over HTTPS

Date: 2026-12-28 · Status: accepted

## Context

On Kubernetes, gateways and the approvals site fetch the policy from the controller
every few seconds ([ADR 0012](0012-kubernetes-controller.md)). That was plain HTTP.
Someone who could change traffic in the cluster, from a compromised node or by
spoofing DNS, could give a gateway a policy of their own: one that allows every call,
or makes them an approver.

## Decision

- **HTTPS, with a certificate the controller makes for itself.** Gateways and the
  approvals site trust that certificate and no other. It's part of their ordinary OPA
  configuration (`tls.ca_cert`), and nothing else needs installing.
- **The key is in one Secret,** `writ-controller-tls` in `writ-system`. Without it, each
  start would make a new certificate and restart every gateway. The controller may read
  and update that Secret only. The manifest ships it empty, because RBAC can't limit
  `create` to a name.
- **The certificate reaches gateways in the ConfigMap the controller already writes for
  them,** and the approvals site in `writ-controller-ca`.
- **It lasts 10 years.** The controller replaces it when it starts with less than a year
  left. It can't sign other certificates.
- **An `http://` `-bundle-url` is an error.** Otherwise an upgrade of only the image
  would leave the policy unprotected without saying so.

Signing the bundle, which OPA supports too, needs a key just the same, but an old and
looser policy would still have a valid signature. Mounting the policy as a ConfigMap
needs no key, but the kubelet can take a minute or more to update one, which is too
slow for blocking an agent.

## Consequences

- The controller is no longer without access to Secrets. It has access to its own.
- Whoever can read that Secret can pose as the controller, if they can also redirect
  traffic. Replacing it is described in
  [Running a gateway](../operations.md#kubernetes).
- Someone who can edit a gateway's ConfigMap or Deployment can still point it at
  another policy. The controller puts them back, but only after the change.
- The controller doesn't ask who's connecting, so any pod can read the policy,
  including approvers' email addresses.
