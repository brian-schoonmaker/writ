import { cloneElement, useId, type ReactElement, type ReactNode } from "react";
import { ApiError } from "../api/client";
import { formatWords, parseWords, useTextDraft } from "../lib/useTextDraft";

/** A status pill: passed, failed, error, running, or a tool class. */
export function Badge({ tone, children }: { tone?: string; children: ReactNode }) {
  return <span className={`badge ${tone ?? ""}`}>{children}</span>;
}

const statusTone: Record<string, string> = { passed: "pass", failed: "block", error: "block", running: "wait" };

export function StatusBadge({ status }: { status: string }) {
  const label = status === "passed" ? "✓ passed" : status === "failed" ? "✗ failed" : status === "error" ? "! error" : status;
  return <Badge tone={statusTone[status] ?? ""}>{label}</Badge>;
}

/** How a run ended. */
export function RunBadge({ passed, stopped }: { passed?: boolean | undefined; stopped?: boolean | undefined }) {
  if (stopped) return <Badge>■ stopped</Badge>;
  return <Badge tone={passed ? "pass" : "block"}>{passed ? "✓ passed" : "✗ failed"}</Badge>;
}

/** Why a run ended early: it never started, or it was stopped. */
export function RunError({ error, stopped }: { error?: string | undefined; stopped?: boolean | undefined }) {
  if (!error) return null;
  return stopped ? <p className="notice">This run was {error}.</p> : <Problems error={error} title="The run couldn't start" />;
}

/** Shows an error, with each problem of an invalid file. */
export function Problems({ error, title }: { error: unknown; title?: string }) {
  if (!error) return null;
  const problems = error instanceof ApiError ? error.problems : [];
  const message = error instanceof Error ? error.message : typeof error === "string" ? error : JSON.stringify(error);
  return (
    <div className="problems" role="alert">
      <strong>{title ?? (message === "invalid" ? "Not valid yet" : message)}</strong>
      {title && message !== "invalid" && <div className="problem-detail">{message}</div>}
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

/** What an editor's draft gets wrong, and what is probably a mistake. */
export function DraftNotes({ problems, warnings }: { problems: string[]; warnings: string[] }) {
  return (
    <>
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
      {warnings.length > 0 && (
        <div className="notice warn" role="status">
          <strong>Probably a mistake</strong>
          <ul>
            {warnings.map((w) => (
              <li key={w}>{w}</li>
            ))}
          </ul>
        </div>
      )}
    </>
  );
}

export function Loading() {
  return (
    <p className="muted" role="status">
      <span className="spinner" aria-hidden="true" /> Loading…
    </p>
  );
}

/** A list of words (scopes, emails, environments), separated by spaces. */
export function WordsInput({ value, onChange, ...rest }: { value: string[]; onChange: (v: string[]) => void; id?: string; placeholder?: string; "aria-describedby"?: string }) {
  const { text, edit } = useTextDraft(value, formatWords, parseWords, onChange);
  return <input {...rest} value={text} onChange={(e) => edit(e.target.value)} />;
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
