import { useEffect, useMemo, useRef, useState } from "react";
import { Link, useNavigate, useParams, useSearchParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useMe } from "../me";
import { api, type Scenario, type Step, type Validation } from "../api/client";
import { StepEditor } from "../components/StepEditor";
import { DraftNotes, Field, Loading, Problems } from "../components/ui";
import { cleanStep, stepKinds, withKind, type StepKind, kindLabels } from "../lib/steps";
import { allowsWrites, asServerSays, isReal, upstreamLabel, withClasses } from "../lib/scopes";
import { useTitle } from "../lib/text";
import { useLeaveGuard } from "../lib/useLeaveGuard";

const blank = (): Scenario => ({
  apiVersion: "writ.dev/v1alpha1",
  kind: "Scenario",
  name: "",
  setup: "",
  steps: [{ call: { tool: "" } }],
});

/** The scenario as it will be saved: empty fields dropped. */
function cleaned(s: Scenario): Scenario {
  const out: Scenario = { ...s, name: s.name.trim(), steps: s.steps.map(cleanStep) };
  if (!out.description) delete out.description;
  return out;
}

/**
 * Edits a scenario, or makes one. With ?run=<id>, starts from the unsaved
 * steps that run used. Keyed, so each item starts from its own state.
 */
export function ScenarioEditor() {
  const { name } = useParams();
  const [params] = useSearchParams();
  const fromRun = params.get("run") ?? "";
  return <Editor key={`${name ?? ""}?${fromRun}`} fromRun={fromRun} {...(name === undefined ? {} : { name })} />;
}

