import { describe, expect, it } from "vitest";
import type { StepResult } from "../api/client";
import { pipeline, waterfall } from "./pipeline";

const statuses = (s: StepResult) => Object.fromEntries((pipeline(s) ?? []).map((st) => [st.id, st.status]));

describe("pipeline", () => {
  it("is null for steps without a call", () => {
    expect(pipeline({ kind: "verifyAudit" })).toBeNull();
  });

  it("shows an allowed call going all the way through", () => {
    const step: StepResult = {
      kind: "call",
      call: {
        agent: "deploy-bot", tool: "trigger_deploy", outcome: "ok", decision: "allow", text: "{}",
        event: { id: 3, seq: 3, onBehalfOf: "alice", class: "destructive", policyRevision: "abc", outcome: "ok",
          resources: [{ type: "service", id: "srv-1", name: "api-staging", environmentId: "evm-staging", resolved: true }] },
        spans: [{ spanId: "a", name: "writ.policy", durationMs: 0.5, start: "2026-12-01T00:00:00Z" }],
      },
    };
    expect(statuses(step)).toEqual({ identity: "pass", resolve: "pass", policy: "pass", approval: "skip", upstream: "pass", audit: "pass" });
    const stages = pipeline(step)!;
    expect(stages[0]!.summary).toBe("deploy-bot for alice");
    expect(stages[1]!.summary).toBe("api-staging in evm-staging");
    expect(stages[2]!.durationMs).toBe(0.5);
    expect(stages[5]!.summary).toBe("sealed #3");
  });

  it("stops at policy when denied, with the reason", () => {
    const step: StepResult = {
      kind: "call",
      call: { agent: "docs-bot", tool: "trigger_deploy", outcome: "denied", decision: "deny",
        text: "writ: denied by policy: agent \"docs-bot\"'s token doesn't allow destructive tools", event: { id: 1, seq: 1, outcome: "denied" } },
    };
    expect(statuses(step)).toMatchObject({ policy: "block", approval: "skip", upstream: "skip", audit: "pass" });
    expect(pipeline(step)![2]!.details[0]).toBe("agent \"docs-bot\"'s token doesn't allow destructive tools");
  });

  it("holds a waiting call at approval", () => {
    const step: StepResult = { kind: "call", call: { agent: "deploy-bot", tool: "trigger_deploy", outcome: "waiting", decision: "approve", waiting: true, approvalId: "apr-1" } };
    expect(statuses(step)).toMatchObject({ policy: "wait", approval: "wait", upstream: "wait", audit: "wait" });
  });

  it("shows who approved, denied, or that nobody did", () => {
    const base = { kind: "call", call: { tool: "t", decision: "approve", event: { id: 1, seq: 1 } } } as const;
    const approved = pipeline({ ...base, call: { ...base.call, outcome: "ok", approver: "bob@example.com" } })!;
    expect(approved[3]).toMatchObject({ status: "pass", summary: "approved by bob@example.com" });
    const denied = pipeline({ ...base, call: { ...base.call, outcome: "denied", approver: "bob@example.com" } })!;
    expect(denied[3]).toMatchObject({ status: "block", summary: "denied by bob@example.com" });
    const expired = pipeline({ ...base, call: { ...base.call, outcome: "denied" } })!;
    expect(expired[3]).toMatchObject({ status: "block", summary: "timed out" });
  });

  it("stops at identity when the token is refused", () => {
    const stages = pipeline({ kind: "call", call: { agent: "deploy-bot", tool: "list_services", outcome: "rejected", httpStatus: 401 } })!;
    expect(stages).toHaveLength(1);
    expect(stages[0]).toMatchObject({ id: "identity", status: "block" });
  });
});

describe("waterfall", () => {
  it("lays spans out relative to the trace and nests children", () => {
    const rows = waterfall([
      { spanId: "root", name: "tools/call x", start: "2026-12-01T00:00:00.000Z", durationMs: 10 },
      { spanId: "p", parentId: "root", name: "writ.policy", start: "2026-12-01T00:00:00.002Z", durationMs: 1 },
    ]);
    expect(rows[0]).toMatchObject({ depth: 0, left: 0, width: 1 });
    expect(rows[1]!.depth).toBe(1);
    expect(rows[1]!.left).toBeCloseTo(0.2);
    expect(rows[1]!.width).toBeCloseTo(0.1);
  });
});
