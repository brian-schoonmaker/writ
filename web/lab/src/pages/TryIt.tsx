import { useEffect, useRef, useState } from "react";
import { Link, useNavigate, useSearchParams } from "react-router";
import { useMutation, useQuery } from "@tanstack/react-query";
import { useMe } from "../me";
import { api } from "../api/client";
import { AgentField, ArgsField, ToolField, ToolSummary } from "../components/CallFields";
import { CancelRun } from "../components/CancelRun";
import { HumanDecision } from "../components/HumanDecision";
import { StepResultCard } from "../components/StepResultCard";
import { Badge, Field, Loading, Problems } from "../components/ui";
import { exampleArgs } from "../lib/args";
import { allowsWrites, isReal, sameUpstream, upstreamLabel } from "../lib/scopes";
import { useTitle } from "../lib/text";
import { asScenario, finalStep, headline, tryScenario, type ScenarioDraftState, type Try } from "../lib/tryit";
import { useRun } from "../lib/useRun";
import { useTools } from "../lib/useTools";

/**
 * One call, tried against a setup. The choices are in the URL, so a page can
 * link here and reloading keeps them; the arguments aren't, since they can
 * hold secrets.
 */
export function TryItPage() {
  useTitle("Try it");
  const me = useMe();
  const [query, setQuery] = useSearchParams();
  const setups = useQuery({ queryKey: ["setups"], queryFn: api.setups });
  const items = setups.data?.items ?? [];
  const setupName = query.get("setup") ?? items[0]?.setup.name ?? "";
  const setup = items.find((s) => s.setup.name === setupName)?.setup;
  const agents = setup?.agents ?? [];
  const agent = query.get("agent") ?? agents[0]?.name ?? "";
  const toolName = query.get("tool") ?? "";
  const { tools, error: toolsError, loading } = useTools(setup);
  const tool = tools.find((t) => t.name === toolName);

  // Until they're edited, the arguments are the tool's example ones.
  const [edited, setEdited] = useState<Record<string, unknown> | null>(null);
  const [argsError, setArgsError] = useState("");
  const args = edited ?? exampleArgs(tool);
  const now: Try = { setup: setupName, agent, tool: toolName, args };

  const [tried, setTried] = useState<{ id: string; call: Try } | null>(null);
  const start = useMutation({
    mutationFn: (call: Try) => api.startRun({ scenarioSpec: tryScenario(call), setup: call.setup }),
    onSuccess: (r, call) => setTried({ id: r.id ?? "", call }),
  });
  const [busy, setBusy] = useState(false);

  const choose = (next: { setup?: string; agent?: string; tool?: string }) => {
    setQuery({ setup: setupName, agent, ...(toolName ? { tool: toolName } : {}), ...next }, { replace: true });
  };
  const chooseSetup = (name: string) => {
    const to = items.find((s) => s.setup.name === name)?.setup;
    const keepAgent = agent === "" || to?.agents?.some((a) => a.name === agent);
    const keepTool = setup && to && sameUpstream(setup.upstream, to.upstream);
    if (!keepTool) setEdited(null);
    setQuery({ setup: name, agent: keepAgent ? agent : (to?.agents?.[0]?.name ?? ""), ...(keepTool && toolName ? { tool: toolName } : {}) }, { replace: true });
  };

  if (setups.isLoading) return <Loading />;
  if (setups.error) return <Problems error={setups.error} />;
  if (items.length === 0) {
    return (
      <p className="empty">
        A call needs a setup to go through. <Link to="/setups/new">Make one</Link>.
      </p>
    );
  }

  const scopes = agents.find((a) => a.name === agent)?.scopes ?? [];
  const agentHint = agent === "" ? "policy decides whether calls without a token are allowed" : scopes.length > 0 ? `may use: ${scopes.join(" ")}` : "its token grants nothing";
  return (
    <>
      <div className="page-head">
        <div>
          <h1>Try it</h1>
          <p className="muted">Make one call as an agent, and see what Writ does with it.</p>
        </div>
      </div>

      <section className="card try-form" aria-label="The call">
        <div className="grid">
          <Field label="Setup" {...(setup?.description ? { hint: setup.description } : {})}>
            <select value={setupName} onChange={(e) => chooseSetup(e.target.value)}>
              {!setup && <option value={setupName}>{setupName} (no such setup)</option>}
              {items.map(({ setup: s }) => (
                <option key={s.name} value={s.name}>
                  {s.name} ({upstreamLabel(s.upstream)})
                </option>
              ))}
            </select>
          </Field>
          <AgentField agents={agents.map((a) => a.name)} value={agent} onChange={(a) => choose({ agent: a })} hint={agentHint} />
          <ToolField
            tools={tools}
            value={toolName}
            onChange={(t) => {
              setEdited(null);
              choose({ tool: t });
            }}
          />
        </div>
        {loading && <Loading />}
        {toolsError !== null && <Problems error={toolsError} title="Couldn't list the server's tools" />}
        {tool && <ToolSummary tool={tool} />}
        {toolName && !loading && <ArgsField key={`${setupName} ${toolName}`} tool={tool} value={args} onChange={setEdited} onError={setArgsError} open />}
        {setup && isReal(setup.upstream) && (
          <p className={`notice ${allowsWrites(setup) ? "warn" : ""}`}>
            {upstreamLabel(setup.upstream)} is a real server. {allowsWrites(setup) ? "Calls that get through can change things there." : "This setup only lets calls that read reach it."}
          </p>
        )}
        <div className="actions">
          <button className="primary" onClick={() => start.mutate(now)} disabled={!me.can.run || !setup || !toolName || loading || argsError !== "" || start.isPending || busy}>
            ▶ Make the call
          </button>
          {setup && <Link to={`/setups/${setup.name}`}>Edit setup</Link>}
          <span className="muted">
            {me.can.run ? "Each call gets a new gateway: nothing carries over, except what a real server keeps." : "Making calls needs an operator (you may view)."}
          </span>
        </div>
        <Problems error={start.error} />
      </section>

      {tried && <Tried key={tried.id} id={tried.id} call={tried.call} changed={JSON.stringify(tried.call) !== JSON.stringify(now)} onBusy={setBusy} />}
    </>
  );
}

