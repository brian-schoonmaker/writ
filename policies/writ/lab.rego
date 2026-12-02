# Who may use the scenario lab when it's deployed with sign-in (writ lab
# -oidc-issuer …). On a developer's machine the lab serves loopback only and
# asks nobody; this decides for everyone else.
#
#   {"user": {"email": "bob@example.com", "name": "Bob"}, "action": "run"}
#
# Actions: view (see setups, scenarios, runs, traces), edit (save or delete
# setups and scenarios), run (start runs), decide (approve or deny a call a
# human step is waiting on, as yourself).
#
# data.writ.lab_access.viewers and .operators list emails or @domains.
# Viewers may view; operators may do everything. With neither listed,
# nobody may use the lab.
package writ.lab

user_email := lower(object.get(input, ["user", "email"], ""))

user_domain := concat("", ["@", split(user_email, "@")[1]]) if contains(user_email, "@")

# The lists live outside this package's path (data.writ.lab is this
# package), and are referred to by exact path, so they can't recurse into
# these rules. Missing lists are empty.
operators := {lower(e) | some e in data.writ.lab_access.operators}

viewers := {lower(e) | some e in data.writ.lab_access.viewers}

operator if user_email in operators

operator if user_domain in operators

viewer if user_email in viewers

viewer if user_domain in viewers

viewer if operator

actions := {"view", "edit", "run", "decide"}

default allowed := false

allowed if {
	input.action == "view"
	viewer
}

allowed if {
	input.action in actions
	input.action != "view"
	operator
}

reasons contains "sign in with an email address" if not contains(user_email, "@")

reasons contains sprintf("unknown action %q", [input.action]) if not input.action in actions

reasons contains sprintf("%s isn't a lab viewer or operator", [user_email]) if {
	contains(user_email, "@")
	not viewer
}

reasons contains sprintf("%s may view the lab but not %s (operators only)", [user_email, input.action]) if {
	viewer
	not operator
	input.action in actions
	input.action != "view"
}

decision := {"allow": true, "reasons": []} if allowed

else := {"allow": false, "reasons": sort(reasons)}
