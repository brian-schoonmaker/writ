# Writ's default authorization policy.
#
# The gateway asks for data.writ.authz.decision on every tool call, with input:
#
#   {"upstream": "render", "client": "claude-code/2.1", "session": "…",
#    "tool": {"name": "trigger_deploy", "class": "destructive"},
#    "args": {"serviceId": "srv-…"},
#    "resources": [{"type": "service", "id": "srv-…", "name": "api",
#                   "environmentId": "evm-…", "resolved": true}],
#    "agent": {"id": "deploy-bot", "on_behalf_of": "alice", "task": "…",
#              "token_id": "tok_…", "scopes": ["render:write"]}}
#
# "agent" is absent for a call without a Writ token.
#
# Resources are looked up by the gateway (e.g. a Render service's
# environment); this policy decides what those facts mean.
#
# and expects {"allow": bool, "require_approval": bool, "reasons": [string],
# "approval_timeout_seconds": number}. Anything else is a denial. When
# require_approval is true, the call waits for a human to approve or deny it.
#
# Settings live in data.json next to this file (data.writ.*).
package writ.authz

# Classes a tool can have. Anything else (including "unknown" and a missing
# class) is denied: Writ doesn't allow what it can't classify.
known_classes := {"read", "write", "destructive"}

# Settings for the called upstream (data.json), or {} if it has none.
upstream := object.get(data.writ.upstreams, input.upstream, {})

# Whether the settings name the called upstream. One they don't may be a typo,
# and then the protections meant for it would silently not apply. The gateway
# also asks for this when it starts, to say so in its log.
default listed := false

listed if {
	some name, _ in data.writ.upstreams
	name == input.upstream
}

deny contains msg if {
	not listed
	msg := sprintf("the policy settings don't list upstream %q; an operator needs to add it", [object.get(input, "upstream", "")])
}

# The upstream's mode: "readwrite" (default) or "readonly".
mode := object.get(upstream, "mode", data.writ.default_mode)

# Environment names that destructive tools may not touch, e.g. "production".
protected := {e | some e in object.get(upstream, "protected_environments", [])}

# A resource's environment name: data.json maps opaque IDs to names; an
# unmapped ID is used as-is, and a resource outside any environment is "".
environment(r) := object.get(object.get(upstream, "environments", {}), object.get(r, "environmentId", ""), object.get(r, "environmentId", ""))

# Fail closed on settings the rules below can't read. A rule that runs into an
# undefined value doesn't fire, so a typo here would otherwise lift a
# protection instead of reporting an error. For the same reason, messages use
# object.get for anything that may be missing.
settings_ok if {
	is_object(upstream)
	is_string(mode)
	is_object(object.get(upstream, "environments", {}))
	is_array(object.get(upstream, "protected_environments", []))
	is_array(approval_classes)
	every c in approval_classes { c in known_classes }
}

deny contains "the policy settings for this upstream are missing or malformed" if not settings_ok

# True only when the input names a known class. Written as a separate rule so
# a missing class (undefined) can't slip past the negation below.
classified if input.tool.class in known_classes

deny contains msg if {
	not classified
	msg := sprintf("%v is unclassified; Writ denies tools it can't classify", [object.get(input, ["tool", "name"], "<unnamed tool>")])
}

deny contains msg if {
	mode == "readonly"
	input.tool.class in {"write", "destructive"}
	msg := sprintf("upstream %q is read-only; %s is a %s tool", [input.upstream, input.tool.name, input.tool.class])
}

# What happens to destructive calls in a protected environment: "deny"
# (default) or "approve" (a human must approve each one).
protected_action := object.get(upstream, "protected_action", "deny")

# Protected environments: like Render's own protected environments, which
# stop destructive changes by developers, applied to agents.
protected_hits contains msg if {
	input.tool.class == "destructive"
	some r in input.resources
	r.resolved
	environment(r) in protected
	msg := sprintf("%s %s (%s) is in protected environment %q; %s is destructive", [r.type, r.id, object.get(r, "name", "unnamed"), environment(r), input.tool.name])
}

deny contains msg if {
	protected_action != "approve"
	some msg in protected_hits
}

approve contains msg if {
	protected_action == "approve"
	some msg in protected_hits
}

# Classes of tool a person must approve on this upstream, whatever the call
# touches, e.g. ["destructive"]. Unlike protected environments, this needs no
# target lookup, so it works for any MCP server.
approval_classes := object.get(upstream, "approval_classes", [])

approve contains msg if {
	input.tool.class in approval_classes
	msg := sprintf("%s is a %s tool; %q needs a person to approve those", [input.tool.name, input.tool.class, input.upstream])
}

# The two-person rule (approvals.rego) compares the approver with the person the
# agent acts for. With no such person nobody could approve, so the call is
# denied at once instead of waiting.
acts_for_someone if {
	is_string(input.agent.on_behalf_of)
	input.agent.on_behalf_of != ""
}

