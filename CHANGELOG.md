# Changelog

What changed for people who run Writ. Versions follow
[semantic versioning](https://semver.org). Until 1.0, a new minor version (0.2)
may change flags and file formats, and says so here; a patch (0.1.1) doesn't.

## 0.1.0

The first release. Writ stands between AI agents and an MCP server, and:

- **gives agents short-lived tokens** that say what they may do, for whom, and
  until when. The server's real credential stays in the gateway.
- **checks every call against policy**, written in Rego with settings in JSON,
  and shows agents only the tools they may use. A changed policy can be tried
  against past calls before it goes live.
- **waits for a person** on risky calls, with sign-in, a page to approve or deny
  on, and a message to a webhook such as Slack's.
- **records everything** in an audit log that shows when it was tampered with,
  and reports which access agents were given but never used.
- **notices when a server changes its tools**, and holds those tools until
  someone accepts them.
- **limits each agent**: how many calls a minute, and how many may wait for
  approval.

It works in front of any MCP server, over HTTP or stdio, and knows more about
Render's. A controller runs gateways on Kubernetes. The lab, `writ lab`, is a web
console to try policies and servers in sandboxes.

Start with [Running a gateway](https://github.com/brian-schoonmaker/writ/blob/v0.1.0/docs/operations.md),
and read the [threat model](https://github.com/brian-schoonmaker/writ/blob/v0.1.0/docs/threat-model.md)
for what Writ doesn't protect against.
