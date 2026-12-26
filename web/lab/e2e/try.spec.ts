import { expect, test, type Page } from "@playwright/test";

const make = (page: Page) => page.getByRole("button", { name: "▶ Make the call" }).click();
const result = (page: Page) => page.getByRole("region", { name: "What happened" });
const args = (page: Page) => page.getByLabel("Arguments (JSON)", { exact: true });

test("try a call from a setup, see why it's denied, and keep it as a scenario", async ({ page, request }) => {
  await page.goto("/setups");
  await page.getByRole("link", { name: "Try render-dev" }).click();
  await expect(page.getByLabel("Setup", { exact: true })).toHaveValue("render-dev");
  await page.getByLabel("As agent", { exact: true }).selectOption("docs-bot");
  await expect(page.getByText("may use: render:read")).toBeVisible();
  await page.getByLabel("Tool", { exact: true }).selectOption("trigger_deploy");

  // What the tool takes, and what's missing.
  await expect(page.getByRole("list", { name: "Parameters" })).toContainText("serviceId");
  await expect(page.getByText("The server may refuse this: serviceId is empty.")).toBeVisible();
  await args(page).fill('{"serviceId": 5, "nope": 1}');
  await expect(page.getByText("serviceId should be string; trigger_deploy has no parameter nope")).toBeVisible();
  await args(page).fill('{"serviceId": ');
  await expect(page.getByRole("button", { name: "▶ Make the call" })).toBeDisabled();
  await args(page).fill('{"serviceId": "srv-sim-staging-api"}');
  await make(page);

  await expect(result(page)).toContainText("✗ Denied by policy", { timeout: 30_000 });
  await expect(result(page).locator('[data-stage="policy"]')).toContainText("render:read");
  await expect(result(page).locator('[data-stage="upstream"]')).toContainText("not called");

  // The choices are in the URL; the arguments aren't.
  expect(new URL(page.url()).searchParams.toString()).toBe("setup=render-dev&agent=docs-bot&tool=trigger_deploy");

  await page.getByRole("button", { name: "Save as a scenario…" }).click();
  await expect(page).toHaveURL(/\/scenarios\/new$/);
  await expect(page.getByLabel("Name", { exact: true })).toHaveValue("try-trigger-deploy");
  await expect(page.getByLabel("Setup", { exact: true })).toHaveValue("render-dev");
  await expect(page.getByLabel("Outcome", { exact: true })).toHaveValue("denied");
  await page.getByLabel("Name", { exact: true }).fill("kept-from-try");
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page).toHaveURL(/\/scenarios\/kept-from-try$/);
  await page.getByRole("button", { name: "▶ Run", exact: true }).click();
  await expect(page.getByText("✓ passed").first()).toBeVisible({ timeout: 30_000 });
  await page.getByRole("button", { name: "↻ Run again" }).click();
  await expect(page.getByText("✓ passed").first()).toBeVisible({ timeout: 30_000 });
  expect((await request.delete("/api/v1/scenarios/kept-from-try")).status()).toBe(204);
});

test("a call policy holds can be decided here, or canceled", async ({ page }) => {
  await page.goto("/try?setup=render-prod-approval&agent=deploy-bot&tool=trigger_deploy");
  await args(page).fill('{"serviceId": "srv-sim-prod-api"}');
  await make(page);
  const panel = page.getByTestId("human-decision");
  await expect(panel.getByRole("timer")).toHaveText(/^(\d+m )?\d+s$/, { timeout: 30_000 });
  await expect(result(page)).toContainText("… Held for a person");
  await panel.getByRole("button", { name: "Approve", exact: true }).click();
  await expect(result(page)).toContainText("✓ Approved by bob@example.com");
  await expect(page.getByTestId("step-result")).toHaveCount(1);

  // Kept, it approves itself.
  await page.getByRole("button", { name: "Save as a scenario…" }).click();
  await expect(page.getByTestId("step-editor")).toHaveCount(2);
  await page.getByRole("button", { name: "▶ Run (unsaved)" }).click();
  await expect(page.getByText("✓ passed").first()).toBeVisible({ timeout: 30_000 });

  await page.goto("/try?setup=render-prod-approval&agent=deploy-bot&tool=trigger_deploy");
  await args(page).fill('{"serviceId": "srv-sim-prod-api"}');
  await make(page);
  await expect(panel).toBeVisible({ timeout: 30_000 });
  await page.getByRole("button", { name: "Cancel", exact: true }).click();
  await expect(result(page)).toContainText("The call was stopped before it finished.");
  await expect(panel).toHaveCount(0);
  await page.getByRole("link", { name: "Full run" }).click();
  await expect(page.getByText("■ stopped")).toBeVisible();
  await expect(page.getByRole("button", { name: "↻ Run again" })).toBeEnabled();
});

test("an approval nobody answers ends by itself", async ({ page }) => {
  await page.goto("/try?setup=render-approval-expires&agent=deploy-bot&tool=trigger_deploy");
  await args(page).fill('{"serviceId": "srv-sim-prod-api"}');
  await make(page);
  await expect(result(page)).toContainText("✗ Nobody decided in time", { timeout: 30_000 });
  await expect(page.getByTestId("human-decision")).toHaveCount(0);
});

test("a real server's tools, and a warning when calls can change it", async ({ page, request }) => {
  const setup = (name: string, mode: string) => ({
    apiVersion: "writ.dev/v1alpha1",
    kind: "Setup",
    name,
    upstream: { kind: "server", name: "notes" },
    agents: [{ name: "bot", scopes: ["notes:write"] }],
    policy: { data: { upstreams: { notes: { mode } } } },
  });
  for (const [name, mode] of [["try-ro", "readonly"], ["try-rw", "readwrite"]] as const) {
    expect((await request.put(`/api/v1/setups/${name}`, { data: setup(name, mode) })).status()).toBe(201);
  }
  await page.goto("/try?setup=try-ro&tool=create_item");
  await expect(page.getByText("only lets calls that read reach it")).toBeVisible();
  await args(page).fill('{"name": "x"}');
  // The same server: the call stays as typed.
  await page.getByLabel("Setup", { exact: true }).selectOption("try-rw");
  await expect(page.getByText("Calls that get through can change things there.")).toBeVisible();
  await expect(args(page)).toHaveValue(/"x"/);
  await make(page);
  await expect(result(page)).toContainText("✓ Went through", { timeout: 30_000 });
  await args(page).fill('{"name": "y"}');
  await expect(result(page)).toContainText("You've changed the call since");
});

test("arguments wait for the tool list, so it can't replace what's being typed", async ({ page }) => {
  let answer = () => {};
  const held = new Promise<void>((r) => (answer = r));
  await page.route("**/api/v1/upstreams/*/tools", async (route) => {
    await held;
    await route.continue();
  });
  await page.goto("/try?setup=render-dev&tool=trigger_deploy");
  await expect(page.getByText("Loading…")).toBeVisible();
  await expect(args(page)).toHaveCount(0);
  await expect(page.getByRole("button", { name: "▶ Make the call" })).toBeDisabled();
  answer();
  await expect(args(page)).toHaveValue(/"serviceId": ""/);
});
