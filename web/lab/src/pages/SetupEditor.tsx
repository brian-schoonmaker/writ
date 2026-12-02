import { useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useMe } from "../me";
import { api, type Agent, type Setup, type Validation } from "../api/client";
import { Field, Loading, Problems } from "../components/ui";
import { PolicyEditor } from "../components/PolicyEditor";
import type { Data } from "../lib/policy";

const blank = (): Setup => ({
  apiVersion: "writ.dev/v1alpha1",
  kind: "Setup",
  name: "",
  upstream: { kind: "render-sim" },
  agents: [{ name: "deploy-bot", onBehalfOf: "alice", scopes: ["render:destructive"] }],
});

/** Cleans a setup for saving: trims agents' empty fields. */
function cleaned(s: Setup): Setup {
  const out: Setup = { ...s };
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

export function SetupEditor() {
  const { name } = useParams();
  const isNew = name === undefined;
  const navigate = useNavigate();
  const qc = useQueryClient();
  const me = useMe();
  const loaded = useQuery({ queryKey: ["setup", name], queryFn: () => api.setup(name!), enabled: !isNew });
  const defaults = useQuery({ queryKey: ["policy-defaults"], queryFn: api.policyDefaults, staleTime: Infinity });

  const [draft, setDraft] = useState<Setup | null>(isNew ? blank() : null);
  const [dirty, setDirty] = useState(false);
  const [validation, setValidation] = useState<Validation | null>(null);
  const [dataText, setDataText] = useState("{}");
  const [dataError, setDataError] = useState("");
  const [effective, setEffective] = useState<Data | null>(null);

  useEffect(() => {
    if (loaded.data && !dirty) setDraft(loaded.data.item);
  }, [loaded.data, dirty]);
  const data = (draft?.policy?.data ?? {}) as Data;
  useEffect(() => {
    setDataText(JSON.stringify(data, null, 2));
    // Re-sync the text only when data changes from outside the text box.
  }, [JSON.stringify(data)]);

  const toSave = useMemo(() => (draft ? cleaned(draft) : null), [draft]);

  useEffect(() => {
    if (!toSave || !dirty) return;
    const t = setTimeout(() => api.validate(toSave).then(setValidation, () => setValidation(null)), 400);
    return () => clearTimeout(t);
  }, [toSave, dirty]);
  useEffect(() => {
    const t = setTimeout(() => api.policyPreview(data).then((r) => setEffective(r.data), () => setEffective(null)), 300);
    return () => clearTimeout(t);
  }, [JSON.stringify(data)]);

  const save = useMutation({
    mutationFn: () => api.saveSetup(toSave!),
    onSuccess: async (v) => {
      setDirty(false);
      setValidation(null);
      await qc.invalidateQueries({ queryKey: ["setups"] });
      qc.setQueryData(["setup", v.item.name], v);
      if (isNew) navigate(`/setups/${v.item.name}`, { replace: true });
    },
  });
  const remove = useMutation({
    mutationFn: () => api.deleteSetup(name!),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["setups"] });
      navigate("/setups");
    },
  });

  if (!isNew && loaded.isLoading) return <Loading />;
  if (loaded.error) return <Problems error={loaded.error} />;
  if (!draft) return <Loading />;

  const update = (s: Setup) => {
    setDraft(s);
    setDirty(true);
  };
  const setData = (d: Data) => update({ ...draft, policy: { data: d as never } });
  const agents = draft.agents ?? [];
  const setAgent = (i: number, a: Agent) => update({ ...draft, agents: agents.map((x, j) => (j === i ? a : x)) });
  const upstreamKey = draft.upstream.kind === "render-sim" ? "render" : "fake";
  const problems = validation && !validation.ok ? validation.problems ?? [] : [];

  return (
    <>
      <div className="page-head">
        <div>
          <p className="muted">
            <Link to="/setups">Setups</Link> / {isNew ? "new" : name}
          </p>
          <h1>{isNew ? "New setup" : draft.name}</h1>
          {!isNew && loaded.data && <p className="muted mono">{loaded.data.file}</p>}
        </div>
        <div className="actions">
          {dirty && <span className="muted">Unsaved changes</span>}
          <button className="primary" onClick={() => save.mutate()} disabled={!me.can.edit || save.isPending || (!dirty && !isNew) || problems.length > 0 || dataError !== ""}>
            Save
          </button>
          {!isNew && me.can.edit && (
            <button className="danger" onClick={() => confirm(`Delete setup ${name}? Its file is removed.`) && remove.mutate()}>
              Delete
            </button>
          )}
        </div>
      </div>
      <Problems error={save.error ?? remove.error} />
      {problems.length > 0 && (
        <div className="problems" role="alert">
          <strong>Not valid yet</strong>
          <ul>
            {problems.map((p) => (
              <li key={p}>{p}</li>
            ))}
          </ul>
        </div>
      )}

      <section className="card">
        <div className="grid">
          <Field label="Name" hint="lowercase letters, digits, and dashes">
            <input value={draft.name} disabled={!isNew} placeholder="my-setup" onChange={(e) => update({ ...draft, name: e.target.value })} />
          </Field>
          <Field label="Upstream">
            <select value={draft.upstream.kind} onChange={(e) => update({ ...draft, upstream: { kind: e.target.value as Setup["upstream"]["kind"] } })}>
              <option value="render-sim">Render simulator</option>
              <option value="fake">Generic fake server</option>
            </select>
          </Field>
        </div>
        <Field label="Description">
          <textarea rows={2} value={draft.description ?? ""} onChange={(e) => update({ ...draft, description: e.target.value })} />
        </Field>
      </section>

      <h2>Agents</h2>
      <p className="muted">Each gets a Writ token at the start of a run. Scopes look like render:read, render:write, render:destructive.</p>
      <div className="list">
        {agents.map((a, i) => (
          <div className="card grid" key={i} data-testid="agent-row">
            <Field label="Name">
              <input value={a.name} onChange={(e) => setAgent(i, { ...a, name: e.target.value })} />
            </Field>
            <Field label="On behalf of">
              <input value={a.onBehalfOf ?? ""} placeholder="(nobody)" onChange={(e) => setAgent(i, { ...a, onBehalfOf: e.target.value })} />
            </Field>
            <Field label="Scopes" hint="space-separated">
              <input value={a.scopes.join(" ")} onChange={(e) => setAgent(i, { ...a, scopes: e.target.value.split(/[\s,]+/) })} />
            </Field>
            <Field label="Token lifetime">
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
          <Field label="Settings changed (JSON, merged over the defaults)" {...(dataError ? { hint: dataError } : {})}>
            <textarea
              className="mono"
              rows={12}
              value={dataText}
              aria-invalid={dataError !== ""}
              onChange={(e) => {
                setDataText(e.target.value);
                try {
                  const v: unknown = JSON.parse(e.target.value || "{}");
                  if (typeof v !== "object" || v === null || Array.isArray(v)) throw new Error("must be a JSON object");
                  setDataError("");
                  setData(v as Data);
                } catch (err) {
                  setDataError(err instanceof Error ? err.message : "invalid JSON");
                }
              }}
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
    </>
  );
}
