import { useEffect, useState } from "react";

/** The earliest of some times, in ms since the epoch; undefined if none is set. */
export function earliest(...times: (string | undefined)[]): number | undefined {
  const ms = times.map((t) => Date.parse(t ?? "")).filter((t) => t > 0);
  return ms.length > 0 ? Math.min(...ms) : undefined;
}

/** "4m 05s", "12s". */
export function formatLeft(ms: number): string {
  const s = Math.max(0, Math.ceil(ms / 1000));
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${String(s % 60).padStart(2, "0")}s`;
}

/** Milliseconds until a time, counting down each second. */
export function useCountdown(until: number | undefined): number | undefined {
  const [now, setNow] = useState(() => Date.now());
  useEffect(() => {
    if (until === undefined) return;
    setNow(Date.now());
    const t = setInterval(() => setNow(Date.now()), 1000);
    return () => clearInterval(t);
  }, [until]);
  return until === undefined ? undefined : Math.max(0, until - now);
}
