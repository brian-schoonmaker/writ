# Writ's default authorization policy.
#
# The gateway asks for data.writ.authz.decision on every tool call, with input:
#
#   {"upstream": "render", "client": "claude-code/2.1", "session": "…",
#    "tool": {"name": "trigger_deploy", "class": "destructive"},
#    "args": {"serviceId": "srv-…"}}
#
# and expects {"allow": bool, "reasons": [string]}. Anything else is a denial.
#
# Settings live in data.json next to this file (data.writ.*).
package writ.authz

# Classes a tool can have. Anything else (including "unknown" and a missing
# class) is denied: Writ doesn't allow what it can't classify.
known_classes := {"read", "write", "destructive"}

# The upstream's mode: "readwrite" (default) or "readonly".
mode := object.get(data.writ.upstreams, [input.upstream, "mode"], data.writ.default_mode)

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

deny contains msg if {
	not mode in {"readwrite", "readonly"}
	msg := sprintf("upstream %q has unknown mode %q", [input.upstream, mode])
}

decision := {
	"allow": count(deny) == 0,
	"reasons": sort(deny),
}
