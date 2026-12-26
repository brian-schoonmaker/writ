import { useEffect, useMemo, useState } from "react";
import { Link, useSearchParams } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { useMe } from "../me";
import { api, followRun, type Result } from "../api/client";
import { compareRows, summarize } from "../lib/compare";
import { sameUpstream, upstreamLabel } from "../lib/scopes";
import { useTitle } from "../lib/text";
import { Badge, Field, Loading, Problems } from "../components/ui";

/** The lab runs at most 8 scenarios at once. */
const maxSetups = 8;

/**
 * One scenario against several setups: which steps behave differently?
 * The URL holds the scenario and the runs, so a comparison can be shared.
 */
export function ComparePage() {
  const [params, setParams] = useSearchParams();
  const me = useMe();
  useTitle("Compare setups");
  const scenarioName = params.get("scenario") ?? "";
  const runIds = (params.get("runs") ?? "").split(",").filter(Boolean);

  const scenarios = useQuery({ queryKey: ["scenarios"], queryFn: api.scenarios });
  const setups = useQuery({ queryKey: ["setups"], queryFn: api.setups });
  const scenario = scenarios.data?.items.find((s) => s.scenario.name === scenarioName);

  const [chosen, setChosen] = useState<string[]>([]);
  const [error, setError] = useState<unknown>(null);
  const [starting, setStarting] = useState(false);
  useEffect(() => {
    // Default: the scenario's own setup and the others on the same upstream.
    if (!scenario || !setups.data) return;
    const own = setups.data.items.find((s) => s.setup.name === scenario.setupName)?.setup;
    setChosen(setups.data.items.filter((s) => s.setup.name === own?.name || (own && sameUpstream(s.setup.upstream, own.upstream))).map((s) => s.setup.name));
  }, [scenario, setups.data]);

  const compare = async () => {
    setStarting(true);
    setError(null);
    try {
      const runs = [];
      for (const setup of chosen) runs.push(await api.startRun({ scenario: scenarioName, setup }));
      setParams({ scenario: scenarioName, runs: runs.map((r) => r.id ?? "").join(",") });
    } catch (e) {
      setError(e);
    } finally {
      setStarting(false);
    }
  };

  return (
    <>
      <div className="page-head">
        <div>
          <h1>Compare setups</h1>
          <p className="muted">Run one scenario against several setups and see exactly which steps behave differently.</p>
        </div>
      </div>
      <section className="card">
        <div className="grid">
          <Field label="Scenario">
            <select value={scenarioName} onChange={(e) => setParams({ scenario: e.target.value })}>
              <option value="">choose…</option>
              {scenarios.data?.items.map(({ scenario: s }) => (
                <option key={s.name}>{s.name}</option>
              ))}
            </select>
          </Field>
        </div>
        {scenario && (
          <fieldset className="setup-choices">
            <legend className="field-label">Setups</legend>
            {setups.data?.items.map(({ setup }) => (
              <label key={setup.name} className="check">
                <input
                  type="checkbox"
                  checked={chosen.includes(setup.name)}
                  onChange={(e) => setChosen((c) => (e.target.checked ? [...c, setup.name] : c.filter((n) => n !== setup.name)))}
                />
                {setup.name} <span className="muted">({upstreamLabel(setup.upstream)})</span>
              </label>
            ))}
          </fieldset>
        )}
        <div className="actions" style={{ marginTop: 12 }}>
          <button className="primary" disabled={!me.can.run || !scenario || chosen.length < 2 || chosen.length > maxSetups || starting} onClick={compare}>
            ▶ Compare {chosen.length} setups
          </button>
          {chosen.length < 2 && scenario && <span className="muted">Choose at least two.</span>}
          {chosen.length > maxSetups && <span className="muted">Choose at most {maxSetups}.</span>}
        </div>
      </section>
      <Problems error={error} />
      {runIds.length > 0 && <Comparison key={runIds.join(",")} runIds={runIds} />}
    </>
  );
}

/** Runs of one scenario against different setups, side by side. */
export function Comparison({ runIds }: { runIds: string[] }) {
  const runs = useQuery({ queryKey: ["compare", runIds], queryFn: () => Promise.all(runIds.map((id) => api.run(id))) });
  const [results, setResults] = useState<(Result | undefined)[]>(runIds.map(() => undefined));
  useEffect(() => {
    const stops = runIds.map((id, i) =>
      followRun(
        id,
        () => {},
        (r) => setResults((prev) => prev.map((p, j) => (j === i ? r : p))),
      ),
    );
    return () => stops.forEach((s) => s());
  }, [runIds]);
  const rows = useMemo(() => compareRows(results), [results]);

  if (runs.isLoading) return <Loading />;
  if (runs.error) return <Problems error={runs.error} />;
  const finished = results.filter(Boolean).length;
  const summary = summarize(rows);
  return (
    <section aria-label="Comparison">
      <h2>
        {finished < runIds.length ? (
          <>
            <span className="spinner" aria-hidden="true" /> Running {runIds.length - finished} of {runIds.length}…
          </>
        ) : (
          summary.heading
        )}
      </h2>
      {finished === runIds.length && summary.note && <p className="muted">{summary.note}</p>}
      {results.map((r, i) => r?.error && <Problems key={runIds[i]} error={r.error} title={`${runs.data![i]!.setup}: the run couldn't start`} />)}
      <div className="table-scroll">
        <table className="compare">
          <thead>
            <tr>
              <th>Step</th>
              {runs.data!.map((r, i) => (
                <th key={r.id}>
                  <Link to={`/runs/${r.id}`}>{r.setup}</Link>{" "}
                  {results[i] && <Badge tone={results[i]!.passed ? "pass" : "block"}>{results[i]!.passed ? "passed" : "failed"}</Badge>}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((row) => (
              <tr key={row.index} className={row.differs ? "differs" : ""} data-testid="compare-row" data-differs={row.differs}>
                <th scope="row">
                  {row.index + 1}. {row.name}
                  {row.differs && <span className="badge wait">differs</span>}
                </th>
                {row.cells.map((c, i) => (
                  <td key={i} className={`cell ${c.tone}`}>
                    <div className="cell-summary">{c.summary}</div>
                    {c.detail && <div className="cell-detail">{c.detail}</div>}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </section>
  );
}
