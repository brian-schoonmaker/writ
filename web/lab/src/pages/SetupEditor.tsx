import { useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type Agent, type Setup, type Validation } from "../api/client";
import { Field, Loading, Problems } from "../components/ui";

const blank = (): Setup => ({
  apiVersion: "writ.dev/v1alpha1",
  kind: "Setup",
  name: "",
  upstream: { kind: "render-sim" },
  agents: [{ name: "deploy-bot", onBehalfOf: "alice", scopes: ["render:destructive"] }],
});

type Data = Record<string, unknown>;

function get(data: Data | undefined, path: string[]): unknown {
  let v: unknown = data;
  for (const p of path) v = v && typeof v === "object" ? (v as Data)[p] : undefined;
  return v;
}

/** data with path set to value (undefined removes it, pruning empty objects). */
export function setIn(data: Data, path: string[], value: unknown): Data {
  const [head, ...rest] = path;
  if (head === undefined) return data;
  const out: Data = { ...data };
  if (rest.length === 0) {
    if (value === undefined) delete out[head];
    else out[head] = value;
  } else {
    const child = setIn((out[head] as Data) ?? {}, rest, value);
    if (Object.keys(child).length === 0) delete out[head];
    else out[head] = child;
  }
  return out;
}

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
  const loaded = useQuery({ queryKey: ["setup", name], queryFn: () => api.setup(name!), enabled: !isNew });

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
  const eff = effective ?? {};
  const effProtected = (get(eff, ["upstreams", upstreamKey, "protected_environments"]) as string[] | undefined) ?? [];
  const protection =
    effProtected.length === 0 ? "none" : get(eff, ["upstreams", upstreamKey, "protected_action"]) === "approve" ? "approve" : "deny";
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
          <button className="primary" onClick={() => save.mutate()} disabled={save.isPending || (!dirty && !isNew) || problems.length > 0 || dataError !== ""}>
            Save
          </button>
          {!isNew && (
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
      <p className="muted">Writ's Rego with these settings changed. The common ones:</p>
      <section className="card grid">
        <Field label="Calls without a token">
          <select value={get(eff, ["allow_anonymous"]) === true ? "allow" : "deny"} onChange={(e) => setData(setIn(data, ["allow_anonymous"], e.target.value === "allow"))}>
            <option value="allow">allowed</option>
            <option value="deny">denied</option>
          </select>
        </Field>
        <Field label={`${upstreamKey} mode`}>
          <select value={(get(eff, ["upstreams", upstreamKey, "mode"]) as string) ?? "readwrite"} onChange={(e) => setData(setIn(data, ["upstreams", upstreamKey, "mode"], e.target.value))}>
            <option value="readwrite">read and write</option>
            <option value="readonly">read-only</option>
          </select>
        </Field>
        {upstreamKey === "render" && (
          <Field label="Production">
            <select
              value={protection}
              onChange={(e) => {
                let d = setIn(data, ["upstreams", "render", "protected_environments"], e.target.value === "none" ? [] : ["production"]);
                if (e.target.value !== "none") d = setIn(d, ["upstreams", "render", "protected_action"], e.target.value);
                setData(d);
              }}
            >
              <option value="deny">protected: destructive calls denied</option>
              <option value="approve">protected: destructive calls need approval</option>
              <option value="none">not protected</option>
            </select>
          </Field>
        )}
        <Field label="Approvers" hint="emails or @domain, space-separated">
          <input
            value={((get(eff, ["approvers", upstreamKey]) as string[] | undefined) ?? []).join(" ")}
            onChange={(e) => setData(setIn(data, ["approvers", upstreamKey], e.target.value.split(/[\s,]+/).filter(Boolean)))}
          />
        </Field>
      </section>
      <div className="grid" style={{ marginTop: 12 }}>
        <Field label="Settings changed (JSON, merged over the defaults)" {...(dataError ? { hint: dataError } : {})}>
          <textarea
            className="mono"
            rows={10}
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
