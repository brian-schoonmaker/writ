import { execFile, execFileSync } from "node:child_process";
import { resolve } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { expectFits, phone } from "./phone";

// The sites a team has, linked to each other (e2e/serve-oidc.mjs).
const inbox = "http://localhost:8809";
const gateway = "http://127.0.0.1:8810/mcp";
const admin = "http://127.0.0.1:8811";

const others = (page: Page) => page.getByRole("navigation", { name: "Other sites" });
const look = (page: Page) =>
  page.evaluate(() => {
    const style = (sel: string, ...props: string[]) => {
      const e = document.querySelector(sel);
      return e && props.map((p) => getComputedStyle(e).getPropertyValue(p));
    };
    return [style("body", "background-color", "color", "font-family"), style(".topbar", "background-color", "padding"), style(".brand-mark", "background-color", "width")];
  });

/** An agent asks for something policy holds; it waits until someone decides. */
function ask(): Promise<string> {
  const bin = resolve(import.meta.dirname, "../../../bin");
  const token = execFileSync(resolve(bin, "writ"), ["token", "issue", "-url", admin, "-agent", "e2e-bot", "-for", "alice", "-scope", "fake:write", "-q"], {
    env: { ...process.env, WRIT_ADMIN_TOKEN: "e2e-admin-token-not-a-secret" },
    encoding: "utf8",
  }).trim();
  return new Promise((done) => execFile(resolve(bin, "writ-dev"), ["call", "-url", gateway, "-token", token, "-timeout", "50s", "create_item", JSON.stringify({ name: "a-very-long-name-".repeat(8) })], (_err, out, err) => done(out + err)));
}

test("from the inbox to the approvals site to the lab, looking the same and fitting a phone", async ({ page }) => {
  await page.setViewportSize(phone);
  const answer = ask();
  await page.goto(inbox);
  const message = page.getByText("create_item").first();
  await expect(message).toBeVisible({ timeout: 15_000 });
  await expectFits(page);
  const looks = [await look(page)];

  await others(page).getByRole("link", { name: "Approvals" }).click();
  await expect(page.getByRole("heading", { name: "Sign in as" })).toBeVisible();
  await expectFits(page);
  looks.push(await look(page));
  await page.getByRole("link", { name: "bob@example.com" }).click();
  await expect(page.getByRole("heading", { name: "Waiting for approval" })).toBeVisible();
  await expect(page.getByRole("link", { name: "Requests" })).toHaveAttribute("aria-current", "page");
  await expectFits(page);
  looks.push(await look(page));

  await page.getByRole("link", { name: /create_item on fake/ }).click();
  await expect(page.getByRole("heading", { name: "Why it needs approval" })).toBeVisible();
  await expectFits(page);
  await page.getByRole("button", { name: "Approve" }).click();
  await expect(page.getByText("approved", { exact: true })).toBeVisible();
  expect(await answer).toContain("a-very-long-name");

  await page.getByRole("link", { name: "Dashboard" }).click();
  await expect(page.getByRole("heading", { name: "Recent calls" })).toBeVisible();
  await expectFits(page);

  await others(page).getByRole("link", { name: "Lab" }).click();
  await page.getByRole("link", { name: "bob@example.com" }).click();
  await expect(page.getByTestId("signed-in-as")).toBeVisible();
  await expectFits(page);
  looks.push(await look(page));
  await expect(others(page).getByRole("link", { name: "Inbox" })).toHaveAttribute("href", inbox);
  for (const l of looks) expect(l).toEqual(looks[0]);
  await expect(page.getByRole("navigation", { name: "Main" })).toBeVisible();
});
