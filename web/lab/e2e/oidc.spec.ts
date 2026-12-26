import { expect, test, type Page } from "@playwright/test";

// The lab as a team runs it: sign-in, and the lab policy (operators alice
// and bob; viewers @example.com) deciding what each person may do.

async function signInAs(page: Page, email: string, path = "/scenarios") {
  await page.goto(path);
  // The console asks the API, gets 401, and sends us to the IdP's page.
  await expect(page).toHaveTitle("Sign in · Writ dev sign-in");
  await page.getByRole("link", { name: email, exact: true }).click();
  await expect(page.getByTestId("signed-in-as")).toHaveText(email);
}

test("signed out, the console sends you to sign in, and back", async ({ page }) => {
  await signInAs(page, "bob@example.com", "/scenarios/sso-approval");
  await expect(page).toHaveURL(/\/scenarios\/sso-approval$/);
  await expect(page.getByRole("button", { name: "Save", exact: true })).toBeVisible();

  // Signed out, the console reloads, the API says 401, and you're back at
  // the IdP. (Wait for that redirect rather than racing it with a goto.)
  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(page).toHaveTitle("Sign in · Writ dev sign-in");
  expect((await page.request.get("/api/v1/scenarios")).status()).toBe(401);
});

test("an operator decides waiting calls as themself", async ({ page, request }) => {
  await signInAs(page, "bob@example.com");
  // Unauthenticated API calls are refused.
  expect((await request.get("/api/v1/scenarios")).status()).toBe(401);

  await page.goto("/tour/4");
  await page.getByRole("button", { name: "▶ Start the deploy" }).click();
  const panel = page.getByTestId("human-decision");
  const as = panel.getByLabel("Decide as", { exact: true });
  await expect(as).toHaveValue("bob@example.com");
  await expect(as).toHaveAttribute("readonly", "");
  await panel.getByRole("button", { name: "Approve", exact: true }).click();
  await expect(page.getByText("✓ passed").first()).toBeVisible({ timeout: 30_000 });
  await expect(page.getByTestId("step-result").nth(1).locator('[data-stage="approval"]')).toContainText("approved by bob@example.com");
});

test("a viewer may look but not change or run anything", async ({ page }) => {
  await signInAs(page, "carol@example.com");
  await expect(page.getByText("viewer", { exact: true })).toBeVisible();
  await expect(page.getByTestId("scenario-item")).toHaveCount(11);
  await expect(page.getByRole("button", { name: /^Run / })).toHaveCount(0);
  await expect(page.getByRole("link", { name: "New scenario" })).toHaveCount(0);
  await page.goto("/setups/render-dev");
  await expect(page.getByRole("button", { name: "Save", exact: true })).toBeDisabled();
});

test("a shared lab doesn't offer servers by URL unless it's told to", async ({ page }) => {
  await signInAs(page, "bob@example.com", "/setups/new");
  const upstream = page.getByTestId("upstream").getByLabel("Upstream", { exact: true });
  await expect(upstream.locator("option", { hasText: "none set up in this lab" })).toHaveCount(1);
  await expect(upstream.locator('option[value="url"]')).toHaveCount(0);
});

test("someone the policy doesn't list is refused, with the reason", async ({ page }) => {
  await signInAs(page, "mallory@example.net");
  await expect(page.getByRole("alert").first()).toContainText("isn't a lab viewer or operator");
});
