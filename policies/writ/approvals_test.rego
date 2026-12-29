package writ.approvals_test

import data.writ.approvals

approvers := {"render": ["bob@example.com", "@ops.example.com"], "*": ["root@example.com"]}

req(obo) := {"id": "a1", "upstream": "render", "tool": "trigger_deploy", "class": "destructive", "agent": "deploy-bot", "on_behalf_of": obo}

decide(email, obo) := d if {
	d := approvals.decision with input as {"approver": {"email": email}, "request": req(obo)}
		with data.writ.approvers as approvers
}

test_listed_email_can_approve if decide("bob@example.com", "alice").allow

test_email_match_is_case_insensitive if decide("Bob@Example.com", "alice").allow

test_domain_entry if decide("carol@ops.example.com", "alice").allow

test_wildcard_upstream_entry if decide("root@example.com", "alice").allow

test_unlisted_is_denied if {
	d := decide("mallory@example.net", "alice")
	not d.allow
	d.reasons == ["mallory@example.net is not an approver for \"render\""]
}

test_subdomain_is_not_domain_match if not decide("eve@evil.ops.example.com", "alice").allow

test_two_person_rule_by_name if {
	d := decide("bob@example.com", "bob")
	not d.allow
	contains(d.reasons[0], "two-person rule")
}

test_two_person_rule_by_email if not decide("bob@example.com", "BOB@example.com").allow

test_nobody_approves_when_no_person_is_named if {
	d := decide("bob@example.com", "")
	not d.allow
	d.reasons == ["the request doesn't say whom the agent acts for (two-person rule)"]

	every missing in [object.remove(req(""), ["on_behalf_of"]), req(null)] {
		not approvals.decision.allow with input as {"approver": {"email": "bob@example.com"}, "request": missing}
			with data.writ.approvers as approvers
	}
}

test_other_upstream_needs_its_own_entry if {
	d := approvals.decision with input as {"approver": {"email": "bob@example.com"}, "request": object.union(req("alice"), {"upstream": "files"})}
		with data.writ.approvers as approvers
	not d.allow
}

test_no_approvers_configured_denies_everyone if {
	d := approvals.decision with input as {"approver": {"email": "bob@example.com"}, "request": req("alice")}
		with data.writ.approvers as {}
	not d.allow
}

test_missing_email_denied if {
	d := approvals.decision with input as {"approver": {}, "request": req("alice")}
		with data.writ.approvers as approvers
	not d.allow
}
