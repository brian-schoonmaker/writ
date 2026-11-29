package writ.authz_test

import data.writ.authz

call(upstream, tool, class) := {
	"upstream": upstream,
	"client": "test/1",
	"session": "s1",
	"tool": {"name": tool, "class": class},
	"args": {},
}

# Override only data.writ.upstreams: replacing all of data.writ would also
# replace this test package, which lives under it.
readonly_render := {"render": {"mode": "readonly"}}

chaos_render := {"render": {"mode": "chaos"}}

test_read_allowed if {
	authz.decision.allow with input as call("render", "list_services", "read")
}

test_write_allowed_in_readwrite if {
	authz.decision.allow with input as call("render", "trigger_deploy", "destructive")
}

test_unknown_class_denied if {
	d := authz.decision with input as call("fake", "reset_store", "unknown")
	not d.allow
	d.reasons == ["reset_store is unclassified; Writ denies tools it can't classify"]
}

test_missing_class_denied if {
	not authz.decision.allow with input as {"upstream": "fake", "tool": {"name": "x"}}
}

test_readonly_denies_writes if {
	d := authz.decision with input as call("render", "trigger_deploy", "destructive")
		with data.writ.upstreams as readonly_render
	not d.allow
	d.reasons == [`upstream "render" is read-only; trigger_deploy is a destructive tool`]
}

test_readonly_allows_reads if {
	authz.decision.allow with input as call("render", "list_services", "read")
		with data.writ.upstreams as readonly_render
}

test_readonly_is_per_upstream if {
	authz.decision.allow with input as call("fake", "create_item", "write")
		with data.writ.upstreams as readonly_render
}

test_unconfigured_upstream_uses_default if {
	authz.decision.allow with input as call("other", "create_item", "write")
}

test_unknown_mode_denied if {
	d := authz.decision with input as call("render", "list_services", "read")
		with data.writ.upstreams as chaos_render
	not d.allow
}

test_reasons_accumulate if {
	d := authz.decision with input as call("render", "mystery", "unknown")
		with data.writ.upstreams as chaos_render
	count(d.reasons) == 2
}