/** How a call went, or is going. */
function Tried({ id, call, changed, onBusy }: { id: string; call: Try; changed: boolean; onBusy: (busy: boolean) => void }) {
  const me = useMe();
  const navigate = useNavigate();
  const { steps, result, human, error, done } = useRun(id);
  const step = finalStep(steps);
  const lost = error !== "" && !done;
  const running = !done && !lost;
  useEffect(() => {
    onBusy(running);
    return () => onBusy(false);
  }, [running, onBusy]);

  // A tool with many parameters pushes this off the screen.
  const top = useRef<HTMLElement>(null);
  useEffect(() => {
    // Braces: some browsers return a promise, which isn't a cleanup.
    top.current?.scrollIntoView({ block: "start" });
  }, []);

  const keep = done ? asScenario(call, steps) : null;
  const how = step?.call && headline(step.call);
  return (
    <section aria-label="What happened" className="try-tried" ref={top}>
      <div className="page-head try-result">
        <h2>What happened</h2>
        <div className="actions">
          {running && <CancelRun id={id} />}
          {keep && me.can.edit && (
            <button onClick={() => navigate("/scenarios/new", { state: { draft: keep } satisfies ScenarioDraftState })}>Save as a scenario…</button>
          )}
          <Link className="button" to={`/runs/${id}`}>
            Full run
          </Link>
        </div>
      </div>
      {changed && done && <p className="muted">This is the last call you made. You've changed the call since.</p>}
      <div className="list" aria-live="polite">
        {lost && <Problems error={error} />}
        {result?.error && (result.stopped ? <p className="notice">The call was {result.error}.</p> : <Problems error={result.error} title="The call couldn't be made" />)}
        {step && <StepResultCard step={step} {...(how ? { badge: <Badge tone={how.tone}>{how.text}</Badge> } : {})} />}
        {human && !done && <HumanDecision runId={id} prompt={human} />}
        {running && !human && (
          <p className="muted" role="status">
            <span className="spinner" aria-hidden="true" /> Calling…
          </p>
        )}
      </div>
    </section>
  );
}
