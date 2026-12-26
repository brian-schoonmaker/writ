import { useState } from "react";
import { Link, useNavigate } from "react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useMe } from "../me";
import { api } from "../api/client";
import { plural, useTitle } from "../lib/text";
import { Loading, Problems } from "../components/ui";

const tourSeen = "writ-lab-tour-dismissed";

/** Points newcomers at the tour, until they dismiss it. */
function TourBanner() {
  const [hidden, setHidden] = useState(() => {
    try {
      return localStorage.getItem(tourSeen) === "1";
    } catch {
      return false;
    }
  });
  if (hidden) return null;
  return (
    <div className="notice tour-banner">
      <span>
        New to Writ? <Link to="/tour">Take the 5-minute tour</Link>: seven stops, each run for real.
      </span>
      <button
        className="small"
        aria-label="Dismiss"
        onClick={() => {
          try {
            localStorage.setItem(tourSeen, "1");
          } catch {
            /* private mode: hide for now */
          }
          setHidden(true);
        }}
      >
        ×
      </button>
    </div>
  );
}

export function ScenariosPage() {
  useTitle("Scenarios");
  const navigate = useNavigate();
  const me = useMe();
  const list = useQuery({ queryKey: ["scenarios"], queryFn: api.scenarios });
  const run = useMutation({
    mutationFn: (name: string) => api.startRun({ scenario: name }),
    onSuccess: (r) => navigate(`/runs/${r.id}`),
  });

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Scenarios</h1>
          <p className="muted">
            Steps an agent and its approvers take, with what each should produce. Each run gets its own sandboxed
            gateway.
          </p>
        </div>
        {me.can.edit && (
          <Link className="button primary" to="/scenarios/new">
            New scenario
          </Link>
        )}
      </div>
      <TourBanner />
      {list.isLoading && <Loading />}
      <Problems error={list.error ?? run.error} />
      {list.data?.invalid.map((f) => (
        <div className="problems" key={f.file}>
          <strong>{f.file}</strong> doesn't load: {f.error}
        </div>
      ))}
      <div className="list">
        {list.data?.items.map(({ file, setupName, scenario }) => (
          <div className="card list-item" key={file} data-testid="scenario-item">
            <div>
              <Link className="title" to={`/scenarios/${scenario.name}`}>
                {scenario.name}
              </Link>
              {scenario.description && <p className="muted">{scenario.description}</p>}
              <div className="meta">
                <span>
                  setup {setupName ? <Link to={`/setups/${setupName}`}>{setupName}</Link> : <em>missing</em>}
                </span>
                <span>{plural(scenario.steps.length, "step")}</span>
                <span className="mono">{file}</span>
              </div>
            </div>
            {me.can.run && <button
              className="primary"
              onClick={() => run.mutate(scenario.name)}
              disabled={run.isPending || !setupName}
              aria-label={`Run ${scenario.name}`}
            >
              ▶ Run
            </button>}
          </div>
        ))}
      </div>
    </>
  );
}
