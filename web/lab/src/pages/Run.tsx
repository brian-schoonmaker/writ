import { Link, useParams } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { api } from "../api/client";
import { plural, useTitle } from "../lib/text";
import { useRun } from "../lib/useRun";
import { HumanDecision } from "../components/HumanDecision";
import { StepResultCard } from "../components/StepResultCard";
import { Badge, Loading, Problems } from "../components/ui";

/** A run, live: steps appear as they finish. */
export function RunPage() {
  const { id = "" } = useParams();
  const summary = useQuery({ queryKey: ["run", id], queryFn: () => api.run(id) });
  const scenarios = useQuery({ queryKey: ["scenarios"], queryFn: api.scenarios, enabled: summary.data?.unsaved === true });
  useTitle(summary.data?.scenario ? `Run of ${summary.data.scenario}` : "Run");
  const { steps, result, human, error: streamError, done: isDone } = useRun(id);

  if (summary.isLoading) return <Loading />;
  if (summary.error) return <Problems error={summary.error} />;
  const run = summary.data!;
  // A run of unsaved edits is edited from the steps it used.
  const saved = scenarios.data?.items.some((s) => s.scenario.name === run.scenario);
  const editLink = run.unsaved ? `/scenarios/${saved ? run.scenario : "new"}?run=${id}` : `/scenarios/${run.scenario}`;
  const done = isDone && result !== null;

  return (
    <>
      <div className="page-head">
        <div>
          <p className="muted">
            <Link to="/runs">Runs</Link> / {id}
          </p>
          <h1 className="run-head">
            {run.scenario}{" "}
            {done ? (
              <Badge tone={result.passed ? "pass" : "block"}>{result.passed ? "✓ passed" : "✗ failed"}</Badge>
            ) : (
              <Badge tone="wait">
                <span className="spinner" aria-hidden="true" /> running
              </Badge>
            )}
          </h1>
          <div className="meta">
            <span>
              setup <Link to={`/setups/${run.setup}`}>{run.setup}</Link>
            </span>
            {result?.policyRevision && <span>policy {result.policyRevision}</span>}
            {done && <span>{result.durationMs} ms</span>}
            <span>{plural(steps.length, "step")}</span>
            {run.unsaved && <Badge>unsaved edits</Badge>}
          </div>
        </div>
        <div className="actions">
          {(!run.unsaved || !scenarios.isLoading) && (
            <Link className="button" to={editLink}>
              Edit scenario
            </Link>
          )}
        </div>
      </div>
      {streamError && !done && <Problems error={streamError} />}
      {result?.error && <Problems error={result.error} title="The run couldn't start" />}
      <div className="list" aria-live="polite">
        {steps.map((s) => (
          <StepResultCard key={s.index} step={s} />
        ))}
        {human && !done && <HumanDecision key={human.step} runId={id} prompt={human} />}
        {!done && !human && (
          <p className="muted" role="status">
            <span className="spinner" aria-hidden="true" /> Running…
          </p>
        )}
      </div>
    </>
  );
}
