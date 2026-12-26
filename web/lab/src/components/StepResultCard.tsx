import type { ReactNode } from "react";
import type { StepResult } from "../api/client";
import { pipeline, waterfall, type Stage } from "../lib/pipeline";
import { StatusBadge } from "./ui";

const stageIcon: Record<Stage["status"], string> = { pass: "✓", block: "✗", wait: "…", skip: "–" };

/** The path a call took through Writ, one tile per stage. */
export function Pipeline({ stages }: { stages: Stage[] }) {
  return (
    <ol className="pipeline" aria-label="The call's path through Writ">
      {stages.map((s) => (
        <li key={s.id} className={`stage ${s.status}`} data-stage={s.id} data-status={s.status}>
          <div className="stage-title">
            <span className="stage-name">
              <span aria-hidden="true">{stageIcon[s.status]}</span> {s.title}
            </span>
            {s.durationMs !== undefined && <span>{s.durationMs.toFixed(1)} ms</span>}
          </div>
          <div className="stage-summary">{s.summary}</div>
          {s.details.length > 0 && (
            <ul>
              {s.details.map((d, i) => (
                <li key={i}>{d}</li>
              ))}
            </ul>
          )}
        </li>
      ))}
    </ol>
  );
}

function Waterfall({ step }: { step: StepResult }) {
  const rows = waterfall(step.call?.spans);
  if (rows.length === 0) return null;
  return (
    <details>
      <summary className="muted">Trace ({rows.length} spans)</summary>
      <div className="waterfall" role="list">
        {rows.map(({ span, depth, left, width }) => (
          <div className="wf-row" role="listitem" key={span.spanId}>
            <span className="wf-name mono" style={{ paddingLeft: depth * 12 }} title={span.name}>
              {span.name}
            </span>
            <span className="wf-track">
              <span
                className={`wf-bar ${span.status === "error" ? "error" : ""}`}
                style={{ left: `${left * 100}%`, width: `${width * 100}%` }}
              />
            </span>
            <span className="mono muted">{(span.durationMs ?? 0).toFixed(2)} ms</span>
          </div>
        ))}
      </div>
    </details>
  );
}

/**
 * One finished step: status, its path through Writ, checks, and details. A
 * call made on its own, with nothing to check, gets a badge that says how it
 * ended instead of a step number and status.
 */
export function StepResultCard({ step, badge }: { step: StepResult; badge?: ReactNode }) {
  const stages = pipeline(step);
  const checks = step.checks ?? [];
  const audit = step.audit;
  return (
    <article className={`card step-result ${badge ? "" : (step.status ?? "")}`} data-testid="step-result">
      <div className="step-head">
        <h3>
          {badge ? (
            `${step.call?.agent || "anonymous"} calls ${step.call?.tool}`
          ) : (
            <>
              <span className="step-number">{(step.index ?? 0) + 1}.</span> {step.name}
            </>
          )}
        </h3>
        <div className="actions">
          <span className="muted mono">{step.durationMs} ms</span>
          {badge ?? <StatusBadge status={step.status ?? ""} />}
        </div>
      </div>
      {step.error && <div className="problems">{step.error}</div>}
      {stages && <Pipeline stages={stages} />}
      {step.kind !== "call" && step.refused && step.refused.length > 0 && (
        <div className="notice">
          The approver policy refused this person:
          <ul>
            {step.refused.map((r) => (
              <li key={r}>{r}</li>
            ))}
          </ul>
        </div>
      )}
      {audit && (
        <div className={`notice`}>
          {audit.ok ? (
            <>✓ Audit log verified: {audit.sealed} sealed events, chain intact{audit.signed ? ", signatures valid" : ""}.</>
          ) : (
            <>
              ✗ Audit log failed verification:
              <ul>
                {(audit.problems ?? []).map((p, i) => (
                  <li key={i}>
                    seq {p.seq}: <strong>{p.kind}</strong> — {p.detail}
                  </li>
                ))}
              </ul>
            </>
          )}
        </div>
      )}
      {checks.length > 0 && (
        <table className="checks">
          <thead>
            <tr>
              <th>Expected</th>
              <th>Want</th>
              <th>Got</th>
            </tr>
          </thead>
          <tbody>
            {checks.map((c, i) => (
              <tr key={i}>
                <td>{c.what}</td>
                <td className="mono">{c.want}</td>
                <td className={`mono ${c.ok ? "ok" : "bad"}`}>
                  {c.ok ? "✓ " : "✗ "}
                  {c.got}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {step.call?.text && (
        <details>
          <summary className="muted">What the agent got back</summary>
          <pre className="response">{step.call.text}</pre>
        </details>
      )}
      <Waterfall step={step} />
    </article>
  );
}