function Editor({ name, fromRun }: { name?: string; fromRun: string }) {
  const isNew = name === undefined;
  const navigate = useNavigate();
  const qc = useQueryClient();
  const me = useMe();

  const loaded = useQuery({ queryKey: ["scenario", name], queryFn: () => api.scenario(name!), enabled: !isNew });
  const setups = useQuery({ queryKey: ["setups"], queryFn: api.setups });
  const all = useQuery({ queryKey: ["scenarios"], queryFn: api.scenarios, enabled: isNew });
  const ran = useQuery({ queryKey: ["run", fromRun], queryFn: () => api.run(fromRun), enabled: fromRun !== "" });

  const [draft, setDraft] = useState<Scenario | null>(isNew ? blank() : null);
  const [setupName, setSetupName] = useState("");
  const [dirty, setDirty] = useState(false);
  const [validation, setValidation] = useState<Validation | null>(null);
  const [showYaml, setShowYaml] = useState(false);

  // Each step's identity, kept beside the draft: steps move and go, and text
  // being typed in one has to stay with it.
  const nextId = useRef(1);
  const newIds = (n: number) => Array.from({ length: n }, () => nextId.current++);
  const [ids, setIds] = useState<number[]>(() => newIds(1));
  const [argErrors, setArgErrors] = useState<Record<number, string>>({});

  useEffect(() => {
    if (loaded.data && !dirty) {
      setDraft(loaded.data.item);
      setIds(newIds(loaded.data.item.steps.length));
      setSetupName(loaded.data.setupName);
    }
  }, [loaded.data, dirty]);
  const restored = useRef(false);
  useEffect(() => {
    const spec = ran.data?.scenarioSpec;
    if (!spec || !setups.data || restored.current) return;
    restored.current = true;
    setDraft(spec);
    setIds(newIds(spec.steps.length));
    setSetupName(setups.data.items.find((s) => s.setup.name === spec.setup || s.file === spec.setup)?.setup.name ?? spec.setup);
    setDirty(true);
  }, [ran.data, setups.data]);
  useEffect(() => {
    // Only while there's none: a restored draft may set it in the same pass.
    const first = setups.data?.items[0]?.setup.name;
    if (isNew && !setupName && first) setSetupName((n) => n || first);
  }, [isNew, setupName, setups.data]);

  const setup = setups.data?.items.find((s) => s.setup.name === setupName)?.setup;
  const tools = useQuery({
    queryKey: ["tools", setup && asServerSays(setup.upstream)],
    queryFn: () => (isReal(setup!.upstream) ? api.connect(asServerSays(setup!.upstream)) : api.tools(setup!.upstream.kind)),
    // Asking a real server connects to it, which only people who may run can.
    enabled: setup !== undefined && (!isReal(setup.upstream) || me.can.run === true),
    staleTime: Infinity,
    retry: false,
  });

  const offered = useMemo(() => (setup && tools.data ? withClasses(tools.data.tools, setup.upstream) : []), [setup, tools.data]);

  const toSave = useMemo(() => (draft ? cleaned({ ...draft, setup: setupName }) : null), [draft, setupName]);

  // Live validation, debounced.
  useEffect(() => {
    // A saved scenario is checked as it opens (its setup may have changed); a
    // new one once there's something to check.
    if (!toSave || !setupName || (isNew && !dirty)) return;
    const t = setTimeout(() => {
      api.validate(toSave).then(setValidation, () => setValidation(null));
    }, 400);
    return () => clearTimeout(t);
  }, [toSave, dirty]);

  const letLeave = useLeaveGuard(dirty);
  useTitle(isNew ? "New scenario" : name!);

  const save = useMutation({
    mutationFn: () => api.saveScenario(toSave!, isNew),
    onSuccess: async (v) => {
      setDirty(false);
      await qc.invalidateQueries({ queryKey: ["scenarios"] });
      qc.setQueryData(["scenario", v.item.name], v);
      if (isNew || fromRun) {
        letLeave();
        navigate(`/scenarios/${v.item.name}`, { replace: true });
      }
    },
  });
  const run = useMutation({
    // Unsaved edits run as they are, without saving.
    mutationFn: () => (dirty || isNew ? api.startRun({ scenarioSpec: toSave!, setup: setupName }) : api.startRun({ scenario: name! })),
    onSuccess: (r) => {
      // The run keeps the unsaved steps. Point this page's history entry at
      // them, so Back returns to the draft and not to the saved file.
      if (dirty || isNew) window.history.replaceState(window.history.state, "", `${window.location.pathname}?run=${r.id}`);
      letLeave();
      navigate(`/runs/${r.id}`);
    },
  });
  const remove = useMutation({
    mutationFn: () => api.deleteScenario(name!),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["scenarios"] });
      letLeave();
      navigate("/scenarios");
    },
  });

  if ((!isNew && loaded.isLoading) || ran.isLoading) return <Loading />;
  if (loaded.error) return <Problems error={loaded.error} />;
  if (!draft || !toSave) return <Loading />;

  const update = (s: Scenario) => {
    setDraft(s);
    setDirty(true);
  };
  const setStep = (i: number, st: Step) => update({ ...draft, steps: draft.steps.map((x, j) => (j === i ? st : x)) });
  const move = (i: number, d: -1 | 1) => {
    const swap = <T,>(xs: T[]) => {
      const out = [...xs];
      const [x] = out.splice(i, 1);
      out.splice(i + d, 0, x!);
      return out;
    };
    setIds(swap(ids));
    update({ ...draft, steps: swap(draft.steps) });
  };
  const agents = (setup?.agents ?? []).map((a) => a.name);
  const callNames = (i: number) => draft.steps.slice(0, i).filter((s) => s.call && s.name).map((s) => s.name!);
  const problems = [
    ...(isNew && all.data?.items.some((s) => s.scenario.name === toSave.name) ? [`A scenario named "${toSave.name}" already exists. Choose another name, or edit that one.`] : []),
    ...ids.flatMap((id, i) => (argErrors[id] ? [`Step ${i + 1}: the arguments aren't valid JSON: ${argErrors[id]}`] : [])),
    ...(validation && !validation.ok ? validation.problems ?? [] : []),
  ];

  return (
    <>
      <div className="page-head">
        <div>
          <p className="muted">
            <Link to="/scenarios">Scenarios</Link> / {isNew ? "new" : name}
          </p>
          <h1>{isNew ? "New scenario" : draft.name}</h1>
          {!isNew && loaded.data && <p className="muted mono">{loaded.data.file}</p>}
        </div>
        <div className="actions">
          {dirty && <span className="muted">Unsaved changes</span>}
          {!isNew && (
            <Link className="button" to={`/compare?scenario=${encodeURIComponent(name!)}`}>
              Compare setups
            </Link>
          )}
          <button onClick={() => setShowYaml((v) => !v)} disabled={isNew}>
            {showYaml ? "Hide YAML" : "YAML"}
          </button>
          <button onClick={() => run.mutate()} disabled={!me.can.run || run.isPending || !setupName || !toSave.name || problems.length > 0}>
            ▶ Run{dirty || isNew ? " (unsaved)" : ""}
          </button>
          <button className="primary" onClick={() => save.mutate()} disabled={!me.can.edit || save.isPending || !dirty || !toSave.name || problems.length > 0}>
            Save
          </button>
          {!isNew && me.can.edit && (
            <button className="danger" onClick={() => confirm(`Delete scenario ${name}? Its file is removed.`) && remove.mutate()}>
              Delete
            </button>
          )}
        </div>
      </div>

      <Problems error={save.error ?? run.error ?? remove.error} />
      {ran.error && <Problems error={ran.error} title="The unsaved steps from that run are gone" />}
      {ran.data?.scenarioSpec && dirty && (
        <p className="notice">
          These are the unsaved steps from <Link to={`/runs/${fromRun}`}>{fromRun}</Link>. {isNew ? "Save to keep them." : `Saving replaces ${name}.`}
        </p>
      )}
      <DraftNotes problems={problems} warnings={validation?.warnings ?? []} />
      {showYaml && loaded.data && (
        <pre className="yaml" aria-label="Saved YAML">
          {loaded.data.yaml}
        </pre>
      )}

      <section className="card">
        <div className="grid">
          <Field label="Name" hint={isNew ? "lowercase letters, digits, and dashes" : "can't be changed once saved"}>
            <input value={draft.name} disabled={!isNew} onChange={(e) => update({ ...draft, name: e.target.value })} placeholder="my-scenario" />
          </Field>
          <Field label="Setup">
            <select
              value={setupName}
              onChange={(e) => {
                setSetupName(e.target.value);
                setDirty(true);
              }}
            >
              {setups.data?.items.map(({ setup: s }) => (
                <option key={s.name} value={s.name}>
                  {s.name} ({upstreamLabel(s.upstream)})
                </option>
              ))}
            </select>
          </Field>
        </div>
        <Field label="Description">
          <textarea rows={2} value={draft.description ?? ""} onChange={(e) => update({ ...draft, description: e.target.value })} />
        </Field>
        {setup && (
          <p className="muted">
            {setup.description} Agents: {agents.length > 0 ? agents.join(", ") : "none (anonymous calls only)"}.{" "}
            <Link to={`/setups/${setup.name}`}>Edit setup</Link>
          </p>
        )}
      </section>

      {setup && allowsWrites(setup) && <p className="notice warn">Runs can change things on {upstreamLabel(setup.upstream)}, a real server.</p>}
      {tools.error && <Problems error={tools.error} title="Couldn't list the server's tools" />}

      <h2>Steps</h2>
      <div className="list">
        {draft.steps.map((s, i) => (
          <StepEditor
            key={ids[i]}
            step={s}
            index={i}
            count={draft.steps.length}
            agents={agents}
            tools={offered}
            callSteps={callNames(i)}
            onChange={(st) => setStep(i, st)}
            onArgsError={(message) => setArgErrors((e) => ({ ...e, [ids[i]!]: message }))}
            onRemove={() => {
              setIds(ids.filter((_, j) => j !== i));
              update({ ...draft, steps: draft.steps.filter((_, j) => j !== i) });
            }}
            onMove={(d) => move(i, d)}
          />
        ))}
      </div>
      <div className="actions" style={{ marginTop: 12 }}>
        <span className="muted">Add a step:</span>
        {stepKinds.map((k: StepKind) => (
          <button key={k} className="small" onClick={() => {
              setIds([...ids, ...newIds(1)]);
              update({ ...draft, steps: [...draft.steps, withKind({}, k)] });
            }}
          >
            + {kindLabels[k]}
          </button>
        ))}
      </div>
    </>
  );
}
