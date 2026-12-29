package writ.authz_test

import data.writ.authz

# A call by an agent whose token allows everything, so each test sees only the
# rule it is about.
call(upstream, tool, class) := as_agent(anonymous(upstream, tool, class), ["*"])

anonymous(upstream, tool, class) := {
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
		with data.writ.upstreams as object.union(readonly_render, {"fake": {}})
}

test_upstream_without_a_mode_uses_default if {
	settings := {"other": {}}
	authz.decision.allow with input as call("other", "create_item", "write") with data.writ.upstreams as settings
	not authz.decision.allow with input as call("other", "create_item", "write") with data.writ.upstreams as settings
		with data.writ.default_mode as "readonly"
}

test_unlisted_upstream_denied if {
	d := authz.decision with input as call("render-prod", "list_services", "read")
	not d.allow
	not d.require_approval
	d.reasons == [`the policy settings don't list upstream "render-prod"; an operator needs to add it`]
}

test_no_upstreams_listed_denied if {
	every upstreams in [{}, null, [], "render"] {
		not authz.decision.allow with input as call("render", "list_services", "read") with data.writ.upstreams as upstreams
	}
}

test_listed if {
	authz.listed with input as {"upstream": "render"}
	not authz.listed with input as {"upstream": "render-prod"}
	not authz.listed with input as {}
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

as_agent(base, scopes) := object.union(base, {"agent": {
	"id": "deploy-bot", "on_behalf_of": "alice", "task": "t", "token_id": "tok_1", "scopes": scopes,
}})

test_anonymous_allowed_when_configured if {
	authz.decision.allow with input as anonymous("render", "list_services", "read")
		with data.writ.allow_anonymous as true
}

test_anonymous_denied_when_not_allowed if {
	d := authz.decision with input as anonymous("render", "list_services", "read")
		with data.writ.allow_anonymous as false
	not d.allow
	d.reasons == ["this gateway requires a Writ agent token; anonymous calls are not allowed"]
}

test_agent_allowed_without_anonymous if {
	authz.decision.allow with input as as_agent(anonymous("render", "list_services", "read"), ["render:read"])
		with data.writ.allow_anonymous as false
}

test_read_scope_denies_destructive if {
	d := authz.decision with input as as_agent(call("render", "trigger_deploy", "destructive"), ["render:read"])
	not d.allow
	d.reasons == [`agent "deploy-bot"'s token doesn't allow destructive tools on "render" (it grants: render:read)`]
}

test_write_scope_implies_read if {
	authz.decision.allow with input as as_agent(call("render", "list_services", "read"), ["render:write"])
}

test_write_scope_denies_destructive if {
	not authz.decision.allow with input as as_agent(call("render", "trigger_deploy", "destructive"), ["render:write"])
}

test_destructive_scope_allows_deploy if {
	authz.decision.allow with input as as_agent(call("render", "trigger_deploy", "destructive"), ["render:destructive"])
}

test_scopes_are_per_upstream if {
	not authz.decision.allow with input as as_agent(call("fake", "create_item", "write"), ["render:destructive"])
}

test_wildcard_scopes if {
	authz.decision.allow with input as as_agent(call("render", "trigger_deploy", "destructive"), ["render:*"])
	authz.decision.allow with input as as_agent(call("fake", "delete_item", "destructive"), ["*"])
}

test_scope_doesnt_bypass_protected_environments if {
	d := authz.decision with input as as_agent(on("trigger_deploy", "destructive", [service("srv-prd", "evm-prd")]), ["*"])
		with data.writ.upstreams as render_envs
	not d.allow
}

test_null_agent_is_anonymous if {
	inp := object.union(anonymous("render", "list_services", "read"), {"agent": null})
	d := authz.decision with input as inp with data.writ.allow_anonymous as false
	not d.allow
	d.reasons == ["this gateway requires a Writ agent token; anonymous calls are not allowed"]
}

test_null_agent_allowed_when_anonymous_allowed if {
	inp := object.union(anonymous("render", "trigger_deploy", "destructive"), {"agent": null})
	authz.decision.allow with input as inp with data.writ.allow_anonymous as true
}

test_malformed_allow_anonymous_means_deny if {
	not authz.decision.allow with input as anonymous("render", "list_services", "read")
		with data.writ.allow_anonymous as "yes"
	not authz.decision.allow with input as anonymous("render", "list_services", "read")
		with data.writ.allow_anonymous as null
}

# A denial must not depend on facts that only its message needs: an undefined
# message would drop the denial.
test_nameless_service_is_still_protected if {
	nameless := object.remove(service("srv-prd", "evm-prd"), ["name"])
	d := authz.decision with input as on("trigger_deploy", "destructive", [nameless])
		with data.writ.upstreams as render_envs
	not d.allow
	d.reasons == [`service srv-prd (unnamed) is in protected environment "production"; trigger_deploy is destructive`]
}

test_null_scopes_grant_nothing if {
	d := authz.decision with input as as_agent(call("render", "list_services", "read"), null)
	not d.allow
}

test_missing_scopes_grant_nothing if {
	inp := object.union(anonymous("render", "list_services", "read"), {"agent": {"id": "a"}})
	not authz.decision.allow with input as inp
}

test_malformed_upstream_settings_deny if {
	every bad in [
		null, [], {"render": null}, {"render": {"mode": null}},
		{"render": {"mode": "readwrite", "protected_environments": "production"}},
		{"render": {"mode": "readwrite", "protected_environments": null}},
		{"render": {"mode": "readwrite", "environments": ["production"]}},
	] {
		not authz.decision.allow with input as on("trigger_deploy", "destructive", [service("srv-prd", "evm-prd")])
			with data.writ.upstreams as bad
	}
}

# Approval by tool class: for upstreams whose targets Writ can't look up.
ask_first := {"notes": {"mode": "readwrite", "approval_classes": ["destructive"]}}

test_approval_classes_ask_a_person if {
	d := authz.decision with input as call("notes", "delete_note", "destructive")
		with data.writ.upstreams as ask_first
	not d.allow
	d.require_approval
	d.reasons == [`delete_note is a destructive tool; "notes" needs a person to approve those`]
	d.approval_timeout_seconds == 120
}

test_other_classes_go_ahead if {
	authz.decision.allow with input as call("notes", "add_note", "write")
		with data.writ.upstreams as ask_first
}

test_a_denial_beats_approval_classes if {
	d := authz.decision with input as call("notes", "delete_note", "destructive")
		with data.writ.upstreams as {"notes": {"mode": "readonly", "approval_classes": ["destructive"]}}
	not d.allow
	not d.require_approval
}

# A typo must not lift the protection.
test_malformed_approval_classes_deny if {
	every bad in [null, "destructive", ["destuctive"], [1]] {
		d := authz.decision with input as call("notes", "delete_note", "destructive")
			with data.writ.upstreams as {"notes": {"mode": "readwrite", "approval_classes": bad}}
		not d.allow
		not d.require_approval
	}
}

# The two-person rule needs to know whom the agent acts for. Without that nobody
# could approve, so the call doesn't wait.
nobody(base) := json.patch(base, [{"op": "remove", "path": "/agent/on_behalf_of"}])

test_approval_needs_a_person_the_agent_acts_for if {
	wipe := call("notes", "delete_note", "destructive")
	named := json.patch(wipe, [{"op": "replace", "path": "/agent/on_behalf_of", "value": ""}])
	nulled := json.patch(wipe, [{"op": "replace", "path": "/agent/on_behalf_of", "value": null}])
	every inp in [nobody(wipe), named, nulled, anonymous("notes", "delete_note", "destructive")] {
		d := authz.decision with input as inp
			with data.writ.upstreams as ask_first
			with data.writ.allow_anonymous as true
		not d.allow
		not d.require_approval
		count(d.reasons) == 1
		contains(d.reasons[0], "doesn't say whom the agent acts for")
		contains(d.reasons[0], `"notes" needs a person to approve those`)
	}
}

test_protected_environment_needs_a_person_the_agent_acts_for if {
	d := authz.decision with input as nobody(on("trigger_deploy", "destructive", [service("srv-prd", "evm-prd")]))
		with data.writ.upstreams as render_approve
	not d.allow
	not d.require_approval
	contains(d.reasons[0], `protected environment "production"`)
}

test_calls_without_approval_need_no_person if {
	authz.decision.allow with input as nobody(call("notes", "add_note", "write"))
		with data.writ.upstreams as ask_first
	authz.decision.allow with input as nobody(on("trigger_deploy", "destructive", [service("srv-stg", "evm-stg")]))
		with data.writ.upstreams as render_approve
}

allows(inp) if {
	authz.decision.allow with input as inp with data.writ.upstreams as render_envs
}

why(inp) := concat("; ", reasons) if {
	reasons := authz.decision.reasons with input as inp with data.writ.upstreams as render_envs
}

logs(resources, scopes) := as_agent(on("list_logs", "read", resources), scopes)

staging_api := service("srv-stg", "evm-stg")

prod_api := service("srv-prd", "evm-prd")

test_tool_scope_allows_only_that_tool if {
	allows(logs([staging_api], ["render/list_logs"]))
	allows(as_agent(on("list_logs", "read", []), ["render/list_logs"]))
	inp := as_agent(on("query_render_postgres", "read", []), ["render/list_logs"])
	not allows(inp)
	why(inp) == `agent "deploy-bot"'s token doesn't allow the tool query_render_postgres on "render" (it grants: render/list_logs)`
	not allows(as_agent(on("list_logs_all", "read", []), ["render/list_logs"]))
}

test_tool_scope_is_per_upstream if {
	not allows(logs([staging_api], ["files/list_logs"]))
}

test_tool_scope_skips_no_other_rule if {
	not allows(as_agent(on("trigger_deploy", "destructive", [prod_api]), ["render/trigger_deploy"]))
	not allows(as_agent(on("odd", "unknown", []), ["render/odd"]))
	readonly := json.patch(render_envs, [{"op": "add", "path": "/render/mode", "value": "readonly"}])
	not authz.decision.allow with input as as_agent(on("trigger_deploy", "destructive", [staging_api]), ["render/trigger_deploy"])
		with data.writ.upstreams as readonly
}

test_environment_scope_allows_only_targets_there if {
	every s in ["render/list_logs@staging", "render:read@staging", "render:*@staging"] {
		allows(logs([staging_api], [s]))
		not allows(logs([prod_api], [s]))
		not allows(logs([staging_api, prod_api], [s]))
	}
	why(logs([staging_api, prod_api], ["render/list_logs@staging"])) == `agent "deploy-bot"'s token doesn't allow list_logs on service srv-prd: it's only for staging (it grants: render/list_logs@staging)`
}

test_environment_scope_needs_a_known_target if {
	not allows(logs([], ["render:read@staging"]))
	contains(why(logs([], ["render:read@staging"])), "names no target Writ knows the environment of")
	unknown := {"type": "service", "id": "srv-x", "resolved": false, "error": "lookup failed"}
	not allows(logs([staging_api, unknown], ["render:read@staging"]))
	every bad in [null, {}, "x", [null], [{}], [{"environmentId": "evm-stg"}], [{"resolved": true}]] {
		inp := json.patch(logs([], ["render:read@staging"]), [{"op": "replace", "path": "/resources", "value": bad}])
		not allows(inp)
	}
	missing := object.remove(logs([], ["render:read@staging"]), ["resources"])
	not allows(missing)
}

test_scopes_add_up if {
	both := ["render/list_logs@staging", "render/list_logs@production"]
	allows(logs([staging_api, prod_api], both))
	allows(logs([prod_api], ["render/list_logs@staging", "render:read"]))
	allows(as_agent(on("list_services", "read", []), ["render/list_logs@staging", "render/list_services"]))

	# An environment that one scope names doesn't extend another.
	not allows(as_agent(on("get_deploy", "read", [prod_api]), ["render/list_logs@production", "render:read@staging"]))
}

test_an_unnamed_environment_goes_by_its_id if {
	allows(logs([service("srv-n", "evm-new")], ["render:read@evm-new"]))
	not allows(logs([service("srv-n", "")], ["render:read@staging"]))
}

test_malformed_scopes_grant_nothing if {
	every s in ["render:read@", "render:read@staging@production", "@staging", "render/", "render", "render:", "render:admin", "/list_logs", 7, null] {
		not allows(logs([staging_api], [s]))
	}
}
