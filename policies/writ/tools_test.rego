package writ.tools_test

import data.writ.tools

offered := [
	{"name": "look", "class": "read"},
	{"name": "add", "class": "write"},
	{"name": "wipe", "class": "destructive"},
	{"name": "odd", "class": "unknown"},
]

list(scopes) := {
	"upstream": "render", "client": "test/1", "session": "s1", "tools": offered,
	"agent": {"id": "bot", "on_behalf_of": "alice", "token_id": "tok_1", "scopes": scopes},
}

hidden(request, settings) := object.keys(result) if {
	result := tools.decision.hidden with input as request with data.writ.upstreams as {"render": settings}
}

test_hides_what_the_token_does_not_grant if {
	hidden(list(["render:read"]), {}) == {"add", "wipe", "odd"}
	hidden(list(["render:write"]), {}) == {"wipe", "odd"}
	hidden(list(["*"]), {}) == {"odd"}
	hidden(list(["other:*"]), {}) == {"look", "add", "wipe", "odd"}
}

test_shows_only_the_tools_a_token_names if {
	hidden(list(["render/look", "render/wipe"]), {}) == {"add", "odd"}
	hidden(list(["render/odd"]), {}) == {"look", "add", "wipe", "odd"}
}

# Whether a call is in the environment depends on its target.
test_shows_what_a_token_allows_in_some_environment if {
	hidden(list(["render/look@staging"]), {}) == {"add", "wipe", "odd"}
	hidden(list(["render:write@staging"]), {}) == {"wipe", "odd"}
}

test_says_why if {
	result := tools.decision.hidden with input as list(["render:read"])
	some reason in result.add
	contains(reason, "(it grants: render:read)")
}

test_hides_changes_on_a_readonly_upstream if {
	hidden(list(["*"]), {"mode": "readonly"}) == {"add", "wipe", "odd"}
}

# It depends on the target, which a list doesn't have.
test_shows_what_only_some_calls_may_do if {
	hidden(list(["*"]), {"protected_environments": ["production"]}) == {"odd"}
}

test_shows_what_needs_approval if {
	hidden(list(["*"]), {"approval_classes": ["destructive"]}) == {"odd"}
}

# Nobody could approve it (the two-person rule).
test_hides_what_needs_approval_from_an_agent_acting_for_nobody if {
	nobody := json.patch(list(["*"]), [{"op": "remove", "path": "/agent/on_behalf_of"}])
	hidden(nobody, {"approval_classes": ["destructive"]}) == {"wipe", "odd"}
}

test_hides_everything_without_a_token if {
	anonymous := object.remove(list([]), ["agent"])
	hidden(anonymous, {}) == {"look", "add", "wipe", "odd"} with data.writ.allow_anonymous as false
	hidden(anonymous, {}) == {"odd"} with data.writ.allow_anonymous as true
}
