// Turns a call's result into the path it took through Writ: identity,
// resolving its target, policy, approval, the upstream, and the audit log.
// Pure, so it's unit-tested apart from the UI.
import type { CallResult, Span, StepResult } from "../api/client";

export type StageStatus = "pass" | "block" | "wait" | "skip";

export interface Stage {
  id: "identity" | "resolve" | "policy" | "approval" | "upstream" | "audit";
  title: string;
  status: StageStatus;
  summary: string;
  details: string[];
  durationMs?: number;
}

const deniedPrefix = "writ: denied by policy: ";

/** The span named exactly, or starting with, name. */
function span(spans: Span[] | undefined, name: string): Span | undefined {
  return spans?.find((s) => s.name === name || s.name?.startsWith(name + " "));
}

// A resolved target (policy.Resource): {type, id, name, environmentId, resolved, error}.
function resourceLabel(r: Record<string, unknown>): string {
  const name = (r["name"] || r["id"]) as string | undefined;
  const env = r["environmentId"] as string | undefined;
  const err = r["error"] as string | undefined;
  if (err) return `${name ?? "target"}: ${err}`;
  return env ? `${name} in ${env}` : (name ?? JSON.stringify(r));
}

/** The stages of a call, or null if the step made no call. */
export function pipeline(step: StepResult): Stage[] | null {
  const c: CallResult | undefined = step.call;
  if (!c) return null;
  const ev = c.event;
  const spans = c.spans;
  const outcome = c.outcome ?? "";
  const stages: Stage[] = [];

  // Identity
  if (outcome === "rejected") {
    stages.push({
      id: "identity",
      title: "Identity",
      status: "block",
      summary: `${c.agent ?? "agent"}'s token was refused`,
      details: [c.text ?? `HTTP ${c.httpStatus}`, "Revoked, expired, or foreign tokens never reach policy."],
    });
    return stages;
  }
  const who = c.agent ? (ev?.onBehalfOf ? `${c.agent} for ${ev.onBehalfOf}` : c.agent) : "anonymous";
  stages.push({
    id: "identity",
    title: "Identity",
    status: "pass",
    summary: who,
    details: c.agent
      ? [`Verified Writ token${ev?.tokenId ? ` ${ev.tokenId}` : ""}`]
      : ["No token: policy decides whether anonymous calls are allowed."],
  });

  // Resolve
  const resources = (ev?.resources ?? []) as Record<string, unknown>[];
  const rs = span(spans, "writ.resolve");
  stages.push({
    id: "resolve",
    title: "Target",
    status: resources.length > 0 || rs ? "pass" : c.waiting ? "wait" : "skip",
    summary:
      resources.length > 0
        ? resources.map(resourceLabel).join(", ")
        : rs
          ? "no specific target"
          : c.waiting
            ? "shown when the call finishes"
            : "not looked up",
    details: resources.length > 0 ? ["Writ looked up what the call would touch, so policy can judge it."] : [],
    ...(rs?.durationMs !== undefined ? { durationMs: rs.durationMs } : {}),
  });

  // Policy
  const ps = span(spans, "writ.policy");
  const reasons = ps?.attributes?.["writ.policy.reasons"] || "";
  const decision = c.decision ?? "";
  const policy: Stage = {
    id: "policy",
    title: "Policy",
    status: "skip",
    summary: "not evaluated",
    details: [],
    ...(ps?.durationMs !== undefined ? { durationMs: ps.durationMs } : {}),
  };
  if (ev?.class) policy.details.push(`Tool class: ${ev.class}`);
  if (decision === "allow") {
    policy.status = "pass";
    policy.summary = "allowed";
  } else if (decision === "deny") {
    policy.status = "block";
    const text = c.text ?? "";
    policy.summary = "denied";
    policy.details.unshift(text.startsWith(deniedPrefix) ? text.slice(deniedPrefix.length) : reasons || text);
  } else if (decision === "approve") {
    policy.status = "wait";
    policy.summary = "needs a human";
    if (reasons) policy.details.unshift(reasons);
  } else if (outcome === "protocol_error") {
    policy.summary = "unknown tool";
    policy.details.push("The upstream doesn't have this tool; nothing was forwarded.");
  }
  if (ev?.policyRevision) policy.details.push(`Bundle revision ${ev.policyRevision}`);
  stages.push(policy);

  // Approval
  const as = span(spans, "writ.approval");
  const approval: Stage = {
    id: "approval",
    title: "Approval",
    status: "skip",
    summary: "not needed",
    details: [],
    ...(as?.durationMs !== undefined ? { durationMs: as.durationMs } : {}),
  };
  if (decision === "approve") {
    if (c.waiting) {
      approval.status = "wait";
      approval.summary = "waiting for an approver";
    } else if (c.approver && outcome !== "denied") {
      approval.status = "pass";
      approval.summary = `approved by ${c.approver}`;
    } else if (c.approver) {
      approval.status = "block";
      approval.summary = `denied by ${c.approver}`;
    } else {
      approval.status = "block";
      approval.summary = "timed out";
    }
    if (c.approvalId) approval.details.push(`Request ${c.approvalId}`);
    if (step.refused?.length) approval.details.push(...step.refused.map((r) => `Refused: ${r}`));
  }
  stages.push(approval);

  // Upstream
  const us = span(spans, "upstream tools/call");
  const reached = ["ok", "tool_error", "unavailable", "unauthorized"].includes(outcome);
  const upstream: Stage = {
    id: "upstream",
    title: "Upstream",
    status: reached ? (outcome === "ok" ? "pass" : "block") : c.waiting ? "wait" : "skip",
    summary: reached ? (outcome === "ok" ? "called" : outcome.replace("_", " ")) : c.waiting ? "held" : "not called",
    details: reached && c.text ? [c.text.length > 120 ? c.text.slice(0, 119) + "…" : c.text] : [],
    ...(us?.durationMs !== undefined ? { durationMs: us.durationMs } : {}),
  };
  stages.push(upstream);

  // Audit
  stages.push({
    id: "audit",
    title: "Audit",
    status: ev ? "pass" : c.waiting ? "wait" : "skip",
    summary: ev ? (ev.seq ? `sealed #${ev.seq}` : `recorded #${ev.id}`) : c.waiting ? "sealed when it finishes" : "no record",
    details: ev
      ? [`Outcome ${ev.outcome}`, ...(ev.traceId ? [`Trace ${ev.traceId}`] : []), ...(ev.decisionId ? [`Decision ${ev.decisionId}`] : [])]
      : [],
  });
  return stages;
}

/** Spans laid out for a waterfall: offset and width as fractions of the root. */
export function waterfall(spans: Span[] | undefined): { span: Span; depth: number; left: number; width: number }[] {
  if (!spans || spans.length === 0) return [];
  const start = (s: Span) => Date.parse(s.start ?? "");
  const t0 = Math.min(...spans.map(start));
  const t1 = Math.max(...spans.map((s) => start(s) + (s.durationMs ?? 0)));
  const total = Math.max(t1 - t0, 0.001);
  const byId = new Map(spans.map((s) => [s.spanId, s]));
  const depth = (s: Span): number => {
    let d = 0;
    let p = s.parentId ? byId.get(s.parentId) : undefined;
    while (p && d < 10) {
      d++;
      p = p.parentId ? byId.get(p.parentId) : undefined;
    }
    return d;
  };
  return spans.map((s) => ({
    span: s,
    depth: depth(s),
    left: (start(s) - t0) / total,
    width: Math.max((s.durationMs ?? 0) / total, 0.005),
  }));
}
