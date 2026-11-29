package writ.dashboard_test

import data.writ.dashboard

view(email) := d if {
	d := dashboard.decision with input as {"approver": {"email": email}, "request": {"upstream": "render"}}
		with data.writ.approvers as {"render": ["bob@example.com", "@ops.example.com"]}
}

test_listed_approver_can_view if view("bob@example.com").allow

test_domain_approver_can_view if view("carol@ops.example.com").allow

test_others_cannot if {
	d := view("mallory@example.net")
	not d.allow
	contains(d.reasons[0], "can't view its dashboard")
}

test_no_approvers_configured_nobody_views if {
	d := dashboard.decision with input as {"approver": {"email": "bob@example.com"}, "request": {"upstream": "render"}}
		with data.writ.approvers as {}
	not d.allow
}
