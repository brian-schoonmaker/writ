import { expect, test } from "@playwright/test";

// Answers to checks can arrive out of order. One about an older draft must not
// replace the one about what's on the screen.
for (const { what, path, name, item } of [
  { what: "setup", path: "/setups/new", name: "Setup", item: { upstream: { kind: "fake" } } },
  { what: "scenario", path: "/scenarios/new", name: "Scenario", item: { setup: "generic", steps: [] } },
]) {
  test(`a late answer about an older ${what} is dropped`, async ({ page }) => {
    let release = () => {};
    const held = new Promise<void>((done) => {
      release = done;
    });
    await page.route("**/api/v1/validate", async (route) => {
      const draft = route.request().postDataJSON() as { name: string };
      if (draft.name === "old") await held;
      const ok = draft.name !== "old";
      await route.fulfill({ json: { ok, kind: name, parsed: { ...item, name: draft.name }, problems: ok ? [] : ["about the old draft"], warnings: ok ? ["about the new draft"] : [] } });
    });
    await page.goto(path);
    const field = page.getByLabel("Name", { exact: true }).first();

    const asked = page.waitForRequest((r) => r.url().endsWith("/validate") && r.postData()?.includes('"name":"old"') === true);
    await field.fill("old");
    await asked;
    await field.fill("new");
    await expect(page.getByText("about the new draft")).toBeVisible();

    const answered = page.waitForResponse((r) => r.url().endsWith("/validate") && r.request().postData()?.includes('"name":"old"') === true);
    release();
    await (await answered).finished();
    // The page has the old answer by now; give it a moment to use it.
    await page.waitForTimeout(200);
    await expect(page.getByText("about the new draft")).toBeVisible();
    await expect(page.getByText("about the old draft")).toHaveCount(0);
  });
}
