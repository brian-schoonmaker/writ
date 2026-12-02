import { describe, expect, it } from "vitest";
import { cleanStep, stepKind, stepLabel, withKind } from "./steps";

describe("steps", () => {
  it("names steps like the engine does", () => {
    expect(stepLabel({ call: { tool: "list_services" } }, 0)).toBe("anonymous calls list_services");
    expect(stepLabel({ approve: { by: "bob@example.com" } }, 1)).toBe("bob@example.com approves");
    expect(stepLabel({ name: "mine", wait: "1s" }, 2)).toBe("mine");
  });

  it("changes a step's kind, keeping only expectations that still apply", () => {
    const s = withKind({ name: "x", call: { tool: "t" }, expect: { outcome: "ok", decision: "allow" } }, "approve");
    expect(stepKind(s)).toBe("approve");
    expect(s).toEqual({ name: "x", approve: { by: "bob@example.com" }, expect: { outcome: "ok" } });
    expect(withKind(s, "verifyAudit")).toEqual({ name: "x", verifyAudit: {} });
  });

  it("drops empty fields before saving", () => {
    expect(cleanStep({ name: "", call: { agent: "", tool: "t" }, expect: { textContains: "" } })).toEqual({ call: { tool: "t" } });
  });
});
