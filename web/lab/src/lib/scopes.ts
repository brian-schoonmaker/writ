import type { Agent, Setup, Tool, Upstream } from "../api/client";
import { getIn, setIn, type Data } from "./policy";

/** Whether calls that get through reach an actual server. */
export const isReal = (u: Upstream): boolean => u.kind === "server" || u.kind === "url";

/** The name an upstream goes by in scopes and policy settings. */
export function upstreamName(u: Upstream): string {
  if (u.kind === "render-sim") return "render";
  return isReal(u) ? u.name || "upstream" : u.kind;
}

/** Whether a setup's runs may change things on a real server. */
export const allowsWrites = (s: Setup): boolean => isReal(s.upstream) && getIn(s.policy?.data, ["upstreams", upstreamName(s.upstream), "mode"]) === "readwrite";

/** What to call an upstream in lists. */
export function upstreamLabel(u: Upstream): string {
  if (u.kind === "server") return u.name ?? "server";
  if (u.kind !== "url") return u.kind;
  try {
    return new URL(u.url ?? "").host;
  } catch {
    return "url";
  }
}

/** Whether two setups stand in front of the same upstream. */
export const sameUpstream = (a: Upstream, b: Upstream): boolean => a.kind === b.kind && (a.url ?? "") === (b.url ?? "") && (a.kind !== "server" || a.name === b.name);

/** Agents with their scopes for one upstream moved to another; what they allow there is kept. */
export function moveScopes(agents: Agent[], from: string, to: string): Agent[] {
  return agents.map((a) => ({
    ...a,
    scopes: a.scopes.map((s) => (s.startsWith(`${from}:`) || s.startsWith(`${from}/`) ? to + s.slice(from.length) : s)),
  }));
}

/**
 * Policy changes for one upstream moved to another. Its mode (read-only or
 * not) moves only with keepMode: it was chosen for a particular server.
 */
export function movePolicy(data: Data, from: string, to: string, keepMode: boolean): Data {
  let out = keepMode ? data : setIn(data, ["upstreams", from, "mode"], undefined);
  if (from === to) return out;
  for (const section of ["upstreams", "approvers"]) {
    const v = getIn(out, [section, from]);
    if (v === undefined) continue;
    out = setIn(setIn(out, [section, from], undefined), [section, to], v);
  }
  return out;
}

export type ToolClass = "read" | "write" | "destructive";

/** The upstream as its server describes itself: without the setup's word on what tools do. */
export function asServerSays(u: Upstream): Upstream {
  const { toolClasses: _ours, ...rest } = u;
  return rest;
}

/** Tools as the server describes them, with the setup's word on what they do. */
export const withClasses = (tools: Tool[], u: Upstream): Tool[] => tools.map((t) => ({ ...t, class: (t.name && u.toolClasses?.[t.name]) || t.class }));

/** u with a tool's class set, or left to the server (undefined). */
export function setToolClass(u: Upstream, tool: string, c: ToolClass | undefined): Upstream {
  const { [tool]: _old, ...others } = u.toolClasses ?? {};
  const toolClasses = c ? { ...others, [tool]: c } : others;
  return Object.keys(toolClasses).length > 0 ? { ...asServerSays(u), toolClasses } : asServerSays(u);
}

const levels: Record<string, number> = { read: 1, write: 2, destructive: 3 };

/** Whether calling a tool c lets through more than what its server calls it would. */
export const loosens = (c: string, serverSays: string | undefined): boolean => (levels[c] ?? 0) < (levels[serverSays ?? ""] ?? 0);
