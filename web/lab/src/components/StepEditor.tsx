import type { Expect, Step, Tool } from "../api/client";
import {
  decisions,
  kindLabels,
  outcomes,
  problems,
  relevantExpectations,
  stepKind,
  stepKinds,
  stepLabel,
  tamperColumns,
  withKind,
  type StepKind,
} from "../lib/steps";
import { exampleArgs } from "../lib/args";
import { AgentField, AgentOptions, ArgsField, ToolField, ToolSummary } from "./CallFields";
import { Field } from "./ui";

interface Props {
  step: Step;
  index: number;
  count: number;
  agents: string[];
  tools: Tool[];
  /** Names of earlier call steps (approve/deny can target one). */
  callSteps: string[];
  onChange: (s: Step) => void;
  /** The arguments' JSON error, "" once there is none. */
  onArgsError: (message: string) => void;
  onRemove: () => void;
  onMove: (delta: -1 | 1) => void;
}

function ExpectFields({ kind, expect, onChange }: { kind: StepKind; expect: Expect; onChange: (e: Expect) => void }) {
  const keys = relevantExpectations(kind);
  if (keys.length === 0) return null;
  const set = <K extends keyof Expect>(k: K, v: Expect[K] | undefined) => {
    const next = { ...expect };
    if (v === undefined || v === "") delete next[k];
    else next[k] = v;
    onChange(next);
  };
  const tri = (k: "waits" | "refused" | "auditOk", label: string) => (
    <Field label={label}>
      <select value={expect[k] === undefined ? "" : String(expect[k])} onChange={(e) => set(k, e.target.value === "" ? undefined : e.target.value === "true")}>
        <option value="">don't check</option>
        <option value="true">yes</option>
        <option value="false">no</option>
      </select>
    </Field>
  );
  const count = Object.keys(expect).length;
  return (
    <details className="expect" open>
      <summary>Expect {count > 0 ? `(${count})` : "(nothing checked)"}</summary>
      <div className="grid">
        {keys.includes("outcome") && (
          <Field label="Outcome">
            <select value={expect.outcome ?? ""} onChange={(e) => set("outcome", (e.target.value || undefined) as Expect["outcome"])}>
              <option value="">don't check</option>
              {outcomes.map((o) => (
                <option key={o}>{o}</option>
              ))}
            </select>
          </Field>
        )}
        {keys.includes("decision") && (
          <Field label="Policy decision">
            <select value={expect.decision ?? ""} onChange={(e) => set("decision", (e.target.value || undefined) as Expect["decision"])}>
              <option value="">don't check</option>
              {decisions.map((o) => (
                <option key={o}>{o}</option>
              ))}
            </select>
          </Field>
        )}
        {keys.includes("waits") && tri("waits", "Waits for approval")}
        {keys.includes("refused") && tri("refused", "Approver refused")}
        {keys.includes("auditOk") && tri("auditOk", "Audit verifies")}
        {keys.includes("problem") && (
          <Field label="Audit problem">
            <select value={expect.problem ?? ""} onChange={(e) => set("problem", (e.target.value || undefined) as Expect["problem"])}>
              <option value="">don't check</option>
              {problems.map((o) => (
                <option key={o}>{o}</option>
              ))}
            </select>
          </Field>
        )}
        {keys.includes("textContains") && (
          <Field label="Response contains">
            <input value={expect.textContains ?? ""} onChange={(e) => set("textContains", e.target.value)} />
          </Field>
        )}
        {keys.includes("refusedContains") && (
          <Field label="Refusal contains">
            <input value={expect.refusedContains ?? ""} onChange={(e) => set("refusedContains", e.target.value)} />
          </Field>
        )}
        {keys.includes("approver") && (
          <Field label="Approved/denied by">
            <input value={expect.approver ?? ""} onChange={(e) => set("approver", e.target.value)} />
          </Field>
        )}
      </div>
    </details>
  );
}

