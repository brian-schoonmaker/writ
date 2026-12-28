import type { Expect, Step } from "../api/client";

export const stepKinds = ["call", "approve", "deny", "human", "revoke", "verifyAudit", "tamper", "wait"] as const;
export type StepKind = (typeof stepKinds)[number];

export const kindLabels: Record<StepKind, string> = {
  call: "Call a tool",
  approve: "Approve",
  deny: "Deny",
  human: "A person decides (in the console)",
  revoke: "Revoke a token",
  verifyAudit: "Verify the audit log",
  tamper: "Tamper with the audit log",
  wait: "Wait",
};

/** Which action a step has (the first set). */
export function stepKind(s: Step): StepKind {
  for (const k of stepKinds) if (s[k] !== undefined) return k;
  return "call";
}

/** A new step of a kind, keeping its name and expectations. */
export function withKind(s: Step, kind: StepKind): Step {
  const out: Step = {};
  if (s.name) out.name = s.name;
  switch (kind) {
    case "call":
      out.call = { tool: "" };
      break;
    case "approve":
      out.approve = { by: "bob@example.com" };
      break;
    case "deny":
      out.deny = { by: "bob@example.com" };
      break;
    case "revoke":
      out.revoke = { agent: "" };
      break;
    case "verifyAudit":
      out.verifyAudit = {};
      break;
    case "tamper":
      out.tamper = { seq: 1, set: { approver: "mallory@example.net" } };
      break;
    case "wait":
      out.wait = "1s";
      break;
    case "human":
      out.human = {};
      break;
  }
  const keep = relevantExpectations(kind);
  const exp = Object.fromEntries(Object.entries(s.expect ?? {}).filter(([k]) => keep.includes(k as keyof Expect)));
  if (Object.keys(exp).length > 0) out.expect = exp;
  return out;
}

/** The expectations that mean something for a kind of step. */
export function relevantExpectations(kind: StepKind): (keyof Expect)[] {
  switch (kind) {
    case "call":
      return ["outcome", "decision", "waits", "textContains", "approver"];
    case "approve":
    case "deny":
      return ["refused", "refusedContains", "outcome", "textContains", "approver"];
    case "human":
      return ["outcome", "textContains", "approver"];
    case "verifyAudit":
      return ["auditOk", "problem"];
    default:
      return [];
  }
}

/** How results name a step (mirrors the engine's labels). */
export function stepLabel(s: Step, i: number): string {
  if (s.name) return s.name;
  if (s.call) return `${s.call.agent || "anonymous"} calls ${s.call.tool || "…"}`;
  if (s.approve) return `${s.approve.by} approves`;
  if (s.deny) return `${s.deny.by} denies`;
  if (s.revoke) return `revoke ${s.revoke.agent}'s token`;
  if (s.verifyAudit) return "verify the audit log";
  if (s.tamper) return `tamper with audit event seq ${s.tamper.seq}`;
  if (s.wait) return `wait ${s.wait}`;
  if (s.human) return "a person decides";
  return `step ${i + 1}`;
}

/** Drops empty expectation fields, and the expect block if nothing's left. */
export function cleanStep(s: Step): Step {
  const out: Step = { ...s };
  if (out.expect) {
    const e = Object.fromEntries(Object.entries(out.expect).filter(([, v]) => v !== undefined && v !== "")) as Expect;
    if (Object.keys(e).length === 0) delete out.expect;
    else out.expect = e;
  }
  if (out.name === "") delete out.name;
  if (out.human) {
    const h = Object.fromEntries(Object.entries(out.human).filter(([, v]) => v !== "")) as NonNullable<Step["human"]>;
    out.human = h;
  }
  if (out.call && out.call.agent === "") {
    const { agent: _agent, ...rest } = out.call;
    out.call = rest;
  }
  return out;
}

export const outcomes = ["ok", "denied", "tool_error", "protocol_error", "unavailable", "unauthorized", "rejected"] as const;
export const decisions = ["allow", "deny", "approve"] as const;
export const problems = ["changed", "missing", "signature", "truncated", "unverified"] as const;
export const tamperColumns = ["agent", "on_behalf_of", "tool", "args", "outcome", "error", "approver", "approval_id", "decision_id"];
