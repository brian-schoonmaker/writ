import { Link } from "react-router";
import { useQuery } from "@tanstack/react-query";
import { useMe } from "../me";
import { api } from "../api/client";
import { allowsWrites, isReal, upstreamLabel } from "../lib/scopes";
import { plural, useTitle } from "../lib/text";
import { Badge, Loading, Problems } from "../components/ui";

export function SetupsPage() {
  useTitle("Setups");
  const list = useQuery({ queryKey: ["setups"], queryFn: api.setups });
  const me = useMe();
  return (
    <>
      <div className="page-head">
        <div>
          <h1>Setups</h1>
          <p className="muted">Gateways to run scenarios against: an upstream, policy settings, agents, and approval rules.</p>
        </div>
        {me.can.edit && (
          <Link className="button primary" to="/setups/new">
            New setup
          </Link>
        )}
      </div>
      {list.isLoading && <Loading />}
      <Problems error={list.error} />
      {list.data?.invalid.map((f) => (
        <div className="problems" key={f.file}>
          <strong>{f.file}</strong> doesn't load: {f.error}
        </div>
      ))}
      <div className="list">
        {list.data?.items.map(({ file, setup }) => (
          <div className="card list-item" key={file} data-testid="setup-item">
            <div>
              <Link className="title" to={`/setups/${setup.name}`}>
                {setup.name}
              </Link>
              {setup.description && <p className="muted">{setup.description}</p>}
              <div className="meta">
                <Badge>{upstreamLabel(setup.upstream)}</Badge>
                {isReal(setup.upstream) && <Badge tone="wait">real server{allowsWrites(setup) ? ", can change things" : ", read-only"}</Badge>}
                <span>{(setup.agents ?? []).map((a) => a.name).join(", ") || "no agents"}</span>
                {setup.policy?.data && <span>{plural(Object.keys(setup.policy.data).length, "policy override")}</span>}
                <span className="mono">{file}</span>
              </div>
            </div>
            {me.can.run && (
              <Link className="button" to={`/try?setup=${encodeURIComponent(setup.name)}`} aria-label={`Try ${setup.name}`}>
                Try it
              </Link>
            )}
          </div>
        ))}
      </div>
    </>
  );
}
