import { useEffect, useEffectEvent } from "react";
import type { Tool } from "../api/client";
import { argWarnings, params, startValue, type Param } from "../lib/args";
import { plural } from "../lib/text";
import { formatJson, parseJsonObject, useTextDraft } from "../lib/useTextDraft";
import { Badge, Field } from "./ui";

// The parts of a tool call, wherever one is written: a scenario's step, or
// the Try it page.

/** The setup's agents as options, and the chosen one if the setup lacks it. */
export function AgentOptions({ agents, chosen }: { agents: string[]; chosen: string }) {
  return (
    <>
      {chosen && !agents.includes(chosen) && <option value={chosen}>{chosen} (not in this setup)</option>}
      {agents.map((a) => (
        <option key={a}>{a}</option>
      ))}
    </>
  );
}

/** Who calls: an agent of the setup, or nobody in particular. */
export function AgentField({ agents, value, onChange, hint }: { agents: string[]; value: string; onChange: (agent: string) => void; hint?: string }) {
  return (
    <Field label="As agent" {...(hint ? { hint } : {})}>
      <select value={value} onChange={(e) => onChange(e.target.value)}>
        <option value="">anonymous (no token)</option>
        <AgentOptions agents={agents} chosen={value} />
      </select>
    </Field>
  );
}

/** The upstream's tools, grouped by what they do. */
export function ToolField({ tools, value, onChange }: { tools: Tool[]; value: string; onChange: (tool: string) => void }) {
  return (
    <Field label="Tool">
      <select value={value} onChange={(e) => onChange(e.target.value)}>
        <option value="">choose a tool…</option>
        {value && !tools.some((t) => t.name === value) && (
          <option value={value}>
            {value}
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
  );
}

function ParamRow({ param: p, onAdd }: { param: Param; onAdd?: () => void }) {
  return (
    <li className="param">
      <div className="param-head">
        <code>{p.name}</code>
        <span className="muted">
          {p.label}
          {p.required && <strong> required</strong>}
        </span>
        {onAdd && (
          <button className="small" onClick={onAdd} aria-label={`Add ${p.name}`}>
            + Add
          </button>
        )}
      </div>
      {p.description && <div className="hint">{p.description}</div>}
      {p.options.length > 0 && <div className="hint">One of: {p.options.map(String).join(", ")}</div>}
      {p.default !== undefined && <div className="hint">Default: {JSON.stringify(p.default)}</div>}
    </li>
  );
}

/**
 * A call's arguments as JSON, with what the tool takes beside them. Text that
 * doesn't parse is reported, not sent; arguments the tool would probably
 * refuse are only pointed out.
 */
export function ArgsField({
  tool,
  value,
  onChange,
  onError,
  open = false,
}: {
  tool: Tool | undefined;
  value: Record<string, unknown>;
  onChange: (v: Record<string, unknown>) => void;
  /** The text's JSON error, "" once there is none. */
  onError: (message: string) => void;
  /** Whether the parameters start unfolded. */
  open?: boolean;
}) {
  const { text, error, edit } = useTextDraft(value, formatJson, parseJsonObject, onChange);
  const report = useEffectEvent(onError);
  useEffect(() => {
    if (!error) return;
    report(error);
    return () => report(""); // fixed, or the field is gone
  }, [error]);
  const known = params(tool);
  const warnings = error ? [] : argWarnings(tool, value);
  const required = known.filter((p) => p.required).length;
  return (
    <>
      <Field label="Arguments (JSON)" {...(error ? { hint: `Not valid JSON: ${error}` } : {})}>
        <textarea className="mono" rows={Math.min(12, text.split("\n").length + 1)} value={text} aria-invalid={error !== ""} onChange={(e) => edit(e.target.value)} />
      </Field>
      {warnings.length > 0 && (
        <p className="warn-hint" role="status">
          The server may refuse this: {warnings.join("; ")}.
        </p>
      )}
      {tool && known.length === 0 && <p className="muted">{tool.name} takes no arguments.</p>}
      {known.length > 0 && (
        <details open={open}>
          <summary className="muted">
            What it takes ({plural(known.length, "parameter")}, {required} required)
          </summary>
          <ul className="params" aria-label="Parameters">
            {known.map((p) => (
              <ParamRow key={p.name} param={p} {...(p.name in value || error ? {} : { onAdd: () => onChange({ ...value, [p.name]: startValue(p) }) })} />
            ))}
          </ul>
        </details>
      )}
    </>
  );
}

/** What a tool does, in a line. */
export function ToolSummary({ tool }: { tool: Tool }) {
  return (
    <p className="muted">
      <Badge tone={tool.class}>{tool.class}</Badge> {tool.description?.split("\n")[0]}
    </p>
  );
}
