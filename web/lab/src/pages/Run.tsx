import { Link, useNavigate, useParams } from "react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useMe } from "../me";
import { api, type Run } from "../api/client";
import { plural, useTitle } from "../lib/text";
import { useRun } from "../lib/useRun";
import { CancelRun } from "../components/CancelRun";
import { HumanDecision } from "../components/HumanDecision";
import { StepResultCard } from "../components/StepResultCard";
import { Badge, Loading, Problems, RunBadge, RunError } from "../components/ui";

/** A run, live: steps appear as they finish. */
export function RunPage() {
  const { id = "" } = useParams();
  const summary = useQuery({ queryKey: ["run", id], queryFn: () => api.run(id) });
  const scenarios = useQuery({ queryKey: ["scenarios"], queryFn: api.scenarios, enabled: summary.data?.unsaved === true });
  useTitle(summary.data?.scenario ? `Run of ${summary.data.scenario}` : "Run");
  const { steps, result, human, error: streamError, done: isDone } = useRun(id);

  const me = useMe();
  const navigate = useNavigate();
  const again = useMutation({
    // Unsaved steps run as they were; a saved scenario, as it is now.
    mutationFn: (r: Run) => api.startRun({ ...(r.unsaved && r.scenarioSpec ? { scenarioSpec: r.scenarioSpec } : { scenario: r.scenario! }), setup: r.setup! }),
    onSuccess: (r) => navigate(`/runs/${r.id}`),
  });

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
              <RunBadge passed={result.passed} stopped={result.stopped} />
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
          {done ? (
            <button onClick={() => again.mutate(run)} disabled={!me.can.run || again.isPending}>
              ↻ Run again
            </button>
          ) : (
            <CancelRun key={id} id={id} />
          )}
          {(!run.unsaved || !scenarios.isLoading) && (
            <Link className="button" to={editLink}>
              Edit scenario
            </Link>
          )}
        </div>
      </div>
      {streamError && !done && <Problems error={streamError} />}
      <RunError error={result?.error} stopped={result?.stopped} />
      <Problems error={again.error} />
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
