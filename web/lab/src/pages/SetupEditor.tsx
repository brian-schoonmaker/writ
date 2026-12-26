import { useEffect, useMemo, useState } from "react";
import { Link, useLocation, useNavigate, useParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useMe } from "../me";
import { api, type Agent, type Setup, type Validation } from "../api/client";
import { DraftNotes, Field, Loading, Problems, WordsInput } from "../components/ui";
import { RenameButton } from "../components/RenameButton";
import { ViewToggle, YamlField } from "../components/YamlEditor";
import { PolicyEditor } from "../components/PolicyEditor";
import type { Data } from "../lib/policy";
import { UpstreamEditor } from "../components/UpstreamEditor";
import { upstreamName } from "../lib/scopes";
import { copyName, useTitle } from "../lib/text";
import { useYamlDraft } from "../lib/useYamlDraft";
import { useLeaveGuard } from "../lib/useLeaveGuard";
import { formatJson, parseJsonObject, useTextDraft } from "../lib/useTextDraft";

const blank = (): Setup => ({
  apiVersion: "writ.dev/v1alpha1",
  kind: "Setup",
  name: "",
  upstream: { kind: "render-sim" },
  agents: [{ name: "deploy-bot", onBehalfOf: "alice", scopes: ["render:destructive"] }],
});

/** Cleans a setup for saving: trims agents' empty fields. */
function cleaned(s: Setup): Setup {
  const out: Setup = { ...s, name: s.name.trim() };
  out.agents = (s.agents ?? []).map((a) => {
    const c: Agent = { name: a.name.trim(), scopes: a.scopes.filter(Boolean) };
    if (a.onBehalfOf) c.onBehalfOf = a.onBehalfOf;
    if (a.task) c.task = a.task;
    if (a.ttl) c.ttl = a.ttl;
    return c;
  });
  if (out.agents.length === 0) delete out.agents;
  if (!out.description) delete out.description;
  const appr = { ...(out.approvals ?? {}) };
  if (!appr.timeout) delete appr.timeout;
  if (!appr.maxTimeout) delete appr.maxTimeout;
  if (Object.keys(appr).length === 0) delete out.approvals;
  else out.approvals = appr;
  if (!out.policy?.data || Object.keys(out.policy.data).length === 0) delete out.policy;
  return out;
}

/** Edits a setup, or makes one. Keyed, so each item starts from its own state. */
export function SetupEditor() {
  const { name } = useParams();
  return <Editor key={name ?? ""} {...(name === undefined ? {} : { name })} />;
}

