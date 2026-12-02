import { Link, useParams } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { api } from "../api/client";
import { useRun } from "../lib/useRun";
import { HumanDecision } from "../components/HumanDecision";
import { StepResultCard } from "../components/StepResultCard";
import { Badge, Loading, Problems } from "../components/ui";

/** A run, live: steps appear as they finish. */
export function RunPage() {
  const { id = "" } = useParams();
  const summary = useQuery({ queryKey: ["run", id], queryFn: () => api.run(id) });
  const { steps, result, human, error: streamError, done: isDone } = useRun(id);

  if (summary.isLoading) return <Loading />;
  if (summary.error) return <Problems error={summary.error} />;
  const run = summary.data!;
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
            <span>{steps.length} steps</span>
          </div>
        </div>
        <div className="actions">
          <Link className="button" to={`/scenarios/${run.scenario}`}>
            Edit scenario
          </Link>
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
