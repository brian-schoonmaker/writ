import { expect, test } from "@playwright/test";

test("the tour runs each stop for real", async ({ page }) => {
  await page.goto("/scenarios");
  await page.getByRole("link", { name: "Take the 5-minute tour" }).click();
  await expect(page.getByRole("heading", { name: "What Writ does" })).toBeVisible();
  await expect(page.getByRole("list", { name: "The path every call takes" }).getByRole("listitem")).toHaveCount(6);

  await page.getByRole("button", { name: /Next: Agents get scoped identities/ }).click();
  await expect(page).toHaveURL(/\/tour\/2$/);
  await page.getByRole("button", { name: "▶ Run scoped-tokens" }).click();
  await expect(page.getByText("✓ passed").first()).toBeVisible({ timeout: 30_000 });
  await expect(page.getByTestId("step-result")).toHaveCount(4);

  await page.goto("/tour/4");
  await page.getByRole("button", { name: "▶ Start the deploy" }).click();
  const panel = page.getByTestId("human-decision");
  await panel.getByLabel("Decide as", { exact: true }).fill("mallory@example.net");
  await panel.getByRole("button", { name: "Approve", exact: true }).click();
  await expect(panel.getByRole("alert")).toContainText("is not an approver");
  await panel.getByLabel("Decide as", { exact: true }).fill("bob@example.com");
  await panel.getByRole("button", { name: "Approve", exact: true }).click();
  await expect(page.getByText("✓ passed").first()).toBeVisible({ timeout: 30_000 });

  // The tour's own scenario isn't saved, but its run can still be edited.
  await page.getByRole("link", { name: "Open this run" }).click();
  await page.getByRole("link", { name: "Edit scenario" }).click();
  await expect(page.getByLabel("Name", { exact: true })).toHaveValue("tour-be-the-approver");
  page.once("dialog", (d) => void d.accept());

  await page.goto("/tour/6");
  await page.getByRole("button", { name: "▶ Compare" }).click();
  await expect(page.getByRole("heading", { name: /steps? behaves? differently/ })).toBeVisible({ timeout: 30_000 });

  await page.goto("/tour/7");
  await expect(page.getByRole("link", { name: "New scenario →" })).toBeVisible();
});

test("the banner can be dismissed", async ({ page }) => {
  await page.goto("/scenarios");
  await page.getByRole("button", { name: "Dismiss" }).click();
  await page.reload();
  await expect(page.getByRole("link", { name: "Take the 5-minute tour" })).toHaveCount(0);
});
