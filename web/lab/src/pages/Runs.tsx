import { Link } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { api } from "../api/client";
import { plural, useTitle } from "../lib/text";
import { Badge, Loading, Problems } from "../components/ui";

export function RunsPage() {
  useTitle("Runs");
  const runs = useQuery({ queryKey: ["runs"], queryFn: api.runs, refetchInterval: 2000 });
  return (
    <>
      <div className="page-head">
        <div>
          <h1>Runs</h1>
          <p className="muted">The last 100 runs since the lab started.</p>
        </div>
      </div>
      {runs.isLoading && <Loading />}
      <Problems error={runs.error} />
      {runs.data && runs.data.runs.length === 0 && (
        <p className="empty">
          No runs yet. <Link to="/scenarios">Run a scenario</Link>.
        </p>
      )}
      <div className="list">
        {runs.data?.runs.map((r) => (
          <div className="card list-item" key={r.id}>
            <div>
              <Link className="title" to={`/runs/${r.id}`}>
                {r.scenario}
              </Link>
              <div className="meta">
                <span>setup {r.setup}</span>
                <span>{new Date(r.started ?? "").toLocaleTimeString()}</span>
                <span>{plural(r.stepCount ?? 0, "step")}</span>
                {r.unsaved && <Badge>unsaved edits</Badge>}
                {r.durationMs !== undefined && <span>{r.durationMs} ms</span>}
              </div>
            </div>
            {r.status === "running" ? (
              <Badge tone="wait">running</Badge>
            ) : (
              <Badge tone={r.passed ? "pass" : "block"}>{r.passed ? "✓ passed" : "✗ failed"}</Badge>
            )}
          </div>
        ))}
      </div>
    </>
  );
}
