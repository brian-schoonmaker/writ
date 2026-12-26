// Compares one scenario's runs against different setups, step by step.
// Pure, so it's unit-tested apart from the UI.
import type { Result, StepResult } from "../api/client";
import { plural } from "./text";

export interface Cell {
  /** pass | block | wait | skip | error: how it's colored. */
  tone: string;
  summary: string;
  detail?: string;
  /** What the comparison compares: cells with equal keys behaved the same. */
  key: string;
  /** The step couldn't run in this setup, which says nothing about policy. */
  skipped?: boolean;
}

export interface Row {
  index: number;
  name: string;
  cells: Cell[];
  /** Whether the setups that could run the step behaved differently. */
  differs: boolean;
}

const noAgent = "not an agent in the setup";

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

/** A run's cells. Steps its setup can't run are skipped, not differences. */
function cellsOf(r: Result | undefined, n: number): Cell[] {
  let lostCall = false; // an earlier call had no agent, so nothing waits
  return Array.from({ length: n }, (_, i) => {
    const s = r?.steps?.[i];
    if (!s && r?.error) return { tone: "skip", summary: "didn't start", key: "skipped", skipped: true };
    if (s?.error?.includes(noAgent)) {
      lostCall = true;
      return { tone: "skip", summary: "can't run here", detail: s.error, key: "skipped", skipped: true };
    }
    if (lostCall && s?.error?.includes("no call is waiting")) {
      return { tone: "skip", summary: "can't run here", detail: "the call it decides couldn't run", key: "skipped", skipped: true };
    }
    return cell(s);
  });
}

/** The comparison in a sentence, and what it leaves out. */
export function summarize(rows: Row[]): { heading: string; note?: string } {
  const differing = rows.filter((r) => r.differs).length;
  const partial = rows.filter((r) => r.cells.some((c) => c.skipped)).length;
  const compared = rows.filter((r) => r.cells.filter((c) => !c.skipped).length > 1).length;
  const note = partial > 0 ? { note: `${plural(partial, "step")} couldn't run in every setup. That isn't counted as a difference.` } : {};
  if (compared === 0) return { heading: "Nothing to compare", ...note };
  if (differing > 0) return { heading: `${differing} of ${plural(rows.length, "step")} ${differing === 1 ? "behaves" : "behave"} differently`, ...note };
  return { heading: partial > 0 ? "No differences where the steps could run" : "Every step behaves the same", ...note };
}

/** One row per step, a cell per run, and whether the runs differ there. */
export function compareRows(results: (Result | undefined)[]): Row[] {
  const n = Math.max(0, ...results.map((r) => r?.steps?.length ?? 0));
  const columns = results.map((r) => cellsOf(r, n));
  const rows: Row[] = [];
  for (let i = 0; i < n; i++) {
    const name = results.map((r) => r?.steps?.[i]?.name).find(Boolean) ?? `step ${i + 1}`;
    const cells = columns.map((c) => c[i]!);
    rows.push({ index: i, name, cells, differs: new Set(cells.filter((c) => !c.skipped).map((c) => c.key)).size > 1 });
  }
  return rows;
}
