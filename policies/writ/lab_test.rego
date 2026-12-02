package writ.lab_test

import data.writ.lab

people := {"viewers": ["@example.com"], "operators": ["bob@example.com"]}

test_operators_may_do_everything if {
	every a in ["view", "edit", "run", "decide"] {
		lab.decision.allow with input as {"user": {"email": "Bob@Example.com"}, "action": a} with data.writ.lab_access as people
	}
}

test_viewers_may_only_view if {
	lab.decision.allow with input as {"user": {"email": "alice@example.com"}, "action": "view"} with data.writ.lab_access as people
	d := lab.decision with input as {"user": {"email": "alice@example.com"}, "action": "run"} with data.writ.lab_access as people
	not d.allow
	d.reasons == ["alice@example.com may view the lab but not run (operators only)"]
}

test_others_may_not_view if {
	d := lab.decision with input as {"user": {"email": "mallory@example.net"}, "action": "view"} with data.writ.lab_access as people
	not d.allow
	d.reasons == ["mallory@example.net isn't a lab viewer or operator"]
}

test_nobody_without_a_list if {
	d := lab.decision with input as {"user": {"email": "bob@example.com"}, "action": "view"} with data.writ.lab_access as {}
	not d.allow
}

test_no_email_no_access if {
	d := lab.decision with input as {"user": {}, "action": "view"} with data.writ.lab_access as people
	not d.allow
	"sign in with an email address" in d.reasons
}

test_unknown_action if {
	d := lab.decision with input as {"user": {"email": "bob@example.com"}, "action": "delete-everything"} with data.writ.lab_access as people
	not d.allow
}
