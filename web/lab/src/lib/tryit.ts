// One call, tried on its own: the scenario that makes it, how it ended in
// words, and the scenario that would check it ends that way again.
import type { CallResult, Scenario, Step, StepResult } from "../api/client";
import { decisions, outcomes } from "./steps";

export interface Try {
  setup: string;
  /** "" calls without a token. */
  agent: string;
  tool: string;
  args: Record<string, unknown>;
}

/** Router state that gives the scenario editor a draft to start from. */
export interface ScenarioDraftState {
  draft: Scenario;
}

function callStep(t: Try): Step {
  return { call: { ...(t.agent ? { agent: t.agent } : {}), tool: t.tool, args: t.args } };
}

/** A scenario name for a tool: names are short, lowercase, and dashed. */
export function tryName(tool: string): string {
  const slug = `try-${tool}`.toLowerCase().replace(/[^a-z0-9]+/g, "-").slice(0, 64);
  return slug.replace(/-+$/, "");
}

const scenario = (t: Try, steps: Step[]): Scenario => ({ apiVersion: "writ.dev/v1alpha1", kind: "Scenario", name: tryName(t.tool), setup: t.setup, steps });

/** Makes the call, and lets a person decide it if policy holds it. */
export const tryScenario = (t: Try): Scenario => scenario(t, [callStep(t), { human: { ifWaiting: true } }]);

/** The step that tells how the call ended: the last one that has it. */
export const finalStep = (steps: StepResult[]): StepResult | undefined => steps.findLast((s) => s.call) ?? steps.findLast((s) => s.error);

/** How a call ended, for people. */
export function headline(c: CallResult): { tone: "pass" | "block" | "wait"; text: string } {
  if (c.waiting) return { tone: "wait", text: "… Held for a person" };
  switch (c.outcome) {
    case "ok":
      return { tone: "pass", text: c.approver ? `✓ Approved by ${c.approver}` : "✓ Went through" };
    case "denied":
      if (c.decision !== "approve") return { tone: "block", text: "✗ Denied by policy" };
      return { tone: "block", text: c.approver ? `✗ Denied by ${c.approver}` : "✗ Nobody decided in time" };
    case "tool_error":
      return { tone: "block", text: "! Went through; the tool reported an error" };
    case "protocol_error":
      return { tone: "block", text: "! Not a call the server accepts" };
    case "unavailable":
      return { tone: "block", text: "! Couldn't reach the server" };
    case "unauthorized":
      return { tone: "block", text: "! The server refused Writ's credential" };
    case "rejected":
      return { tone: "block", text: "✗ The agent's token was refused" };
    default:
      return { tone: "block", text: c.outcome ?? "No outcome" };
  }
}

const oneOf = <T extends string>(known: readonly T[], v: string | undefined): T | undefined => known.find((k) => k === v);

/**
 * A scenario that expects what just happened, or null if the call never got
 * an answer. A person's decision becomes a step, so it runs unattended.
 */
export function asScenario(t: Try, results: StepResult[]): Scenario | null {
  const first = results[0]?.call;
  if (!first) return null;
  const outcome = (c: CallResult) => {
    const o = oneOf(outcomes, c.outcome);
    return o ? { outcome: o } : {};
  };
  if (!first.waiting) {
    const decision = oneOf(decisions, first.decision);
    return scenario(t, [{ ...callStep(t), expect: { ...outcome(first), ...(decision ? { decision } : {}) } }]);
  }
  const held: Step = { ...callStep(t), expect: { waits: true, decision: "approve" } };
  const end = finalStep(results)?.call;
  // Timed out or canceled: that it waits is all there is to check.
  if (!end?.approver) return scenario(t, [held]);
  const by = { by: end.approver };
  return scenario(t, [held, { ...(end.outcome === "denied" ? { deny: by } : { approve: by }), expect: outcome(end) }]);
}
