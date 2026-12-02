import { useEffect, useState } from "react";
import { followRun, type HumanPrompt, type Result, type StepResult } from "../api/client";

/** A run, live: its steps as they finish, what it's waiting on, its result. */
export function useRun(id: string | undefined) {
  const [steps, setSteps] = useState<StepResult[]>([]);
  const [result, setResult] = useState<Result | null>(null);
  const [human, setHuman] = useState<HumanPrompt | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    setSteps([]);
    setResult(null);
    setHuman(null);
    setError("");
    if (!id) return;
    return followRun(
      id,
      (s) => {
        setSteps((prev) => [...prev.filter((p) => p.index !== s.index), s].sort((a, b) => (a.index ?? 0) - (b.index ?? 0)));
        setHuman((h) => (h && h.step === s.index ? null : h));
      },
      (r) => {
        setResult(r);
        setSteps(r.steps ?? []);
        setHuman(null);
      },
      setError,
      setHuman,
    );
  }, [id]);

  return { steps, result, human, error, done: result !== null };
}
