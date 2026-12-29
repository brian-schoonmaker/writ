# Which tools an agent is shown when it lists them: all but those that policy
# would deny whatever it asked of them. It keeps agents from trying what can't
# work. It isn't what stops them: every call is decided by authz.rego.
#
# The gateway asks for data.writ.tools.decision, with the input of a call (see
# authz.rego) except that "tools" lists the tools in place of "tool", and there
# are no "args" or "resources" yet. It expects {"hidden": {tool: [reason]}} and
# shows every other tool.
#
# A tool that some calls may use, such as those in one environment, or that needs
# approval, is shown. If you add
# rules to authz.rego that deny a call for an argument it lacks, exempt those
# tools here, or they'd be hidden from everyone.
package writ.tools

import data.writ.authz

hidden[tool.name] := verdict.reasons if {
	some tool in input.tools
	call := object.union(object.remove(input, ["tools"]), {"tool": tool, "args": {}, "resources": []})
	verdict := authz.decision with input as call with authz.targets_in_scope as true
	not verdict.allow
	not verdict.require_approval
}

decision := {"hidden": hidden}