function Editor({ name }: { name?: string }) {
  const isNew = name === undefined;
  const navigate = useNavigate();
  const qc = useQueryClient();
  const me = useMe();
  const loaded = useQuery({ queryKey: ["setup", name], queryFn: () => api.setup(name!), enabled: !isNew });
  // Duplicate hands over a draft to start from.
  const handed = useLocation().state as { setup?: Setup } | null;
  const given = isNew ? handed?.setup : undefined;
  const [draft, setDraft] = useState<Setup | null>(isNew ? (given ?? blank()) : null);
  // The defaults depend on the upstream: a real server's mode is read-only.
  const upstream = draft?.upstream ?? { kind: "render-sim" as const };
  const upstreamKey = upstreamName(upstream);
  const defaults = useQuery({
    queryKey: ["policy-defaults", upstream.kind, upstreamKey],
    queryFn: () => api.policyPreview({}, upstream),
    staleTime: Infinity,
    placeholderData: (previous) => previous,
  });
  const [dirty, setDirty] = useState(given !== undefined);
  const [validation, setValidation] = useState<Validation | null>(null);
  const [effective, setEffective] = useState<Data | null>(null);

  useEffect(() => {
    if (loaded.data && !dirty) setDraft(loaded.data.item);
  }, [loaded.data, dirty]);
  const update = (s: Setup) => {
    setDraft(s);
    setDirty(true);
  };
  const data = (draft?.policy?.data ?? {}) as Data;
  const setData = (d: Data) => draft && update({ ...draft, policy: { data: d as never } });
  const json = useTextDraft<Data>(data, formatJson, parseJsonObject, setData);

  const toSave = useMemo(() => (draft ? cleaned(draft) : null), [draft]);

  const yaml = useYamlDraft<Setup>({ kind: "Setup", draft: toSave, saved: loaded.data?.yaml, dirty, onEdit: () => setDirty(true), onParsed: setDraft });
  const inYaml = yaml.text !== null;

  useEffect(() => {
    // A saved setup is checked as it opens (it may have warnings); a new one
    // once there's something to check.
    if (inYaml || !toSave || (isNew && !dirty)) return;
    const t = setTimeout(() => api.validate(toSave).then(setValidation, () => setValidation(null)), 400);
    return () => clearTimeout(t);
  }, [toSave, dirty, inYaml]);
  useEffect(() => {
    const t = setTimeout(() => api.policyPreview(data, upstream).then((r) => setEffective(r.data), () => setEffective(null)), 300);
    return () => clearTimeout(t);
  }, [JSON.stringify(data), upstream.kind, upstreamKey]);

  const all = useQuery({ queryKey: ["setups"], queryFn: api.setups, enabled: isNew });
  const letLeave = useLeaveGuard(dirty);
  useTitle(isNew ? "New setup" : name!);

  const save = useMutation({
    mutationFn: () => (yaml.text !== null ? api.saveSetupYaml(isNew ? toSave!.name : name, yaml.text, isNew) : api.saveSetup(toSave!, isNew)),
    onSuccess: async (v) => {
      qc.setQueryData(["setup", v.item.name], v);
      setDirty(false);
      await qc.invalidateQueries({ queryKey: ["setups"] });
      if (isNew) {
        letLeave();
        navigate(`/setups/${v.item.name}`, { replace: true });
      }
    },
  });
  const remove = useMutation({
    mutationFn: () => api.deleteSetup(name!),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["setups"] });
      letLeave();
      navigate("/setups");
    },
  });

  if (!isNew && loaded.isLoading) return <Loading />;
  if (loaded.error) return <Problems error={loaded.error} />;
  if (!draft) return <Loading />;

  const agents = draft.agents ?? [];
  const setAgent = (i: number, a: Agent) => update({ ...draft, agents: agents.map((x, j) => (j === i ? a : x)) });
  const problems = [
    ...(isNew && all.data?.items.some((s) => s.setup.name === toSave?.name) ? [`A setup named "${toSave?.name}" already exists. Choose another name, or edit that one.`] : []),
    ...(!isNew && draft.name !== name ? [`The name here is "${draft.name}". Use Rename to change it, so scenarios that use this setup follow.`] : []),
    ...(json.error ? [`Policy changes as JSON: ${json.error}`] : []),
    ...(inYaml ? yaml.problems : validation && !validation.ok ? validation.problems ?? [] : []),
  ];

  return (
    <>
      <div className="page-head">
        <div>
          <p className="muted">
            <Link to="/setups">Setups</Link> / {isNew ? "new" : name}
          </p>
          <h1>{isNew ? "New setup" : name}</h1>
          {!isNew && loaded.data && <p className="muted mono">{loaded.data.file}</p>}
        </div>
        <div className="actions">
          {dirty && <span className="muted">Unsaved changes</span>}
          {!isNew && me.can.run && (
            <Link className="button" to={`/try?setup=${encodeURIComponent(name!)}`}>
              Try it
            </Link>
          )}
          <ViewToggle yaml={yaml} formError={json.error !== ""} />
          {!isNew && me.can.edit && (
            <>
              <button
                disabled={dirty}
                title={dirty ? "Save your changes first" : undefined}
                onClick={() => navigate("/setups/new", { state: { setup: { ...toSave!, name: copyName(name) } } })}
              >
                Duplicate
              </button>
              <RenameButton
                name={name}
                disabled={dirty}
                onRename={async (to) => {
                  const v = await api.renameSetup(name, to);
                  qc.setQueryData(["setup", v.item.name], v);
                  // Scenarios that use it changed with it.
                  await Promise.all([["setups"], ["scenarios"], ["scenario"]].map((queryKey) => qc.invalidateQueries({ queryKey })));
                  navigate(`/setups/${v.item.name}`, { replace: true });
                }}
              />
            </>
          )}
          <button className="primary" onClick={() => save.mutate()} disabled={!me.can.edit || save.isPending || !dirty || !yaml.checked || !toSave?.name || problems.length > 0}>
            Save
          </button>
          {!isNew && me.can.edit && (
            <button className="danger" onClick={() => confirm(`Delete setup ${name}? Its file is removed.`) && remove.mutate()}>
              Delete
            </button>
          )}
        </div>
      </div>
      <Problems error={save.error ?? remove.error ?? yaml.openError} />
      <DraftNotes problems={problems} warnings={inYaml ? yaml.warnings : (validation?.warnings ?? [])} />
      {yaml.text !== null ? <YamlField value={yaml.text} onChange={yaml.edit} readOnly={!me.can.edit} /> : <>

      <section className="card">
        <div className="grid">
          <Field label="Name" hint={isNew ? "lowercase letters, digits, and dashes" : "use Rename to change it"}>
            <input value={draft.name} disabled={!isNew} placeholder="my-setup" onChange={(e) => update({ ...draft, name: e.target.value })} />
          </Field>
        </div>
        <Field label="Description">
          <textarea rows={2} value={draft.description ?? ""} onChange={(e) => update({ ...draft, description: e.target.value })} />
        </Field>
      </section>

      <h2>Upstream</h2>
      <UpstreamEditor setup={draft} onChange={update} />

      <h2>Agents</h2>
      <p className="muted">Each gets a Writ token at the start of a run. Scopes here look like {upstreamKey}:read, {upstreamKey}:write, {upstreamKey}:destructive; each level includes the ones before it.</p>
      <div className="list">
        {agents.map((a, i) => (
          <div className="card grid" key={i} data-testid="agent-row">
            <Field label="Name">
              <input value={a.name} onChange={(e) => setAgent(i, { ...a, name: e.target.value })} />
            </Field>
            <Field label="On behalf of">
              <input value={a.onBehalfOf ?? ""} placeholder="(nobody)" onChange={(e) => setAgent(i, { ...a, onBehalfOf: e.target.value })} />
            </Field>
            <Field label="Task" hint="what it's working on, kept in its token">
              <input value={a.task ?? ""} placeholder="(none)" onChange={(e) => setAgent(i, { ...a, task: e.target.value })} />
            </Field>
            <Field label="Scopes" hint="space-separated">
              <WordsInput value={a.scopes} placeholder={`${upstreamKey}:read`} onChange={(scopes) => setAgent(i, { ...a, scopes })} />
            </Field>
            <Field label="Token lifetime" hint="at most 24h">
              <input value={a.ttl ?? ""} placeholder="15m" onChange={(e) => setAgent(i, { ...a, ttl: e.target.value })} />
            </Field>
            <div className="row" style={{ alignSelf: "end" }}>
              <button className="small danger" onClick={() => update({ ...draft, agents: agents.filter((_, j) => j !== i) })}>
                Remove
              </button>
            </div>
          </div>
        ))}
      </div>
      <button style={{ marginTop: 8 }} onClick={() => update({ ...draft, agents: [...agents, { name: "", scopes: [`${upstreamKey}:read`] }] })}>
        + Add agent
      </button>

      <h2>Policy</h2>
      <p className="muted">Writ's Rego, with these settings changed from the defaults. Changed settings are highlighted.</p>
      {defaults.data ? <PolicyEditor data={data} defaults={defaults.data.data} upstream={upstreamKey} onChange={setData} /> : <Loading />}
      <details className="card" style={{ marginTop: 8 }}>
        <summary>Advanced: the changes as JSON, and the effective settings</summary>
        <div className="grid" style={{ marginTop: 12 }}>
          <Field label="Settings changed (JSON, merged over the defaults)" {...(json.error ? { hint: json.error } : {})}>
            <textarea
              className="mono"
              rows={12}
              value={json.text}
              aria-invalid={json.error !== ""}
              onChange={(e) => json.edit(e.target.value)}
            />
          </Field>
          <div>
            <span className="field-label">Effective settings</span>
            <pre className="yaml mono" aria-label="Effective policy settings">
              {effective ? JSON.stringify(effective, null, 2) : "…"}
            </pre>
          </div>
        </div>
      </details>

      <h2>Approvals</h2>
      <section className="card grid">
        <Field label="Wait for a human, at most" hint="when policy doesn't say; default 2m">
          <input value={draft.approvals?.timeout ?? ""} placeholder="2m" onChange={(e) => update({ ...draft, approvals: { ...draft.approvals, timeout: e.target.value } })} />
        </Field>
        <Field label="Never wait longer than" hint="caps every wait; default 1h">
          <input value={draft.approvals?.maxTimeout ?? ""} placeholder="1h" onChange={(e) => update({ ...draft, approvals: { ...draft.approvals, maxTimeout: e.target.value } })} />
        </Field>
      </section>
      </>}
    </>
  );
}
