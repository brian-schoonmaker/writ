import { useEffect } from "react";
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
import { formatJson, parseJsonObject, useTextDraft } from "../lib/useTextDraft";
import { Badge, Field } from "./ui";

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

/** Example arguments for a tool: its required parameters, empty. */
export function exampleArgs(tool: Tool | undefined): Record<string, unknown> {
  const schema = tool?.inputSchema as { required?: string[]; properties?: Record<string, { type?: string }> } | undefined;
  const out: Record<string, unknown> = {};
  for (const r of schema?.required ?? []) {
    const t = schema?.properties?.[r]?.type;
    out[r] = t === "number" || t === "integer" ? 0 : t === "boolean" ? false : "";
  }
  return out;
}

/** A JSON object field. Text that doesn't parse is reported, not sent. */
function JsonObjectField({
  value,
  onChange,
  onError,
  label,
}: {
  value: Record<string, unknown>;
  onChange: (v: Record<string, unknown>) => void;
  onError: (message: string) => void;
  label: string;
}) {
  const { text, error, edit } = useTextDraft(value, formatJson, parseJsonObject, onChange);
  useEffect(() => {
    if (!error) return;
    onError(error);
    return () => onError(""); // fixed, or the field is gone
  }, [error]);
  return (
    <Field label={label} {...(error ? { hint: `Not valid JSON: ${error}` } : {})}>
      <textarea className="mono" rows={Math.min(8, text.split("\n").length + 1)} value={text} aria-invalid={error !== ""} onChange={(e) => edit(e.target.value)} />
    </Field>
  );
}

/** The setup's agents as options, and the chosen one if the setup lacks it. */
function AgentOptions({ agents, chosen }: { agents: string[]; chosen: string }) {
  return (
    <>
      {chosen && !agents.includes(chosen) && <option value={chosen}>{chosen} (not in this setup)</option>}
      {agents.map((a) => (
        <option key={a}>{a}</option>
      ))}
    </>
  );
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
            <Field label="As agent">
              <select value={step.call.agent ?? ""} onChange={(e) => onChange({ ...step, call: { ...step.call!, agent: e.target.value } })}>
                <option value="">anonymous (no token)</option>
                <AgentOptions agents={agents} chosen={step.call.agent ?? ""} />
              </select>
            </Field>
            <Field label="Tool">
              <select
                value={step.call.tool}
                onChange={(e) => {
                  const t = tools.find((x) => x.name === e.target.value);
                  onChange({ ...step, call: { ...step.call!, tool: e.target.value, args: exampleArgs(t) } });
                }}
              >
                <option value="">choose a tool…</option>
                {step.call.tool && !tools.some((t) => t.name === step.call!.tool) && (
                  <option value={step.call.tool}>
                    {step.call.tool}
                    {tools.length > 0 && " (not on this upstream)"}
                  </option>
                )}
                {(["read", "write", "destructive", "unknown"] as const).map((cls) => {
                  const group = tools.filter((t) => t.class === cls);
                  return group.length === 0 ? null : (
                    <optgroup key={cls} label={cls}>
                      {group.map((t) => (
                        <option key={t.name} value={t.name}>
                          {t.name}
                        </option>
                      ))}
                    </optgroup>
                  );
                })}
              </select>
            </Field>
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
          {tool && (
            <p className="muted">
              <Badge tone={tool.class}>{tool.class}</Badge> {tool.description?.split("\n")[0]}
            </p>
          )}
          <JsonObjectField label="Arguments (JSON)" value={step.call.args ?? {}} onChange={(args) => onChange({ ...step, call: { ...step.call!, args } })} onError={onArgsError} />
        </>
      )}

      <ExpectFields kind={kind} expect={step.expect ?? {}} onChange={(e) => onChange({ ...step, expect: e })} />
    </section>
  );
}
