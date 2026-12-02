import { describe, expect, it } from "vitest";
import type { Result } from "../api/client";
import { cell, compareRows } from "./compare";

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
});
