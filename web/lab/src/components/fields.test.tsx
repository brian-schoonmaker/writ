import { useState } from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { Step } from "../api/client";
import type { Data } from "../lib/policy";
import { PolicyEditor } from "./PolicyEditor";
import { StepEditor } from "./StepEditor";
import { Problems } from "./ui";

const defaults: Data = { upstreams: { render: { protected_environments: ["production"] } }, approvers: { render: ["alice@example.com"] } };

describe("policy lists", () => {
  function Policy({ onData }: { onData: (d: Data) => void }) {
    const [data, setData] = useState<Data>({});
    return (
      <PolicyEditor
        data={data}
        defaults={defaults}
        upstream="render"
        onChange={(d) => {
          setData(d);
          onData(d);
        }}
      />
    );
  }

  it("takes several names typed with spaces or commas, and follows Reset", async () => {
    const user = userEvent.setup();
    let data: Data = {};
    render(<Policy onData={(d) => (data = d)} />);
    const approvers = screen.getByLabelText("Approvers");
    await user.clear(approvers);
    await user.type(approvers, "bob@example.com carol@example.com, @ops.example");
    expect(data).toEqual({ approvers: { render: ["bob@example.com", "carol@example.com", "@ops.example"] } });
    expect(approvers).toHaveValue("bob@example.com carol@example.com, @ops.example");
    await user.click(screen.getByRole("button", { name: "Reset Approvers" }));
    expect(approvers).toHaveValue("alice@example.com");
  });
});

describe("step editor", () => {
  function One({ initial, onStep, onError }: { initial: Step; onStep?: (s: Step) => void; onError?: (m: string) => void }) {
    const [step, setStep] = useState(initial);
    return (
      <StepEditor
        step={step}
        index={0}
        count={1}
        agents={["writer-bot"]}
        tools={[{ name: "get_item", class: "read", inputSchema: { required: ["id"] } }]}
        callSteps={[]}
        onChange={(s) => {
          setStep(s);
          onStep?.(s);
        }}
        onArgsError={onError ?? (() => {})}
        onRemove={() => {}}
        onMove={() => {}}
      />
    );
  }

  it("shows an agent the setup lacks, rather than another choice", () => {
    render(<One initial={{ call: { agent: "docs-bot", tool: "get_item" } }} />);
    expect(screen.getByLabelText("As agent")).toHaveDisplayValue("docs-bot (not in this setup)");
  });

  it("does the same for a revoked agent", () => {
    render(<One initial={{ revoke: { agent: "docs-bot" } }} />);
    expect(screen.getByLabelText("Agent")).toHaveDisplayValue("docs-bot (not in this setup)");
  });

  it("reports arguments that don't parse, until they do", async () => {
    const user = userEvent.setup();
    let error = "";
    let step: Step = {};
    render(<One initial={{ call: { tool: "get_item", args: { id: "a" } } }} onStep={(s) => (step = s)} onError={(m) => (error = m)} />);
    const args = screen.getByLabelText("Arguments (JSON)");
    await user.clear(args);
    await user.type(args, '{{"id": "b"');
    expect(error).not.toBe("");
    expect(args).toHaveAttribute("aria-invalid", "true");
    await user.type(args, "}");
    expect(error).toBe("");
    expect(step.call?.args).toEqual({ id: "b" });
  });
});

it("a titled problem still says what went wrong", () => {
  render(<Problems title="The run couldn't start" error="start setup x: ttl 999h0m0s exceeds the maximum" />);
  expect(screen.getByRole("alert")).toHaveTextContent("The run couldn't start");
  expect(screen.getByRole("alert")).toHaveTextContent("ttl 999h0m0s exceeds the maximum");
});
