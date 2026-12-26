// The guided tour: what Writ does, one stop at a time, each with something
// to run and what to look for. Add a stop by adding an entry here.
import type { RunRequest, Scenario } from "../api/client";

export interface TourStop {
  id: string;
  title: string;
  /** Paragraphs explaining the idea. */
  body: string[];
  /** What to run at this stop (in a sandbox, like any lab run). */
  run?: RunRequest & { label: string };
  /** A comparison to run: one scenario against several setups. */
  compare?: { scenario: string; setups: string[] };
  /** What to notice in the result. */
  lookFor?: string[];
  /** Saved scenarios and setups the stop needs. */
  needs?: { scenarios?: string[]; setups?: string[] };
}

const byHand: Scenario = {
  apiVersion: "writ.dev/v1alpha1",
  kind: "Scenario",
  name: "tour-be-the-approver",
  setup: "render-prod-approval",
  steps: [
    { name: "deploy-bot deploys to production", call: { agent: "deploy-bot", tool: "trigger_deploy", args: { serviceId: "srv-sim-prod-api" } }, expect: { waits: true } },
    { human: { prompt: "deploy-bot wants to ship to production. Approve?" } },
    { verifyAudit: {}, expect: { auditOk: true } },
  ],
};

export const tour: TourStop[] = [
  {
    id: "what",
    title: "What Writ does",
    body: [
      "AI agents act through tools: an MCP server for Render can list services, change environment variables, and deploy. Writ sits between agents and those tools.",
      "Every call passes through the same path: who the agent is (a short-lived, scoped token), what the call would touch (Writ looks it up), what policy says (OPA), a human if policy asks for one, the tool itself, and a tamper-evident audit record.",
      "Everything in this tour runs for real, each run in its own sandboxed gateway in front of a simulated Render. Nothing touches a real account.",
    ],
  },
  {
    id: "scopes",
    title: "Agents get scoped identities",
    body: [
      "docs-bot's token grants render:read; deploy-bot's grants render:destructive, on behalf of alice. The gateway holds the Render key; agents never see it.",
      "Policy also protects environments: even deploy-bot can't touch production.",
    ],
    run: { scenario: "scoped-tokens", label: "Run scoped-tokens" },
    lookFor: [
      "Step 2: docs-bot's deploy stops at Policy: its token only grants read.",
      "Step 3: deploy-bot's staging deploy goes all the way through, and is sealed in the audit log.",
      "Step 4: production is protected; the path names the service and its environment.",
    ],
    needs: { scenarios: ["scoped-tokens"] },
  },
  {
    id: "approval",
    title: "Or ask a human",
    body: [
      "Instead of denying production deploys, policy can ask a person. The call waits; approvers get a link and sign in.",
      "Who may approve is policy too: only listed approvers, and never the person the agent acts for (the two-person rule).",
    ],
    run: { scenario: "sso-approval", label: "Run sso-approval" },
    lookFor: [
      "mallory is refused: not an approver.",
      "alice is refused: the agent acts on her behalf.",
      "bob approves; open the trace on step 4 to see the time spent waiting in writ.approval.",
    ],
    needs: { scenarios: ["sso-approval"] },
  },
  {
    id: "you-decide",
    title: "Be the approver",
    body: [
      "This run stops at a production deploy and waits for you. Try deciding as mallory@example.net or alice@example.com first, then as bob@example.com.",
      "Signed-in labs decide as you; the same policy applies.",
    ],
    run: { scenarioSpec: byHand, setup: "render-prod-approval", label: "Start the deploy" },
    lookFor: ["The panel shows who wants to do what, on which service, and why it needs a person.", "Refusals explain themselves; the run keeps waiting until someone who may decide does."],
    needs: { setups: ["render-prod-approval"] },
  },
  {
    id: "audit",
    title: "An audit log you can trust",
    body: [
      "Every finished call is sealed into a hash chain and signed. Editing a record, or deleting one, is caught by verification, which names the event.",
      "This scenario edits the audit file directly (disguising a denied production deploy as an allowed staging one), then deletes an event.",
    ],
    run: { scenario: "audit-tamper", label: "Run audit-tamper" },
    lookFor: ["The first verification passes.", "After the edit: changed, at seq 2.", "After the deletion: missing."],
    needs: { scenarios: ["audit-tamper"] },
  },
  {
    id: "compare",
    title: "What a policy change changes",
    body: [
      "The same scenario against two setups: the defaults, and Render in read-only mode. The table shows only what differs.",
      "This is how to check a policy change before shipping it: write the scenario once, run it against both.",
    ],
    compare: { scenario: "scoped-tokens", setups: ["render-dev", "render-read-only"] },
    lookFor: ["deploy-bot's staging deploy: allowed by the defaults, denied in read-only mode.", "docs-bot isn't an agent in render-read-only, so its steps can't run there and aren't counted as differences."],
    needs: { scenarios: ["scoped-tokens"], setups: ["render-dev", "render-read-only"] },
  },
  {
    id: "yours",
    title: "Now make your own",
    body: [
      "Scenarios are YAML files in scenarios/: build one in the console (New scenario), save it, and it runs in CI with writ scenario run like the ones you just saw.",
      "Change a setup's policy settings and compare. Everything here is also an HTTP API (see API, top right).",
    ],
  },
];
