# Who may approve a call that policy sent for approval.
#
# The approvals page asks for data.writ.approvals.decision when a signed-in
# approver tries to approve or deny, with input:
#
#   {"approver": {"email": "bob@example.com", "name": "bob",
#                 "issuer": "https://accounts.example.com"},
#    "request":  {"id": "…", "upstream": "render", "tool": "trigger_deploy",
#                 "class": "destructive", "agent": "deploy-bot",
#                 "on_behalf_of": "alice", "resources": […], "reasons": […]}}
#
# The email comes from a verified OIDC ID token (email_verified). The policy
# returns {"allow": bool, "reasons": [string]}; anything else is a denial.
#
# data.writ.approvers maps an upstream name (or "*" for every upstream) to
# entries that are either an email ("bob@example.com") or a domain
# ("@example.com"). With no entry, nobody can approve through the page.
package writ.approvals

approver_email := lower(input.approver.email)

approver_domain := concat("", ["@", split(approver_email, "@")[1]])

approver_local := split(approver_email, "@")[0]

entries contains lower(e) if {
	some key in {input.request.upstream, "*"}
	some e in data.writ.approvers[key]
}

listed if approver_email in entries

listed if approver_domain in entries

deny contains msg if {
	not listed
	msg := sprintf("%s is not an approver for %q", [input.approver.email, input.request.upstream])
}

# Two-person rule: the person an agent acts for can't approve its calls.
# on_behalf_of may be an email or a bare user name.
self_approval if lower(input.request.on_behalf_of) == approver_email

self_approval if lower(input.request.on_behalf_of) == approver_local

deny contains msg if {
	self_approval
	msg := sprintf("%s can't approve a call the agent made on their behalf (two-person rule)", [input.approver.email])
}

# Without that person, nobody can tell whether the approver is a second one.
# authz.rego denies such calls before they get here.
acts_for_someone if {
	is_string(input.request.on_behalf_of)
	input.request.on_behalf_of != ""
}

deny contains "the request doesn't say whom the agent acts for (two-person rule)" if not acts_for_someone

# Approvers must have a verified email address.
deny contains "the approver has no email address" if {
	not contains(object.get(input, ["approver", "email"], ""), "@")
}

decision := {"allow": count(deny) == 0, "reasons": sort(deny)}
