import { useState } from "react";
import { api, type DecisionReply, type HumanPrompt } from "../api/client";
import { Field, Problems } from "./ui";

const people = ["bob@example.com", "alice@example.com", "mallory@example.net"];

/** A run paused for a person: what's being asked, and approve/deny as someone. */
export function HumanDecision({ runId, prompt }: { runId: string; prompt: HumanPrompt }) {
  const [by, setBy] = useState(people[0]!);
  const [comment, setComment] = useState("");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<unknown>(null);
  const [replies, setReplies] = useState<{ by: string; reply: DecisionReply }[]>([]);
  const a = prompt.approval ?? {};
  const resources = (a.resources ?? []) as { name?: string; id?: string; environmentId?: string }[];

  const decide = async (approve: boolean) => {
    setBusy(true);
    setError(null);
    try {
      const reply = await api.decide(runId, { approve, by, ...(comment ? { comment } : {}) });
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
      <details>
        <summary className="muted">Arguments</summary>
        <pre className="response">{JSON.stringify(a.args ?? {}, null, 2)}</pre>
      </details>
      <div className="grid" style={{ marginTop: 12 }}>
        <Field label="Decide as" hint="the approver policy checks who may decide">
          <input list="lab-people" value={by} onChange={(e) => setBy(e.target.value)} />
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
      <div className="actions" style={{ marginTop: 12 }}>
        <button className="primary" disabled={busy || !by} onClick={() => decide(true)}>
          Approve
        </button>
        <button className="danger" disabled={busy || !by} onClick={() => decide(false)}>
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
