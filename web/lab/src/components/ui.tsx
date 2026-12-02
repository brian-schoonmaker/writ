import { cloneElement, useId, type ReactElement, type ReactNode } from "react";
import { ApiError } from "../api/client";

/** A status pill: passed, failed, error, running, or a tool class. */
export function Badge({ tone, children }: { tone?: string; children: ReactNode }) {
  return <span className={`badge ${tone ?? ""}`}>{children}</span>;
}

const statusTone: Record<string, string> = { passed: "pass", failed: "block", error: "block", running: "wait" };

export function StatusBadge({ status }: { status: string }) {
  const label = status === "passed" ? "✓ passed" : status === "failed" ? "✗ failed" : status === "error" ? "! error" : status;
  return <Badge tone={statusTone[status] ?? ""}>{label}</Badge>;
}

/** Shows an error, with each problem of an invalid file. */
export function Problems({ error, title }: { error: unknown; title?: string }) {
  if (!error) return null;
  const problems = error instanceof ApiError ? error.problems : [];
  const message = error instanceof Error ? error.message : String(error);
  return (
    <div className="problems" role="alert">
      <strong>{title ?? (message === "invalid" ? "Not valid yet" : message)}</strong>
      {problems.length > 0 && (
        <ul>
          {problems.map((p) => (
            <li key={p}>{p}</li>
          ))}
        </ul>
      )}
    </div>
  );
}

export function Loading() {
  return (
    <p className="muted" role="status">
      <span className="spinner" aria-hidden="true" /> Loading…
    </p>
  );
}

/** A labelled control: the label points at the control (for/id), so the
 * control's accessible name is exactly the label, and the hint describes it. */
export function Field({ label, children, hint }: { label: string; children: ReactElement<{ id?: string; "aria-describedby"?: string }>; hint?: string }) {
  const id = useId();
  const control = cloneElement(children, { id, ...(hint ? { "aria-describedby": `${id}-hint` } : {}) });
  return (
    <div className="field-wrap">
      <label className="field-label" htmlFor={id}>
        {label}
      </label>
      {control}
      {hint && (
        <small className="hint" id={`${id}-hint`}>
          {hint}
        </small>
      )}
    </div>
  );
}
