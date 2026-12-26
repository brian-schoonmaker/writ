import { expect, test } from "@playwright/test";
import { expectFits, phone } from "./phone";

test.use({ viewport: phone });

test("every page of the lab fits a phone", async ({ page }) => {
  const pages: [string, string][] = [
    ["/tour", "Next:"],
    ["/try?setup=render-dev&agent=deploy-bot&tool=create_web_service", "What it takes"],
    ["/scenarios", "sso-approval"],
    ["/scenarios/sso-approval", "Add a step"],
    ["/scenarios/audit-tamper", "Add a step"],
    ["/setups", "render-dev"],
    ["/setups/render-prod-approval", "Advanced"],
    ["/setups/memory", "Advanced"],
    ["/compare?scenario=scoped-tokens", "Compare"],
    ["/runs", "Runs"],
    ["/file?path=setups/broken.yaml", "Saved exactly"],
  ];
  for (const [path, text] of pages) {
    await page.goto(path);
    await expect(page.getByRole("main").getByText(text).first()).toBeVisible();
    await expectFits(page);
  }
});

test("a run, a decision, and a comparison fit too", async ({ page }) => {
  await page.goto("/scenarios");
  await page.getByRole("button", { name: "Run sso-approval" }).click();
  await expect(page.getByText("✓ passed").first()).toBeVisible({ timeout: 30_000 });
  for (const d of await page.locator("details > summary").all()) await d.click();
  await expectFits(page);

  await page.goto("/try?setup=render-prod-approval&tool=trigger_deploy");
  await page.getByLabel("Arguments (JSON)", { exact: true }).fill('{"serviceId": "srv-sim-prod-api"}');
  await page.getByRole("button", { name: "▶ Make the call" }).click();
  await expect(page.getByTestId("human-decision")).toBeVisible({ timeout: 30_000 });
  await expectFits(page);
  await page.getByRole("button", { name: "Deny", exact: true }).click();
  await expect(page.getByText("✗ Denied by bob@example.com")).toBeVisible();

  await page.goto("/compare?scenario=scoped-tokens");
  await page.getByRole("button", { name: /^▶ Compare/ }).click();
  await expect(page.getByTestId("compare-row").first()).toBeVisible({ timeout: 30_000 });
  await expectFits(page);
});

test("long names without spaces fit", async ({ page }) => {
  const long = "x".repeat(120);
  await page.goto("/try?setup=render-dev&agent=deploy-bot&tool=trigger_deploy");
  await page.getByLabel("Arguments (JSON)", { exact: true }).fill(JSON.stringify({ serviceId: long }));
  await page.getByRole("button", { name: "▶ Make the call" }).click();
  await expect(page.getByTestId("step-result")).toContainText(long, { timeout: 30_000 });
  for (const d of await page.locator("details > summary").all()) await d.click();
  await expectFits(page);
  await page.getByRole("link", { name: "Save as a scenario" }).or(page.getByRole("button", { name: "Save as a scenario" })).click();
  await expect(page.getByTestId("step-editor").first()).toBeVisible();
  await page.getByLabel("Name", { exact: true }).fill(long);
  await expectFits(page);
});

test("the menu stays usable on a phone", async ({ page }) => {
  await page.goto("/setups");
  await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: "Runs" }).click();
  await expect(page.getByRole("heading", { name: "Runs" })).toBeVisible();
});
