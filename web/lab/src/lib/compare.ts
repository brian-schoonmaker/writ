// Compares one scenario's runs against different setups, step by step.
// Pure, so it's unit-tested apart from the UI.
import type { Result, StepResult } from "../api/client";

export interface Cell {
  /** pass | block | wait | skip | error: how it's colored. */
  tone: string;
  summary: string;
  detail?: string;
  /** What the comparison compares: cells with equal keys behaved the same. */
  key: string;
}

export interface Row {
  index: number;
  name: string;
  cells: Cell[];
  differs: boolean;
}

const outcomeTone = (o: string) => (o === "ok" ? "pass" : o === "waiting" ? "wait" : "block");

/** What one step did, as a comparable cell. */
export function cell(s: StepResult | undefined): Cell {
  if (!s) return { tone: "skip", summary: "—", key: "missing" };
  if (s.error) return { tone: "block", summary: "error", detail: s.error, key: `error:${s.error}` };
  const c = s.call;
  if (c) {
    const outcome = c.outcome ?? "";
    const parts = [c.decision ? `${c.decision} → ${outcome}` : outcome];
    if (c.approver) parts.push(`by ${c.approver}`);
    return {
      tone: outcomeTone(outcome),
      summary: parts.join(" "),
      ...(outcome !== "ok" && c.text ? { detail: c.text.replace(/^writ: /, "") } : {}),
      key: `call:${c.decision ?? ""}:${outcome}:${c.approver ?? ""}`,
    };
  }
  if (s.refused && s.refused.length > 0) {
    return { tone: "block", summary: "refused", detail: s.refused.join("; "), key: `refused:${s.refused.join("|")}` };
  }
  if (s.audit) {
    const kinds = (s.audit.problems ?? []).map((p) => p.kind).join(", ");
    return s.audit.ok
      ? { tone: "pass", summary: `verified (${s.audit.sealed} events)`, key: `audit:ok:${s.audit.sealed}` }
      : { tone: "block", summary: `failed: ${kinds}`, key: `audit:${kinds}` };
  }
  return { tone: s.status === "passed" ? "pass" : "skip", summary: s.kind ?? "done", key: `${s.kind}:${s.status}` };
}

/** One row per step, a cell per run, and whether the runs differ there. */
export function compareRows(results: (Result | undefined)[]): Row[] {
  const n = Math.max(0, ...results.map((r) => r?.steps?.length ?? 0));
  const rows: Row[] = [];
  for (let i = 0; i < n; i++) {
    const steps = results.map((r) => r?.steps?.[i]);
    const name = steps.find((s) => s?.name)?.name ?? `step ${i + 1}`;
    const cells = steps.map(cell);
    rows.push({ index: i, name, cells, differs: new Set(cells.map((c) => c.key)).size > 1 });
  }
  return rows;
}
