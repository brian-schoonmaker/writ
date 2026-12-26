import { useState } from "react";
import { Link, useNavigate, useParams } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { api } from "../api/client";
import { HumanDecision } from "../components/HumanDecision";
import { StepResultCard } from "../components/StepResultCard";
import { Badge, Problems } from "../components/ui";
import { tour, type TourStop } from "../lib/tour";
import { useTitle } from "../lib/text";
import { useRun } from "../lib/useRun";
import { useMe } from "../me";
import { Comparison } from "./Compare";

function LiveRun({ id }: { id: string }) {
  const { steps, result, human } = useRun(id);
  return (
    <div className="list" aria-live="polite">
      {steps.map((s) => (
        <StepResultCard key={s.index} step={s} />
      ))}
      {result?.error && <Problems error={result.error} title="The run couldn't start" />}
      {human && !result && <HumanDecision key={human.step} runId={id} prompt={human} />}
      {result ? (
        <p>
          <Badge tone={result.passed ? "pass" : "block"}>{result.passed ? "✓ passed" : "✗ failed"}</Badge>{" "}
          <Link to={`/runs/${id}`}>Open this run</Link>
        </p>
      ) : (
        !human && (
          <p className="muted" role="status">
            <span className="spinner" aria-hidden="true" /> Running…
          </p>
        )
      )}
    </div>
  );
}

function Missing({ stop }: { stop: TourStop }) {
  const scenarios = useQuery({ queryKey: ["scenarios"], queryFn: api.scenarios });
  const setups = useQuery({ queryKey: ["setups"], queryFn: api.setups });
  if (!scenarios.data || !setups.data) return null;
  const missing = [
    ...(stop.needs?.scenarios ?? []).filter((n) => !scenarios.data.items.some((s) => s.scenario.name === n)).map((n) => `scenario ${n}`),
    ...(stop.needs?.setups ?? []).filter((n) => !setups.data.items.some((s) => s.setup.name === n)).map((n) => `setup ${n}`),
  ];
  if (missing.length === 0) return null;
  return <div className="problems">This stop needs the repository's examples ({missing.join(", ")}). Start the lab on scenarios/ to follow it.</div>;
}

/** The guided tour: one idea per stop, run for real. */
export function TourPage() {
  const { n = "1" } = useParams();
  const i = Math.min(Math.max(Number(n) || 1, 1), tour.length) - 1;
  const stop = tour[i]!;
  useTitle(`Tour: ${stop.title}`);
  const navigate = useNavigate();
  const me = useMe();
  const [runId, setRunId] = useState<{ stop: string; id: string } | null>(null);
  const [compareIds, setCompareIds] = useState<{ stop: string; ids: string[] } | null>(null);
  const [error, setError] = useState<unknown>(null);
  const [busy, setBusy] = useState(false);

  const go = (to: number) => {
    setError(null);
    navigate(`/tour/${to + 1}`);
  };
  const start = async () => {
    setBusy(true);
    setError(null);
    try {
      if (stop.run) {
        const { label: _label, ...req } = stop.run;
        const r = await api.startRun(req);
        setRunId({ stop: stop.id, id: r.id ?? "" });
      } else if (stop.compare) {
        const ids = [];
        for (const setup of stop.compare.setups) ids.push((await api.startRun({ scenario: stop.compare.scenario, setup })).id ?? "");
        setCompareIds({ stop: stop.id, ids });
      }
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="tour">
      <nav className="tour-steps" aria-label="Tour stops">
        {tour.map((s, j) => (
          <Link key={s.id} to={`/tour/${j + 1}`} className={j === i ? "current" : j < i ? "seen" : ""} aria-current={j === i ? "step" : undefined}>
            <span className="tour-n">{j + 1}</span> {s.title}
          </Link>
        ))}
      </nav>
      <article className="card tour-stop">
        <p className="muted">
          Stop {i + 1} of {tour.length}
        </p>
        <h1>{stop.title}</h1>
        {stop.body.map((p, j) => (
          <p key={j}>{p}</p>
        ))}
        {i === 0 && (
          <ol className="pipeline tour-path" aria-label="The path every call takes">
            {["Identity", "Target", "Policy", "Approval", "Upstream", "Audit"].map((t) => (
              <li key={t} className="stage pass">
                <div className="stage-summary">{t}</div>
              </li>
            ))}
          </ol>
        )}
        <Missing stop={stop} />
        {(stop.run || stop.compare) && (
          <div className="actions" style={{ margin: "12px 0" }}>
            <button className="primary" onClick={start} disabled={busy || !me.can.run}>
              ▶ {stop.run?.label ?? "Compare"}
            </button>
            {!me.can.run && <span className="muted">Running needs an operator (you may view).</span>}
          </div>
        )}
        {stop.lookFor && (
          <div className="notice">
            <strong>Look for</strong>
            <ul>
              {stop.lookFor.map((l) => (
                <li key={l}>{l}</li>
              ))}
            </ul>
          </div>
        )}
        <Problems error={error} />
        <div className="actions tour-nav">
          <button onClick={() => go(i - 1)} disabled={i === 0}>
            ← Back
          </button>
          {i < tour.length - 1 ? (
            <button className="primary" onClick={() => go(i + 1)}>
              Next: {tour[i + 1]!.title} →
            </button>
          ) : (
            <Link className="button primary" to="/scenarios/new">
              New scenario →
            </Link>
          )}
        </div>
      </article>
      {runId?.stop === stop.id && <LiveRun key={runId.id} id={runId.id} />}
      {compareIds?.stop === stop.id && <Comparison key={compareIds.ids.join(",")} runIds={compareIds.ids} />}
    </div>
  );
}
