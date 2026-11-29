# Writ's default authorization policy.
#
# The gateway asks for data.writ.authz.decision on every tool call, with input:
#
#   {"upstream": "render", "client": "claude-code/2.1", "session": "…",
#    "tool": {"name": "trigger_deploy", "class": "destructive"},
#    "args": {"serviceId": "srv-…"},
#    "resources": [{"type": "service", "id": "srv-…", "name": "api",
#                   "environmentId": "evm-…", "resolved": true}]}
#
# Resources are looked up by the gateway (e.g. a Render service's
# environment); this policy decides what those facts mean.
#
# and expects {"allow": bool, "reasons": [string]}. Anything else is a denial.
#
# Settings live in data.json next to this file (data.writ.*).
package writ.authz

# Classes a tool can have. Anything else (including "unknown" and a missing
# class) is denied: Writ doesn't allow what it can't classify.
known_classes := {"read", "write", "destructive"}

# Settings for the called upstream (data.json), or {} if it has none.
upstream := object.get(data.writ.upstreams, input.upstream, {})

# The upstream's mode: "readwrite" (default) or "readonly".
mode := object.get(upstream, "mode", data.writ.default_mode)

# Environment names that destructive tools may not touch, e.g. "production".
protected := {e | some e in object.get(upstream, "protected_environments", [])}

# A resource's environment name: data.json maps opaque IDs to names; an
# unmapped ID is used as-is, and a resource outside any environment is "".
environment(r) := object.get(object.get(upstream, "environments", {}), object.get(r, "environmentId", ""), object.get(r, "environmentId", ""))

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

# Protected environments: like Render's own protected environments, which
# stop destructive changes by developers, applied to agents.
deny contains msg if {
	input.tool.class == "destructive"
	some r in input.resources
	r.resolved
	environment(r) in protected
	msg := sprintf("%s %s (%s) is in protected environment %q; %s is destructive", [r.type, r.id, r.name, environment(r), input.tool.name])
}

# Fail closed: if the gateway couldn't look a target up, don't change it.
deny contains msg if {
	input.tool.class in {"write", "destructive"}
	some r in input.resources
	not r.resolved
	msg := sprintf("could not determine the environment of %s %s (%s); %s is not allowed on an unknown target", [r.type, r.id, object.get(r, "error", "lookup failed"), input.tool.name])
}

deny contains msg if {
	not mode in {"readwrite", "readonly"}
	msg := sprintf("upstream %q has unknown mode %q", [input.upstream, mode])
}

decision := {
	"allow": count(deny) == 0,
	"reasons": sort(deny),
}
