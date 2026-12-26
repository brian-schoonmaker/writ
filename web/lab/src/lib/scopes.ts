import type { Agent, Setup } from "../api/client";

/** The name an upstream kind goes by in scopes and policy settings. */
export const upstreamName = (kind: Setup["upstream"]["kind"]): string => (kind === "render-sim" ? "render" : kind);

/** Agents with their scopes for one upstream moved to another, levels kept. */
export function moveScopes(agents: Agent[], from: string, to: string): Agent[] {
  return agents.map((a) => ({
    ...a,
    scopes: a.scopes.map((s) => (s.startsWith(`${from}:`) ? `${to}:${s.slice(from.length + 1)}` : s)),
  }));
}
