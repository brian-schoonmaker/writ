import { useState } from "react";
import { applyEdit, describe, getIn, isOverridden, settingGroups, upstreamsOf, type Data, type Setting } from "../lib/policy";
import { Badge, WordsInput } from "./ui";

interface Props {
  /** The setup's overrides (policy.data). */
  data: Data;
  /** Writ's default settings. */
  defaults: Data;
  /** The name the setup's upstream goes by in policy. */
  upstream: string;
  onChange: (d: Data) => void;
}

function Control({ setting, value, onChange, id }: { setting: Setting; value: unknown; onChange: (v: unknown) => void; id: string }) {
  const [draftKey, setDraftKey] = useState("");
  switch (setting.kind) {
    case "bool":
      return (
        <select id={id} value={value === true ? "true" : "false"} onChange={(e) => onChange(e.target.value === "true")}>
          <option value="true">allowed</option>
          <option value="false">denied</option>
        </select>
      );
    case "enum":
      return (
        <select id={id} value={(value as string) ?? ""} onChange={(e) => onChange(e.target.value)}>
          {value === undefined && <option value="">not set</option>}
          {setting.options!.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
      );
    case "choice": {
      // Setups can hold combinations the list doesn't offer; show them as is.
      const now = JSON.stringify(value ?? []);
      return (
        <select id={id} value={now} onChange={(e) => onChange(e.target.value === "[]" ? undefined : JSON.parse(e.target.value))}>
          {!setting.options!.some((o) => o.value === now) && <option value={now}>{describe(value)}</option>}
          {setting.options!.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
      );
    }
    case "number":
      return (
        <input
          id={id}
          type="number"
          min={1}
          value={(value as number | undefined) ?? ""}
          onChange={(e) => onChange(e.target.value === "" ? undefined : Number(e.target.value))}
        />
      );
    case "list":
      return <WordsInput id={id} value={(value as string[] | undefined) ?? []} placeholder="none, or several with spaces between" onChange={onChange} />;
    case "map": {
      const m = (value as Record<string, string> | undefined) ?? {};
      return (
        <div className="map-editor" id={id}>
          {Object.entries(m).map(([k, v]) => (
            <div className="row" key={k}>
              <code>{k}</code>
              <span aria-hidden="true">→</span>
              <input aria-label={`${setting.label}: ${k}`} value={v} onChange={(e) => onChange({ ...m, [k]: e.target.value })} />
              <button
                className="small danger"
                aria-label={`Remove ${k}`}
                onClick={() => {
                  const { [k]: _gone, ...rest } = m;
                  onChange(rest);
                }}
              >
                ×
              </button>
            </div>
          ))}
          <div className="row">
            <input aria-label={`New ${setting.label} ID`} placeholder="new ID" value={draftKey} onChange={(e) => setDraftKey(e.target.value)} />
            <button
              className="small"
              disabled={!draftKey || draftKey in m}
              onClick={() => {
                onChange({ ...m, [draftKey]: "" });
                setDraftKey("");
              }}
            >
              + Add
            </button>
          </div>
        </div>
      );
    }
  }
}

/** Every policy setting, next to its default, with what the setup changed. */
export function PolicyEditor({ data, defaults, upstream, onChange }: Props) {
  const groups = settingGroups(upstreamsOf(defaults, upstream));
  const changed = (s: Setting) => isOverridden(data, s.path);
  return (
    <div className="policy-editor">
      {groups.map((g, gi) => {
        const n = g.settings.filter(changed).length;
        return (
          <details key={g.id} className="card policy-group" open={gi < 2 || n > 0} data-testid={`policy-${g.id}`}>
            <summary>
              <strong>{g.id === "general" ? g.title : `Upstream “${g.title}”`}</strong>
              {n > 0 && <Badge tone="wait">{n} changed</Badge>}
            </summary>
            <div className="policy-rows">
              {g.settings.map((s) => {
                const id = `policy-${s.path.join("-")}`;
                const effective = getIn(data, s.path) ?? getIn(defaults, s.path);
                return (
                  <div className={`policy-row ${changed(s) ? "changed" : ""}`} key={id}>
                    <div>
                      <label className="field-label" htmlFor={id}>
                        {s.label}
                      </label>
                      <div className="hint">{s.help}</div>
                    </div>
                    <Control id={id} setting={s} value={effective} onChange={(v) => onChange(applyEdit(data, defaults, s.path, v))} />
                    <div className="policy-default">
                      {changed(s) ? (
                        <>
                          <Badge tone="wait">changed</Badge>
                          <button className="small" onClick={() => onChange(applyEdit(data, defaults, s.path, getIn(defaults, s.path)))} aria-label={`Reset ${s.label}`}>
                            Reset
                          </button>
                          <div className="hint">default: {describe(getIn(defaults, s.path))}</div>
                        </>
                      ) : (
                        <span className="hint">default</span>
                      )}
                    </div>
                  </div>
                );
              })}
            </div>
          </details>
        );
      })}
    </div>
  );
}
