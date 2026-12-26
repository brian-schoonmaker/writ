import { describe, expect, it } from "vitest";
import type { CallResult, StepResult } from "../api/client";
import { asScenario, finalStep, headline, tryName, tryScenario } from "./tryit";
import { earliest, formatLeft } from "./useCountdown";

const call = { setup: "s", agent: "bot", tool: "trigger_deploy", args: { id: "x" } };
const made = { call: { agent: "bot", tool: "trigger_deploy", args: { id: "x" } } };
const steps = (...calls: (CallResult | undefined)[]): StepResult[] => calls.map((c, index) => ({ index, ...(c ? { call: c } : {}) }));
const held: CallResult = { waiting: true, outcome: "waiting", decision: "approve" };

describe("trying a call", () => {
  it("names the scenario after the tool, within the rules for names", () => {
    expect(tryName("trigger_deploy")).toBe("try-trigger-deploy");
    expect(tryName("Files.Read__X_")).toBe("try-files-read-x");
    expect(tryName(`${"a".repeat(59)}_b`)).toBe(`try-${"a".repeat(59)}`);
  });

  it("calls anonymously without an agent, and lets a person decide if asked", () => {
    expect(tryScenario({ ...call, agent: "" }).steps).toEqual([{ call: { tool: "trigger_deploy", args: { id: "x" } } }, { human: { ifWaiting: true } }]);
  });

  it("tells how it ended from the last step that knows", () => {
    expect(finalStep(steps({ outcome: "ok" }, undefined))?.index).toBe(0);
    expect(finalStep(steps(held, { outcome: "ok" }))?.index).toBe(1);
    expect(headline({ outcome: "denied", decision: "deny" }).text).toBe("✗ Denied by policy");
    expect(headline({ outcome: "denied", decision: "approve", approver: "bob" }).text).toBe("✗ Denied by bob");
    expect(headline({ outcome: "denied", decision: "approve" }).text).toBe("✗ Nobody decided in time");
    expect(headline({ outcome: "ok", approver: "bob" })).toEqual({ tone: "pass", text: "✓ Approved by bob" });
  });
});

describe("saving it as a scenario", () => {
  const saved = (...calls: (CallResult | undefined)[]) => asScenario(call, steps(...calls))?.steps;

  it("expects what happened", () => {
    expect(saved({ outcome: "denied", decision: "deny" }, undefined)).toEqual([{ ...made, expect: { outcome: "denied", decision: "deny" } }]);
    // Policy never saw this one.
    expect(saved({ outcome: "rejected" }, undefined)).toEqual([{ ...made, expect: { outcome: "rejected" } }]);
  });

  it("repeats a person's decision, so nobody has to be there", () => {
    const waits = { ...made, expect: { waits: true, decision: "approve" } };
    expect(saved(held, { outcome: "ok", decision: "approve", approver: "bob" })).toEqual([waits, { approve: { by: "bob" }, expect: { outcome: "ok" } }]);
    expect(saved(held, { outcome: "denied", decision: "approve", approver: "bob" })).toEqual([waits, { deny: { by: "bob" }, expect: { outcome: "denied" } }]);
    expect(saved(held, { outcome: "denied", decision: "approve" })).toEqual([waits]);
    expect(saved(held)).toEqual([waits]);
  });

  it("has nothing to save when the call was never made", () => {
    expect(asScenario(call, [{ index: 0, error: "no such agent" }])).toBeNull();
    expect(asScenario(call, [])).toBeNull();
  });
});

it("counts down to whichever deadline comes first", () => {
  expect(earliest("2026-01-01T00:10:00Z", "2026-01-01T00:05:00Z", undefined)).toBe(Date.parse("2026-01-01T00:05:00Z"));
  expect(earliest(undefined, "0001-01-01T00:00:00Z")).toBeUndefined();
  expect([formatLeft(245_000), formatLeft(12_000), formatLeft(-5)]).toEqual(["4m 05s", "12s", "0s"]);
});
