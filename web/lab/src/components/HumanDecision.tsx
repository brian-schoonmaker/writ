import { useState } from "react";
import { api, type DecisionReply, type HumanPrompt } from "../api/client";
import { useMe } from "../me";
import { earliest, formatLeft, useCountdown } from "../lib/useCountdown";
import { Field, Problems } from "./ui";

const people = ["bob@example.com", "alice@example.com", "mallory@example.net"];

/** A run paused for a person: what's being asked, and approve/deny as someone. */
export function HumanDecision({ runId, prompt }: { runId: string; prompt: HumanPrompt }) {
  const me = useMe();
  // Signed in, you decide as yourself; locally, as anyone (to try the policy).
  const signedIn = me.mode === "oidc" && me.user !== undefined;
  const [chosen, setBy] = useState(people[0]!);
  const by = signedIn ? me.user!.email : chosen;
  const [comment, setComment] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [replies, setReplies] = useState<{ by: string; reply: DecisionReply }[]>([]);
  const a = prompt.approval ?? {};
  const left = useCountdown(earliest(prompt.expires, a.expires));
  const resources = (a.resources ?? []) as { name?: string; id?: string; environmentId?: string }[];

  const decide = async (approve: boolean) => {
    setBusy(true);
    setError(null);
    try {
      const reply = await api.decide(runId, { approve, ...(signedIn ? { by: "" } : { by }), ...(comment ? { comment } : {}) });
      setReplies((r) => [...r, { by, reply }]);
    } catch (e) {
      setError(e);
    } finally {
      setBusy(false);
    }
  };

  return (
    <section className="card human" aria-label="Waiting for a person" data-testid="human-decision">
      <h2 style={{ marginTop: 0 }}>⏸ {prompt.prompt || "A call is waiting for a person"}</h2>
      <p>
        <strong>{a.agent ?? "An anonymous caller"}</strong>
        {a.onBehalfOf ? ` (for ${a.onBehalfOf})` : ""} wants to call <code>{a.tool}</code>
        {resources.length > 0 && <> on {resources.map((r) => `${r.name ?? r.id}${r.environmentId ? ` in ${r.environmentId}` : ""}`).join(", ")}</>}.
      </p>
      {a.reasons && a.reasons.length > 0 && <p className="muted">Why it needs a person: {a.reasons.join("; ")}</p>}
      {left !== undefined && (
        <p className="muted">
          Time left to decide: <strong role="timer">{formatLeft(left)}</strong>
        </p>
      )}
      <details>
        <summary className="muted">Arguments</summary>
        <pre className="response">{JSON.stringify(a.args ?? {}, null, 2)}</pre>
      </details>
      {a.hidden && a.hidden.length > 0 && (
        <p className="muted">Not shown, because the names look like secrets: {a.hidden.join(", ")}</p>
      )}
      <div className="grid" style={{ marginTop: 12 }}>
        <Field label="Decide as" hint={signedIn ? "you, as signed in" : "the approver policy checks who may decide"}>
          <input list="lab-people" value={by} readOnly={signedIn} onChange={(e) => setBy(e.target.value)} />
        </Field>
        <Field label="Comment">
          <input value={comment} onChange={(e) => setComment(e.target.value)} placeholder="optional" />
        </Field>
      </div>
      <datalist id="lab-people">
        {people.map((p) => (
          <option key={p} value={p} />
        ))}
      </datalist>
      {!me.can.decide && <p className="notice">You may watch this run, but not decide (the lab policy allows operators only).</p>}
      <div className="actions" style={{ marginTop: 12 }}>
        <button className="primary" disabled={busy || !by || !me.can.decide} onClick={() => decide(true)}>
          Approve
        </button>
        <button className="danger" disabled={busy || !by || !me.can.decide} onClick={() => decide(false)}>
          Deny
        </button>
      </div>
      <Problems error={error} />
      {replies.map(({ by: who, reply }, i) =>
        reply.accepted ? (
          <p key={i} className="badge pass" role="status">
            {who}'s decision was accepted
          </p>
        ) : (
          <div key={i} className="problems" role="alert">
            <strong>{who} may not decide this:</strong>
            <ul>
              {(reply.refused ?? []).map((r) => (
                <li key={r}>{r}</li>
              ))}
            </ul>
          </div>
        ),
      )}
    </section>
  );
}