export function StepEditor({ step, index, count, agents, tools, callSteps, onChange, onArgsError, onRemove, onMove }: Props) {
  const kind = stepKind(step);
  const tool = tools.find((t) => t.name === step.call?.tool);
  return (
    <section className="card step-editor" aria-label={`Step ${index + 1}`} data-testid="step-editor">
      <div className="step-head">
        <div className="row">
          <span className="step-number">{index + 1}.</span>
          <select aria-label="Action" value={kind} onChange={(e) => onChange(withKind(step, e.target.value as StepKind))} style={{ width: "auto" }}>
            {stepKinds.map((k) => (
              <option key={k} value={k}>
                {kindLabels[k]}
              </option>
            ))}
          </select>
          <span className="muted">{stepLabel(step, index)}</span>
        </div>
        <div className="actions">
          <button className="small" onClick={() => onMove(-1)} disabled={index === 0} aria-label="Move up">
            ↑
          </button>
          <button className="small" onClick={() => onMove(1)} disabled={index === count - 1} aria-label="Move down">
            ↓
          </button>
          <button className="small danger" onClick={onRemove} aria-label="Remove step">
            Remove
          </button>
        </div>
      </div>

      <div className="grid">
        <Field label="Step name (optional)">
          <input value={step.name ?? ""} placeholder={stepLabel({ ...step, name: "" }, index)} onChange={(e) => onChange({ ...step, name: e.target.value })} />
        </Field>

        {step.call && (
          <>
            <AgentField agents={agents} value={step.call.agent ?? ""} onChange={(agent) => onChange({ ...step, call: { ...step.call!, agent } })} />
            <ToolField
              tools={tools}
              value={step.call.tool}
              onChange={(name) => onChange({ ...step, call: { ...step.call!, tool: name, args: exampleArgs(tools.find((t) => t.name === name)) } })}
            />
          </>
        )}

        {(step.approve || step.deny) && (
          <>
            <Field label={step.approve ? "Approver (signs in as)" : "Denied by (signs in as)"}>
              <input
                value={(step.approve ?? step.deny)!.by}
                onChange={(e) => onChange(step.approve ? { ...step, approve: { ...step.approve, by: e.target.value } } : { ...step, deny: { ...step.deny!, by: e.target.value } })}
              />
            </Field>
            <Field label="Comment">
              <input
                value={(step.approve ?? step.deny)!.comment ?? ""}
                onChange={(e) => {
                  const d = { ...(step.approve ?? step.deny)!, comment: e.target.value };
                  onChange(step.approve ? { ...step, approve: d } : { ...step, deny: d });
                }}
              />
            </Field>
            <Field label="Which waiting call">
              <select
                value={(step.approve ?? step.deny)!.step ?? ""}
                onChange={(e) => {
                  const d = { ...(step.approve ?? step.deny)! };
                  if (e.target.value) d.step = e.target.value;
                  else delete d.step;
                  onChange(step.approve ? { ...step, approve: d } : { ...step, deny: d });
                }}
              >
                <option value="">the latest one</option>
                {callSteps.map((n) => (
                  <option key={n}>{n}</option>
                ))}
              </select>
            </Field>
          </>
        )}

        {step.revoke && (
          <Field label="Agent">
            <select value={step.revoke.agent} onChange={(e) => onChange({ ...step, revoke: { agent: e.target.value } })}>
              <option value="">choose…</option>
              <AgentOptions agents={agents} chosen={step.revoke.agent} />
            </select>
          </Field>
        )}

        {step.tamper && (
          <>
            <Field label="Audit event (seq)">
              <input type="number" min={1} value={step.tamper.seq} onChange={(e) => onChange({ ...step, tamper: { ...step.tamper!, seq: Number(e.target.value) } })} />
            </Field>
            <Field label="Change">
              <select
                value={step.tamper.delete ? "__delete" : (Object.keys(step.tamper.set ?? {})[0] ?? "approver")}
                onChange={(e) =>
                  onChange({
                    ...step,
                    tamper: e.target.value === "__delete" ? { seq: step.tamper!.seq, delete: true } : { seq: step.tamper!.seq, set: { [e.target.value]: Object.values(step.tamper!.set ?? {})[0] ?? "" } },
                  })
                }
              >
                <option value="__delete">delete the event</option>
                {tamperColumns.map((c) => (
                  <option key={c} value={c}>
                    set {c}
                  </option>
                ))}
              </select>
            </Field>
            {!step.tamper.delete && (
              <Field label="To">
                <input
                  value={Object.values(step.tamper.set ?? {})[0] ?? ""}
                  onChange={(e) => onChange({ ...step, tamper: { seq: step.tamper!.seq, set: { [Object.keys(step.tamper!.set ?? { approver: "" })[0]!]: e.target.value } } })}
                />
              </Field>
            )}
          </>
        )}

        {step.human && (
          <>
            <Field label="Which waiting call">
              <select
                value={step.human.step ?? ""}
                onChange={(e) => {
                  const h = { ...step.human! };
                  if (e.target.value) h.step = e.target.value;
                  else delete h.step;
                  onChange({ ...step, human: h });
                }}
              >
                <option value="">the latest one</option>
                {callSteps.map((n) => (
                  <option key={n}>{n}</option>
                ))}
              </select>
            </Field>
            <Field label="Question for the person" hint="shown when the run pauses">
              <input value={step.human.prompt ?? ""} placeholder="Approve this deploy?" onChange={(e) => onChange({ ...step, human: { ...step.human!, prompt: e.target.value } })} />
            </Field>
            <Field label="If nothing is waiting">
              <select
                value={step.human.ifWaiting ? "skip" : ""}
                onChange={(e) => {
                  const { ifWaiting: _old, ...h } = step.human!;
                  onChange({ ...step, human: e.target.value ? { ...h, ifWaiting: true } : h });
                }}
              >
                <option value="">the step fails</option>
                <option value="skip">skip this step</option>
              </select>
            </Field>
            <Field label="Give up after" hint="default 10m">
              <input value={step.human.timeout ?? ""} placeholder="10m" onChange={(e) => onChange({ ...step, human: { ...step.human!, timeout: e.target.value } })} />
            </Field>
          </>
        )}

        {step.wait !== undefined && (
          <Field label="Duration" hint="e.g. 500ms, 2s">
            <input value={step.wait} onChange={(e) => onChange({ ...step, wait: e.target.value })} />
          </Field>
        )}
      </div>

      {step.call && (
        <>
          {tool && <ToolSummary tool={tool} />}
          <ArgsField key={step.call.tool} tool={tool} value={step.call.args ?? {}} onChange={(args) => onChange({ ...step, call: { ...step.call!, args } })} onError={onArgsError} />
        </>
      )}

      <ExpectFields kind={kind} expect={step.expect ?? {}} onChange={(e) => onChange({ ...step, expect: e })} />
    </section>
  );
}
