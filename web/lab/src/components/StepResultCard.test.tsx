import { describe, expect, it } from "vitest";
import { render, screen, within } from "@testing-library/react";
import { StepResultCard } from "./StepResultCard";

describe("StepResultCard", () => {
  it("shows the path, failed checks, and refusals", () => {
    render(
      <StepResultCard
        step={{
          index: 1, name: "deploy to production", kind: "call", status: "failed", durationMs: 4,
          checks: [{ what: "outcome", want: "ok", got: "denied", ok: false }],
          call: { agent: "deploy-bot", tool: "trigger_deploy", outcome: "denied", decision: "deny",
            text: "writ: denied by policy: in protected environment \"production\"", event: { id: 2, seq: 2, outcome: "denied" } },
        }}
      />,
    );
    expect(screen.getByRole("heading", { name: /2\. deploy to production/ })).toBeInTheDocument();
    expect(screen.getByText("✗ failed")).toBeInTheDocument();
    const path = screen.getByRole("list", { name: "The call's path through Writ" });
    const policy = within(path).getByText("denied").closest("li")!;
    expect(policy).toHaveAttribute("data-status", "block");
    expect(within(policy).getByText(/protected environment "production"/)).toBeInTheDocument();
    expect(screen.getByText("✗ denied")).toBeInTheDocument();
  });

  it("reports a failed audit verification", () => {
    render(
      <StepResultCard
        step={{ index: 0, name: "verify", kind: "verifyAudit", status: "passed", durationMs: 0,
          audit: { ok: false, sealed: 3, problems: [{ seq: 2, kind: "changed", detail: "contents don't match" }] } }}
      />,
    );
    expect(screen.getByText(/failed verification/)).toBeInTheDocument();
    expect(screen.getByText("changed")).toBeInTheDocument();
  });
});
