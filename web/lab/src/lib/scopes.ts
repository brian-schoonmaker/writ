import type { Agent, Setup, Upstream } from "../api/client";
import { getIn, setIn, type Data } from "./policy";

/** Whether calls that get through reach an actual server. */
export const isReal = (u: Upstream): boolean => u.kind === "server" || u.kind === "url";

/** The name an upstream goes by in scopes and policy settings. */
export function upstreamName(u: Upstream): string {
  if (u.kind === "render-sim") return "render";
  return isReal(u) ? u.name || "upstream" : u.kind;
}

/** Whether a setup's runs may change things on a real server. */
export const allowsWrites = (s: Setup): boolean => isReal(s.upstream) && getIn(s.policy?.data as Data | undefined, ["upstreams", upstreamName(s.upstream), "mode"]) === "readwrite";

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

/** Agents with their scopes for one upstream moved to another, levels kept. */
export function moveScopes(agents: Agent[], from: string, to: string): Agent[] {
  return agents.map((a) => ({
    ...a,
    scopes: a.scopes.map((s) => (s.startsWith(`${from}:`) ? `${to}:${s.slice(from.length + 1)}` : s)),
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
