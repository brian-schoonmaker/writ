import { expect, test, type Page } from "@playwright/test";

// No script errors or CSP violations on any page. (Browsers also log failed
// requests as errors; some tests make requests fail on purpose.)
test.beforeEach(({ page }) => {
  page.on("console", (m) => {
    if (m.type() === "error" && !m.text().startsWith("Failed to load resource")) throw new Error(`console error: ${m.text()}`);
  });
  page.on("pageerror", (e) => {
    throw e;
  });
});

async function expectRunPassed(page: Page, steps: number) {
  await expect(page.getByText("✓ passed").first()).toBeVisible({ timeout: 30_000 });
  await expect(page.getByTestId("step-result")).toHaveCount(steps);
}

test("run a saved scenario and see each call's path through Writ", async ({ page }) => {
  await page.goto("/");
  await expect(page).toHaveURL(/\/scenarios$/);
  await expect(page.getByTestId("scenario-item")).toHaveCount(9);
  await page.getByRole("button", { name: "Run sso-approval" }).click();

  await expect(page).toHaveURL(/\/runs\/run_/);
  await expectRunPassed(page, 5);
  const steps = page.getByTestId("step-result");
  await expect(steps.nth(1)).toContainText("mallory@example.net is not an approver");
  await expect(steps.nth(2)).toContainText("two-person rule");

  // bob's approval: the call's path, stage by stage.
  const path = steps.nth(3).getByRole("list", { name: "The call's path through Writ" });
  await expect(path.locator('[data-stage="identity"]')).toContainText("deploy-bot for alice");
  await expect(path.locator('[data-stage="resolve"]')).toContainText("api-production");
  await expect(path.locator('[data-stage="policy"]')).toHaveAttribute("data-status", "wait");
  await expect(path.locator('[data-stage="approval"]')).toContainText("approved by bob@example.com");
  await expect(path.locator('[data-stage="upstream"]')).toHaveAttribute("data-status", "pass");
  await expect(path.locator('[data-stage="audit"]')).toContainText("sealed #1");
  await steps.nth(3).getByText(/Trace \(\d+ spans\)/).click();
  await expect(steps.nth(3).getByText("writ.approval")).toBeVisible();
  await expect(steps.nth(4)).toContainText("Audit log verified");

  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Runs" }).click();
  await expect(page.getByRole("link", { name: "sso-approval" })).toBeVisible();
});

test("build a scenario in the browser, save it, and run it", async ({ page, request }) => {
  await page.goto("/scenarios/new");
  await page.getByLabel("Name", { exact: true }).fill("browser-built");
  await page.getByLabel("Setup", { exact: true }).selectOption("render-dev");

  const step = page.getByTestId("step-editor").first();
  await step.getByLabel("As agent", { exact: true }).selectOption("docs-bot");
  await expect(step.getByLabel("Tool", { exact: true }).locator("option", { hasText: "trigger_deploy" })).toHaveCount(1, { timeout: 15_000 });
  await step.getByLabel("Tool", { exact: true }).selectOption("trigger_deploy");
  await expect(step.getByText("destructive", { exact: true })).toBeVisible();
  await step.getByLabel("Arguments (JSON)", { exact: true }).fill('{"serviceId": "srv-sim-staging-api"}');
  await step.getByLabel("Outcome", { exact: true }).selectOption("denied");
  await step.getByLabel("Policy decision", { exact: true }).selectOption("deny");
  await step.getByLabel("Response contains", { exact: true }).fill("(it grants: render:read)");
  await page.getByRole("button", { name: "+ Verify the audit log" }).click();
  await page.getByTestId("step-editor").nth(1).getByLabel("Audit verifies", { exact: true }).selectOption("true");

  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page).toHaveURL(/\/scenarios\/browser-built$/);
  await expect(page.getByText("browser-built.yaml")).toBeVisible();

  // It's a file now, like any other scenario.
  const saved = await (await request.get("/api/v1/scenarios/browser-built")).json();
  expect(saved.yaml).toContain("setup: setups/render-dev.yaml");
  expect(saved.yaml).toContain("textContains: '(it grants: render:read)'");

  await page.getByRole("button", { name: "▶ Run" }).click();
  await expectRunPassed(page, 2);
  const path = page.getByTestId("step-result").first().getByRole("list", { name: "The call's path through Writ" });
  await expect(path.locator('[data-stage="policy"]')).toHaveAttribute("data-status", "block");
  await expect(path.locator('[data-stage="upstream"]')).toContainText("not called");
});

test("run unsaved edits; a wrong expectation fails, showing want and got", async ({ page }) => {
  await page.goto("/scenarios/scoped-tokens");
  const last = page.getByTestId("step-editor").nth(3);
  await last.getByLabel("Outcome", { exact: true }).selectOption("ok");
  await expect(page.getByText("Unsaved changes")).toBeVisible();
  await page.getByRole("button", { name: "▶ Run (unsaved)" }).click();

  await expect(page.getByText("✗ failed").first()).toBeVisible({ timeout: 30_000 });
  const failed = page.getByTestId("step-result").nth(3);
  await expect(failed.getByRole("row", { name: /outcome ok ✗ denied/ })).toBeVisible();
});

test("invalid scenarios explain what's wrong before saving", async ({ page }) => {
  await page.goto("/scenarios/new");
  await page.getByLabel("Name", { exact: true }).fill("Not A Valid Name");
  await expect(page.getByRole("alert")).toContainText("want lowercase letters, digits, and dashes");
  await expect(page.getByRole("button", { name: "Save", exact: true })).toBeDisabled();
});

test("edit a setup's policy and see the effective settings", async ({ page, request }) => {
  await page.goto("/setups/render-read-only");
  await expect(page.getByLabel("Effective policy settings", { exact: true })).toContainText('"mode": "readonly"');
  await page.getByLabel("render mode", { exact: true }).selectOption("readwrite");
  await expect(page.getByLabel("Effective policy settings", { exact: true })).toContainText('"mode": "readwrite"');
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page.getByText("Unsaved changes")).toHaveCount(0);
  const saved = await (await request.get("/api/v1/setups/render-read-only")).json();
  expect(saved.item.policy.data.upstreams.render.mode).toBe("readwrite");

  // A setup scenarios use can't be deleted.
  page.once("dialog", (d) => d.accept());
  await page.getByRole("button", { name: "Delete" }).click();
  await expect(page.getByRole("alert")).toContainText("is used by read-only-mode");
});
