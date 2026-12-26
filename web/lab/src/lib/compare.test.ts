import { describe, expect, it } from "vitest";
import type { Result } from "../api/client";
import { cell, compareRows, summarize } from "./compare";

const run = (steps: Result["steps"]): Result => ({ passed: true, steps });

describe("compare", () => {
  it("summarizes a call by decision, outcome, and approver", () => {
    expect(cell({ kind: "call", call: { tool: "t", decision: "deny", outcome: "denied", text: "writ: denied by policy: protected" } })).toMatchObject({
      tone: "block",
      summary: "deny → denied",
      detail: "denied by policy: protected",
    });
    expect(cell({ kind: "approve", call: { tool: "t", decision: "approve", outcome: "ok", approver: "bob@example.com" } }).summary).toBe(
      "approve → ok by bob@example.com",
    );
    expect(cell(undefined)).toMatchObject({ summary: "—", key: "missing" });
  });

  it("marks the steps where setups behave differently", () => {
    const deny = run([
      { index: 0, name: "list", kind: "call", call: { tool: "list_services", decision: "allow", outcome: "ok" } },
      { index: 1, name: "deploy", kind: "call", call: { tool: "trigger_deploy", decision: "deny", outcome: "denied" } },
    ]);
    const allow = run([
      { index: 0, name: "list", kind: "call", call: { tool: "list_services", decision: "allow", outcome: "ok" } },
      { index: 1, name: "deploy", kind: "call", call: { tool: "trigger_deploy", decision: "allow", outcome: "ok" } },
      { index: 2, name: "verify", kind: "verifyAudit", audit: { ok: true, sealed: 2 } },
    ]);
    const rows = compareRows([deny, allow]);
    expect(rows.map((r) => [r.name, r.differs])).toEqual([
      ["list", false],
      ["deploy", true],
      ["verify", true],
    ]);
    expect(rows[2]!.cells[0]!.summary).toBe("—");
  });

  it("treats a still-running run as missing steps", () => {
    expect(compareRows([undefined, run([{ index: 0, name: "a", kind: "wait", status: "passed" }])])[0]!.differs).toBe(true);
  });

  const call = (index: number, name: string, decision: string, outcome: string) => ({ index, name, kind: "call" as const, call: { tool: "t", decision, outcome } });
  const noAgent = (index: number, name: string) => ({ index, name, kind: "call" as const, status: "error" as const, error: 'agent "docs-bot": not an agent in the setup' });

  it("doesn't count an agent the setup lacks as a difference", () => {
    const rows = compareRows([
      run([call(0, "read", "allow", "ok"), call(1, "deploy", "allow", "ok")]),
      run([noAgent(0, "read"), call(1, "deploy", "deny", "denied")]),
    ]);
    expect(rows.map((r) => r.differs)).toEqual([false, true]);
    expect(rows[0]!.cells[1]).toMatchObject({ summary: "can't run here", skipped: true });
    expect(summarize(rows)).toEqual({ heading: "1 of 2 steps behaves differently", note: "1 step couldn't run in every setup. That isn't counted as a difference." });
  });

  it("still finds a difference between the setups that have the agent", () => {
    const rows = compareRows([run([noAgent(0, "a")]), run([call(0, "a", "allow", "ok")]), run([call(0, "a", "deny", "denied")])]);
    expect(rows[0]!.differs).toBe(true);
  });

  it("skips decisions on a call that couldn't run, but not other failures to decide", () => {
    const nothing = { index: 1, name: "bob approves", kind: "approve" as const, status: "error" as const, error: "no call is waiting" };
    const approved = { index: 1, name: "bob approves", kind: "approve" as const, call: { tool: "t", decision: "approve", outcome: "ok", approver: "bob" } };
    expect(compareRows([run([noAgent(0, "a"), nothing]), run([call(0, "a", "approve", "waiting"), approved])])[1]!.differs).toBe(false);
    expect(compareRows([run([call(0, "a", "deny", "denied"), nothing]), run([call(0, "a", "approve", "waiting"), approved])])[1]!.differs).toBe(true);
  });

  it("leaves out runs that couldn't start", () => {
    const rows = compareRows([run([call(0, "a", "allow", "ok")]), { passed: false, steps: [], error: "start setup x: boom" }]);
    expect(rows[0]).toMatchObject({ differs: false });
    expect(summarize(rows).heading).toBe("Nothing to compare");
  });
});
