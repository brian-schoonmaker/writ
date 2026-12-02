import { useEffect, useMemo, useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { useMe } from "../me";
import { api, type Scenario, type Step, type Validation } from "../api/client";
import { StepEditor } from "../components/StepEditor";
import { Field, Loading, Problems } from "../components/ui";
import { cleanStep, stepKinds, withKind, type StepKind, kindLabels } from "../lib/steps";

const blank = (): Scenario => ({
  apiVersion: "writ.dev/v1alpha1",
  kind: "Scenario",
  name: "",
  setup: "",
  steps: [{ call: { tool: "" } }],
});

/** The scenario as it will be saved: empty fields dropped. */
function cleaned(s: Scenario): Scenario {
  const out: Scenario = { ...s, steps: s.steps.map(cleanStep) };
  if (!out.description) delete out.description;
  return out;
}

export function ScenarioEditor() {
  const { name } = useParams();
  const isNew = name === undefined;
  const navigate = useNavigate();
  const qc = useQueryClient();
  const me = useMe();

  const loaded = useQuery({ queryKey: ["scenario", name], queryFn: () => api.scenario(name!), enabled: !isNew });
  const setups = useQuery({ queryKey: ["setups"], queryFn: api.setups });

  const [draft, setDraft] = useState<Scenario | null>(isNew ? blank() : null);
  const [setupName, setSetupName] = useState("");
  const [dirty, setDirty] = useState(false);
  const [validation, setValidation] = useState<Validation | null>(null);
  const [showYaml, setShowYaml] = useState(false);

  useEffect(() => {
    if (loaded.data && !dirty) {
      setDraft(loaded.data.item);
      setSetupName(loaded.data.setupName);
    }
  }, [loaded.data, dirty]);
  useEffect(() => {
    if (isNew && !setupName && setups.data?.items[0]) setSetupName(setups.data.items[0].setup.name);
  }, [isNew, setupName, setups.data]);

  const setup = setups.data?.items.find((s) => s.setup.name === setupName)?.setup;
  const tools = useQuery({
    queryKey: ["tools", setup?.upstream.kind],
    queryFn: () => api.tools(setup!.upstream.kind),
    enabled: setup !== undefined,
    staleTime: Infinity,
  });

  const toSave = useMemo(() => (draft ? cleaned({ ...draft, setup: setupName }) : null), [draft, setupName]);

  // Live validation, debounced.
  useEffect(() => {
    if (!toSave || !dirty) return;
    const t = setTimeout(() => {
      api.validate(toSave).then(setValidation, () => setValidation(null));
    }, 400);
    return () => clearTimeout(t);
  }, [toSave, dirty]);

  const save = useMutation({
    mutationFn: () => api.saveScenario(toSave!),
    onSuccess: async (v) => {
      setDirty(false);
      setValidation(null);
      await qc.invalidateQueries({ queryKey: ["scenarios"] });
      qc.setQueryData(["scenario", v.item.name], v);
      if (isNew || v.item.name !== name) navigate(`/scenarios/${v.item.name}`, { replace: true });
    },
  });
  const run = useMutation({
    // Unsaved edits run as they are, without saving.
    mutationFn: () => (dirty || isNew ? api.startRun({ scenarioSpec: toSave!, setup: setupName }) : api.startRun({ scenario: name! })),
    onSuccess: (r) => navigate(`/runs/${r.id}`),
  });
  const remove = useMutation({
    mutationFn: () => api.deleteScenario(name!),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: ["scenarios"] });
      navigate("/scenarios");
    },
  });

  if (!isNew && loaded.isLoading) return <Loading />;
  if (loaded.error) return <Problems error={loaded.error} />;
  if (!draft || !toSave) return <Loading />;

  const update = (s: Scenario) => {
    setDraft(s);
    setDirty(true);
  };
  const setStep = (i: number, st: Step) => update({ ...draft, steps: draft.steps.map((x, j) => (j === i ? st : x)) });
  const move = (i: number, d: -1 | 1) => {
    const steps = [...draft.steps];
    const [s] = steps.splice(i, 1);
    steps.splice(i + d, 0, s!);
    update({ ...draft, steps });
  };
  const agents = (setup?.agents ?? []).map((a) => a.name);
  const callNames = (i: number) => draft.steps.slice(0, i).filter((s) => s.call && s.name).map((s) => s.name!);
  const problems = validation && !validation.ok ? validation.problems ?? [] : [];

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
          <button onClick={() => run.mutate()} disabled={!me.can.run || run.isPending || !setupName || problems.length > 0}>
            ▶ Run{dirty || isNew ? " (unsaved)" : ""}
          </button>
          <button className="primary" onClick={() => save.mutate()} disabled={!me.can.edit || save.isPending || (!dirty && !isNew) || problems.length > 0}>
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
      {showYaml && loaded.data && (
        <pre className="yaml" aria-label="Saved YAML">
          {loaded.data.yaml}
        </pre>
      )}

      <section className="card">
        <div className="grid">
          <Field label="Name" hint="lowercase letters, digits, and dashes">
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
                  {s.name} ({s.upstream.kind})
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

      <h2>Steps</h2>
      <div className="list">
        {draft.steps.map((s, i) => (
          <StepEditor
            key={i}
            step={s}
            index={i}
            count={draft.steps.length}
            agents={agents}
            tools={tools.data?.tools ?? []}
            callSteps={callNames(i)}
            onChange={(st) => setStep(i, st)}
            onRemove={() => update({ ...draft, steps: draft.steps.filter((_, j) => j !== i) })}
            onMove={(d) => move(i, d)}
          />
        ))}
      </div>
      <div className="actions" style={{ marginTop: 12 }}>
        <span className="muted">Add a step:</span>
        {stepKinds.map((k: StepKind) => (
          <button key={k} className="small" onClick={() => update({ ...draft, steps: [...draft.steps, withKind({}, k)] })}>
            + {kindLabels[k]}
          </button>
        ))}
      </div>
    </>
  );
}