deny contains msg if {
	count(approve) > 0
	not acts_for_someone
	msg := sprintf("a person must approve this (%s), and the caller's token doesn't say whom the agent acts for, which the two-person rule needs", [concat("; ", sort(approve))])
}

# Fail closed: if the gateway couldn't look a target up, don't change it.
deny contains msg if {
	input.tool.class in {"write", "destructive"}
	some r in input.resources
	not r.resolved
	msg := sprintf("could not determine the environment of %s %s (%s); %s is not allowed on an unknown target", [r.type, r.id, object.get(r, "error", "lookup failed"), input.tool.name])
}

# Identity. Calls without a Writ token are allowed only if allow_anonymous is
# true, which data.json leaves off.
# True only for a verified agent. A missing or null "agent" is anonymous
# (null is a defined value in Rego, so "not input.agent" wouldn't catch it).
authenticated if is_object(input.agent)

# Only an explicit true allows anonymous calls; a missing or malformed
# setting denies them.
anonymous_allowed if data.writ.allow_anonymous == true

deny contains "this gateway requires a Writ agent token; anonymous calls are not allowed" if {
	not authenticated
	not anonymous_allowed
}

# A token's scopes say what its agent may use on each upstream:
#
#   render:read               every read tool; ":write" includes it, and
#                             ":destructive" (or ":*") includes both
#   render/list_logs          that tool only
#   ...@staging               either of those, but only on targets in staging
#   *                         everything, on every upstream
#
# Scopes only say what a token may do at most. Every other rule still applies.
agent_scopes := [s | some s in input.agent.scopes]

# The scopes as refusals show them. Like every part of a message, it can't fail.
granted := concat(" ", [sprintf("%v", [s]) | some s in agent_scopes])

tool_name := object.get(input, ["tool", "name"], "<unnamed tool>")

levels := {"read": 1, "write": 2, "destructive": 3, "*": 3}

# Whether a scope, without its "@environment", covers the called tool.
covers_tool("*")

covers_tool(what) if {
	[u, class] := split(what, ":")
	u == input.upstream
	levels[class] >= levels[input.tool.class]
}

covers_tool(what) if what == sprintf("%s/%s", [input.upstream, input.tool.name])

# The token covers the tool, whatever it's used on.
default anywhere := false

anywhere if {
	some s in agent_scopes
	not contains(s, "@")
	covers_tool(s)
}

# The environments the token covers the tool in, named as in
# protected_environments.
only_in contains env if {
	some s in agent_scopes
	[what, env] := split(s, "@")
	env != ""
	covers_tool(what)
}

within_reach(r) if {
	r.resolved == true
	environment(r) in only_in
}

# Whether the token covers everything the call touches. A call with no known
# target could touch anything. tools.rego skips this: a list has no targets.
default targets_in_scope := false

targets_in_scope if anywhere

targets_in_scope if {
	count(input.resources) > 0
	every r in input.resources { within_reach(r) }
}

# How a refusal names what the token lacks.
default names_tools := false

names_tools if {
	some s in agent_scopes
	startswith(s, sprintf("%s/", [input.upstream]))
}

lacking := sprintf("the tool %s", [tool_name]) if {
	names_tools
} else := sprintf("%s tools", [input.tool.class])

deny contains msg if {
	authenticated
	classified
	not anywhere
	count(only_in) == 0
	msg := sprintf("agent %q's token doesn't allow %s on %q (it grants: %s)", [object.get(input.agent, "id", "unnamed"), lacking, input.upstream, granted])
}

out_of_reach contains sprintf("%v %v", [object.get(r, "type", "target"), object.get(r, "id", "(unnamed)")]) if {
	some r in input.resources
	not within_reach(r)
}

outside := concat(", ", sort(out_of_reach)) if {
	count(out_of_reach) > 0
} else := "a call that names no target Writ knows the environment of"

deny contains msg if {
	authenticated
	classified
	count(only_in) > 0
	not targets_in_scope
	msg := sprintf("agent %q's token doesn't allow %s on %s: it's only for %s (it grants: %s)", [object.get(input.agent, "id", "unnamed"), tool_name, outside, concat(", ", sort(only_in)), granted])
}

deny contains msg if {
	not mode in {"readwrite", "readonly"}
	msg := sprintf("upstream %q has unknown mode %q", [input.upstream, mode])
}

# How long a call may wait for approval before it is denied.
approval_timeout_seconds := object.get(upstream, "approval_timeout_seconds", 120)

# A denial wins over a pending approval: approvers are only asked about calls
# that are otherwise allowed.
decision := {"allow": false, "require_approval": false, "reasons": sort(deny)} if {
	count(deny) > 0
} else := {
	"allow": false,
	"require_approval": true,
	"reasons": sort(approve),
	"approval_timeout_seconds": approval_timeout_seconds,
} if {
	count(approve) > 0
} else := {"allow": true, "require_approval": false, "reasons": []}
