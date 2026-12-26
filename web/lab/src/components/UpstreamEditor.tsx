import { useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { api, type Setup, type Tool, type Upstream } from "../api/client";
import { getIn, type Data } from "../lib/policy";
import { moveScopes, movePolicy, isReal, upstreamName } from "../lib/scopes";
import { plural } from "../lib/text";
import { useMe } from "../me";
import { Badge, Field, Problems } from "./ui";

const classes = ["read", "write", "destructive", "unknown"] as const;

/** The tools a server offers, by what Writ takes them to do. */
export function ToolSummary({ tools }: { tools: Tool[] }) {
  const unknown = tools.filter((t) => t.class === "unknown").length;
  return (
    <div data-testid="tool-summary">
      <p role="status">
        <Badge tone="pass">✓ connected</Badge> {plural(tools.length, "tool")}
      </p>
      {classes.map((c) => {
        const group = tools.filter((t) => t.class === c);
        return group.length === 0 ? null : (
          <div className="tool-group" key={c}>
            <Badge tone={c}>
              {c} ({group.length})
            </Badge>{" "}
            <span className="mono">{group.map((t) => t.name).join(", ")}</span>
          </div>
        );
      })}
      {unknown > 0 && <p className="hint">Unknown: the server doesn't say whether these change anything, so Writ always denies them.</p>}
    </div>
  );
}

/** A token for one URL, kept by the lab in memory and never in a file. */
function TokenField({ url, kept }: { url: string; kept: boolean }) {
  const [token, setToken] = useState("");
  const qc = useQueryClient();
  const save = useMutation({
    mutationFn: (t: string) => api.setToken(url, t),
    onSuccess: () => {
      setToken("");
      return qc.invalidateQueries({ queryKey: ["upstreams"] });
    },
  });
  return (
    <div>
      <Field label="Token (if it needs one)" hint="Kept in the lab's memory until it stops, sent only to this URL, and never saved in the setup.">
        <input type="password" autoComplete="off" value={token} placeholder={kept ? "a token is kept for this URL" : "none"} onChange={(e) => setToken(e.target.value)} />
      </Field>
      <div className="row" style={{ marginTop: 6 }}>
        <button className="small" disabled={!url || !token.trim() || save.isPending} onClick={() => save.mutate(token.trim())}>
          Keep token
        </button>
        {kept && (
          <button className="small" disabled={save.isPending} onClick={() => save.mutate("")}>
            Forget token
          </button>
        )}
      </div>
      <Problems error={save.error} />
    </div>
  );
}

interface Props {
  setup: Setup;
  onChange: (s: Setup) => void;
}

/** What the setup's gateway stands in front of: a simulator or a real server. */
export function UpstreamEditor({ setup, onChange }: Props) {
  const me = useMe();
  const offered = useQuery({ queryKey: ["upstreams"], queryFn: api.upstreams });
  const up = setup.upstream;
  const name = upstreamName(up);
  const data = (setup.policy?.data ?? {}) as Data;
  const mode = ["upstreams", name, "mode"];
  const writable = isReal(up) && getIn(data, mode) === "readwrite";
  const test = useMutation({ mutationFn: (u: Upstream) => api.connect(u) });

  /** Points the setup at another upstream. Permission to change things was
   * given for the old one, so it doesn't come along. */
  const point = (next: Upstream, keepWrites = false) => {
    test.reset();
    const to = upstreamName(next);
    const out: Setup = { ...setup, upstream: next };
    if (setup.agents) out.agents = moveScopes(setup.agents, name, to);
    if (isReal(up) || isReal(next)) out.policy = { data: movePolicy(data, name, to, keepWrites) as never };
    onChange(out);
  };
  const allowWrites = (on: boolean) => {
    if (on && !confirm(`Let runs change things on ${name}? Calls that policy allows will really happen there.`)) return;
    onChange({ ...setup, policy: { data: setMode(data, name, on ? "readwrite" : undefined) as never } });
  };

  const servers = offered.data?.servers ?? [];
  const value = up.kind === "server" ? `server:${up.name}` : up.kind;
  const missing =
    offered.data && ((up.kind === "server" && !servers.some((s) => s.name === up.name)) || (up.kind === "url" && !offered.data.urls));

  return (
    <section className="card upstream" data-testid="upstream">
      <div className="grid">
        <Field label="Upstream">
          <select
            value={value}
            onChange={(e) => {
              const v = e.target.value;
              if (v.startsWith("server:")) point({ kind: "server", name: v.slice("server:".length) });
              else if (v === "url") point({ kind: "url", url: "" });
              else point({ kind: v as Upstream["kind"] });
            }}
          >
            <optgroup label="Simulated">
              <option value="render-sim">Render simulator</option>
              <option value="fake">Generic fake server</option>
            </optgroup>
            <optgroup label="Real MCP servers">
              {servers.map((s) => (
                <option key={s.name} value={`server:${s.name}`}>
                  {s.name}
                  {s.description && `: ${s.description}`}
                </option>
              ))}
              {offered.data?.urls && <option value="url">A server by URL…</option>}
              {missing && <option value={value}>{up.kind === "url" ? "A server by URL" : up.name} (not available in this lab)</option>}
              {offered.data && !offered.data.urls && servers.length === 0 && !missing && <option disabled>none set up in this lab</option>}
            </optgroup>
          </select>
        </Field>
        {up.kind === "url" && (
          <>
            <Field label="URL" hint="its streamable HTTP endpoint">
              <input type="url" value={up.url ?? ""} placeholder="http://localhost:3000/mcp" onChange={(e) => point({ ...up, url: e.target.value.trim() })} />
            </Field>
            <Field label="Call it" hint="in scopes and policy">
              <input
                value={up.name ?? ""}
                placeholder="upstream"
                onChange={(e) => {
                  const { name: _old, ...rest } = up;
                  point(e.target.value ? { ...rest, name: e.target.value } : rest, true);
                }}
              />
            </Field>
          </>
        )}
      </div>
      {up.kind === "url" && me.can.edit && offered.data?.urls && <TokenField key={up.url} url={up.url ?? ""} kept={(offered.data.tokens ?? []).includes(up.url ?? "")} />}
      {isReal(up) && (
        <div className={`notice ${writable ? "warn" : ""}`}>
          <label className="check">
            <input type="checkbox" checked={writable} onChange={(e) => allowWrites(e.target.checked)} />
            Allow tools that change things
          </label>
          <p className="hint">
            {writable
              ? `This is a real server: writes and destructive calls that policy allows really happen on ${name}.`
              : "This is a real server, so it's read-only here: only tools that don't change anything can run."}
          </p>
        </div>
      )}
      <div className="row">
        <button disabled={!me.can.run || test.isPending || (up.kind === "url" && !up.url)} onClick={() => test.mutate(up)}>
          {test.isPending ? "Connecting…" : isReal(up) ? "Test connection" : "Show its tools"}
        </button>
        {isReal(up) && <span className="hint">Lists its tools and calls none of them.</span>}
      </div>
      <Problems error={test.error} />
      {test.data && <ToolSummary tools={test.data.tools} />}
    </section>
  );
}

function setMode(data: Data, name: string, mode: string | undefined): Data {
  const cleared = movePolicy(data, name, name, false);
  if (!mode) return cleared;
  const ups = (cleared["upstreams"] as Data | undefined) ?? {};
  return { ...cleared, upstreams: { ...ups, [name]: { ...((ups[name] as Data | undefined) ?? {}), mode } } };
}
