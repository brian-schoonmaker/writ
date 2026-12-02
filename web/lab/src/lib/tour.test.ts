import { readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, it } from "vitest";
import { tour } from "./tour";

// The tour runs the repository's examples; make sure it only names ones
// that exist.
const dir = join(import.meta.dirname, "../../../../scenarios");
const names = (sub: string, kind: string) =>
  readdirSync(join(dir, sub))
    .filter((f) => f.endsWith(".yaml"))
    .map((f) => readFileSync(join(dir, sub, f), "utf8"))
    .filter((y) => y.includes(`kind: ${kind}`))
    .map((y) => /^name: (.+)$/m.exec(y)?.[1]);

describe("tour", () => {
  it("has unique stops, each explained", () => {
    expect(new Set(tour.map((s) => s.id)).size).toBe(tour.length);
    for (const s of tour) {
      expect(s.title).not.toBe("");
      expect(s.body.length).toBeGreaterThan(0);
    }
  });

  it("only uses scenarios and setups the repository has", () => {
    const scenarios = names("", "Scenario");
    const setups = names("setups", "Setup");
    for (const s of tour) {
      for (const n of [...(s.needs?.scenarios ?? []), ...(s.run?.scenario ? [s.run.scenario] : []), ...(s.compare ? [s.compare.scenario] : [])]) {
        expect(scenarios, `stop ${s.id}`).toContain(n);
      }
      for (const n of [...(s.needs?.setups ?? []), ...(s.run?.setup ? [s.run.setup] : []), ...(s.compare?.setups ?? [])]) {
        expect(setups, `stop ${s.id}`).toContain(n);
      }
    }
  });
});
