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

render_envs := {"render": {
	"mode": "readwrite",
	"environments": {"evm-stg": "staging", "evm-prd": "production"},
	"protected_environments": ["production"],
}}

service(id, env) := {"type": "service", "id": id, "name": id, "environmentId": env, "resolved": true}

on(tool, class, resources) := object.union(call("render", tool, class), {"resources": resources})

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

test_destructive_in_protected_environment_denied if {
	d := authz.decision with input as on("trigger_deploy", "destructive", [service("srv-prd", "evm-prd")])
		with data.writ.upstreams as render_envs
	not d.allow
	d.reasons == [`service srv-prd (srv-prd) is in protected environment "production"; trigger_deploy is destructive`]
}

test_destructive_in_unprotected_environment_allowed if {
	authz.decision.allow with input as on("trigger_deploy", "destructive", [service("srv-stg", "evm-stg")])
		with data.writ.upstreams as render_envs
}

test_reads_in_protected_environment_allowed if {
	authz.decision.allow with input as on("list_deploys", "read", [service("srv-prd", "evm-prd")])
		with data.writ.upstreams as render_envs
}

test_writes_in_protected_environment_allowed if {
	# Only destructive tools are blocked, like Render's protected environments.
	authz.decision.allow with input as on("update_cron_job", "write", [service("srv-prd", "evm-prd")])
		with data.writ.upstreams as render_envs
}

test_service_outside_any_environment_allowed if {
	authz.decision.allow with input as on("trigger_deploy", "destructive", [service("srv-x", "")])
		with data.writ.upstreams as render_envs
}

test_unmapped_environment_id_matches_by_id if {
	envs := {"render": {"protected_environments": ["evm-raw"]}}
	not authz.decision.allow with input as on("trigger_deploy", "destructive", [service("srv-x", "evm-raw")])
		with data.writ.upstreams as envs
}

test_unresolved_target_denied_for_changes if {
	r := {"type": "service", "id": "srv-gone", "resolved": false, "error": "not found"}
	d := authz.decision with input as on("trigger_deploy", "destructive", [r])
		with data.writ.upstreams as render_envs
	not d.allow
	d.reasons == ["could not determine the environment of service srv-gone (not found); trigger_deploy is not allowed on an unknown target"]
}

test_unresolved_target_allowed_for_reads if {
	r := {"type": "service", "id": "srv-gone", "resolved": false, "error": "not found"}
	authz.decision.allow with input as on("get_service", "read", [r])
		with data.writ.upstreams as render_envs
}

test_no_protected_environments_configured if {
	authz.decision.allow with input as on("trigger_deploy", "destructive", [service("srv-prd", "evm-prd")])
		with data.writ.upstreams as {"render": {"mode": "readwrite"}}
}

render_approve := {"render": {
	"mode": "readwrite",
	"environments": {"evm-stg": "staging", "evm-prd": "production"},
	"protected_environments": ["production"],
	"protected_action": "approve",
	"approval_timeout_seconds": 30,
}}

test_protected_action_approve_requires_approval if {
	d := authz.decision with input as on("trigger_deploy", "destructive", [service("srv-prd", "evm-prd")])
		with data.writ.upstreams as render_approve
	not d.allow
	d.require_approval
	d.approval_timeout_seconds == 30
	d.reasons == [`service srv-prd (srv-prd) is in protected environment "production"; trigger_deploy is destructive`]
}

test_approve_mode_still_allows_staging if {
	d := authz.decision with input as on("trigger_deploy", "destructive", [service("srv-stg", "evm-stg")])
		with data.writ.upstreams as render_approve
	d.allow
	not d.require_approval
}

test_deny_beats_approval if {
	# read-only mode denies outright; nobody is asked to approve
	ro := json.patch(render_approve, [{"op": "replace", "path": "/render/mode", "value": "readonly"}])
	d := authz.decision with input as on("trigger_deploy", "destructive", [service("srv-prd", "evm-prd")])
		with data.writ.upstreams as ro
	not d.allow
	not d.require_approval
	d.reasons == [`upstream "render" is read-only; trigger_deploy is a destructive tool`]
}

test_default_protected_action_is_deny if {
	d := authz.decision with input as on("trigger_deploy", "destructive", [service("srv-prd", "evm-prd")])
		with data.writ.upstreams as render_envs
	not d.allow
	not d.require_approval
}

test_default_approval_timeout if {
	envs := json.patch(render_approve, [{"op": "remove", "path": "/render/approval_timeout_seconds"}])
	d := authz.decision with input as on("trigger_deploy", "destructive", [service("srv-prd", "evm-prd")])
		with data.writ.upstreams as envs
	d.approval_timeout_seconds == 120
}
