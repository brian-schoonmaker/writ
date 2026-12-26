import { expect, test, type Page } from "@playwright/test";

// Setups in front of real MCP servers (writ-dev fake, run as its own process).
const url = "http://127.0.0.1:8807/mcp";

const upstream = (page: Page) => page.getByTestId("upstream");
const pick = (page: Page, option: string) => upstream(page).getByLabel("Upstream", { exact: true }).selectOption(option);

test("set up a server by URL, test it, and run against it", async ({ page, request }) => {
  await page.goto("/setups/new");
  await page.getByLabel("Name", { exact: true }).first().fill("by-url");
  await pick(page, "url");
  await expect(page.getByRole("alert")).toContainText("upstream.url: required");
  await upstream(page).getByLabel("URL", { exact: true }).fill(url);
  await upstream(page).getByLabel("Call it", { exact: true }).fill("items");
  // Scopes and policy follow the name.
  await expect(page.getByTestId("agent-row").getByLabel("Scopes", { exact: true })).toHaveValue("items:destructive");
  await expect(page.locator("#policy-upstreams-items-mode")).toHaveValue("readonly");

  await upstream(page).getByRole("button", { name: "Test connection" }).click();
  const tools = page.getByTestId("tool-summary");
  await expect(tools).toContainText("✓ connected");
  await expect(tools).toContainText("destructive (1) delete_item");
  await expect(tools).toContainText("Writ always denies them");

  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page).toHaveURL(/\/setups\/by-url$/);

  // Read-only: the read goes through, the write doesn't.
  const steps = [
    { name: "read", call: { agent: "deploy-bot", tool: "list_items" }, expect: { outcome: "ok" } },
    { name: "write", call: { agent: "deploy-bot", tool: "create_item", args: { name: "x" } }, expect: { outcome: "denied", textContains: "read-only" } },
  ];
  const put = await request.put("/api/v1/scenarios/by-url", { data: { apiVersion: "writ.dev/v1alpha1", kind: "Scenario", name: "by-url", setup: "by-url", steps } });
  expect(put.status()).toBe(201);
  await page.goto("/scenarios/by-url");
  await expect(page.getByTestId("step-editor").first().getByLabel("Tool", { exact: true }).locator("option", { hasText: "delete_item" })).toHaveCount(1);
  await page.getByRole("button", { name: "▶ Run" }).click();
  await expect(page.getByText("✓ passed").first()).toBeVisible({ timeout: 30_000 });

  await page.goto("/setups");
  await expect(page.getByTestId("setup-item").filter({ hasText: "by-url" })).toContainText("real server, read-only");
});

test("changing things on a real server has to be allowed, and asks a person if policy says so", async ({ page, request }) => {
  await page.goto("/setups/new");
  await page.getByLabel("Name", { exact: true }).first().fill("listed");
  await pick(page, "server:notes");
  const allow = page.getByRole("checkbox", { name: "Allow tools that change things" });
  await expect(allow).not.toBeChecked();

  page.once("dialog", (d) => void d.dismiss());
  await allow.click();
  await expect(allow).not.toBeChecked();
  page.once("dialog", (d) => {
    expect(d.message()).toContain("really happen there");
    void d.accept();
  });
  await allow.click();
  await expect(allow).toBeChecked();
  await expect(page.locator("#policy-upstreams-notes-mode")).toHaveValue("readwrite");

  await page.locator("#policy-upstreams-notes-approval_classes").selectOption({ label: "anything that changes something" });
  await expect(page.getByText("it has no approvers")).toBeVisible();
  await page.locator("#policy-approvers-notes").fill("bob@example.com");
  await expect(page.getByText("it has no approvers")).toHaveCount(0);
  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page).toHaveURL(/\/setups\/listed$/);

  const steps = [
    { name: "write", call: { agent: "deploy-bot", tool: "create_item", args: { name: "x" } }, expect: { waits: true } },
    { approve: { by: "bob@example.com" }, expect: { outcome: "ok" } },
  ];
  const run = await request.post("/api/v1/runs", { data: { scenarioSpec: { apiVersion: "writ.dev/v1alpha1", kind: "Scenario", name: "ask", setup: "listed", steps } } });
  await page.goto(`/runs/${(await run.json()).id}`);
  await expect(page.getByText("✓ passed").first()).toBeVisible({ timeout: 30_000 });

  // The permission was for this server: another one starts read-only.
  await page.goto("/setups/listed");
  await expect(allow).toBeChecked();
  await pick(page, "url");
  await expect(allow).not.toBeChecked();
});

test("a server that can't be reached says why, and a token is kept without being shown", async ({ page, request }) => {
  await page.goto("/setups/new");
  await pick(page, "url");
  await upstream(page).getByLabel("URL", { exact: true }).fill("http://127.0.0.1:9/mcp");
  await upstream(page).getByRole("button", { name: "Test connection" }).click();
  await expect(upstream(page).getByRole("alert")).toContainText("connection refused");

  await upstream(page).getByLabel("Token (if it needs one)", { exact: true }).fill("sk-secret");
  await upstream(page).getByRole("button", { name: "Keep token" }).click();
  await expect(upstream(page).getByRole("button", { name: "Forget token" })).toBeVisible();
  await expect(upstream(page).getByLabel("Token (if it needs one)", { exact: true })).toHaveValue("");
  const body = await (await request.get("/api/v1/upstreams")).text();
  expect(body).toContain("http://127.0.0.1:9/mcp");
  expect(body).not.toContain("sk-secret");
  await upstream(page).getByRole("button", { name: "Forget token" }).click();
  await expect(upstream(page).getByRole("button", { name: "Forget token" })).toHaveCount(0);
});

test("tools a server doesn't label work once the setup says what they do", async ({ page, request }) => {
  await page.goto("/setups/new");
  await page.getByLabel("Name", { exact: true }).first().fill("labelled");
  await pick(page, "url");
  await upstream(page).getByLabel("URL", { exact: true }).fill(url);
  await upstream(page).getByRole("button", { name: "Test connection" }).click();
  const summary = page.getByTestId("tool-summary");
  await expect(summary).toContainText("unknown (1) reset_store");

  const reset = page.getByLabel("What reset_store does");
  await expect(reset.locator("option:checked")).toHaveText("not known: always denied");
  await reset.selectOption("read");
  await expect(summary).toContainText("reset_store");
  await expect(summary).not.toContainText("unknown");

  // Overruling a label the server does give is flagged when it allows more.
  await page.getByLabel("Correct another tool").selectOption("delete_item");
  await page.getByLabel("What delete_item does").selectOption("write");
  await expect(page.getByText("The server calls this tool destructive. Your answer allows more.")).toBeVisible();
  await page.getByLabel("What delete_item does").selectOption("");
  await expect(page.getByText("Your answer allows more")).toHaveCount(0);

  await page.getByRole("button", { name: "Save", exact: true }).click();
  await expect(page).toHaveURL(/\/setups\/labelled$/);
  expect((await (await request.get("/api/v1/setups/labelled")).json()).item.upstream.toolClasses).toEqual({ reset_store: "read" });

  const steps = [{ name: "reset", call: { agent: "deploy-bot", tool: "reset_store" }, expect: { outcome: "ok" } }];
  const run = await request.post("/api/v1/runs", { data: { scenarioSpec: { apiVersion: "writ.dev/v1alpha1", kind: "Scenario", name: "reset", setup: "labelled", steps } } });
  await page.goto(`/runs/${(await run.json()).id}`);
  await expect(page.getByText("✓ passed").first()).toBeVisible({ timeout: 30_000 });

  // It was said about this server: another one starts without it.
  await page.goto("/setups/labelled");
  await expect(reset).toHaveValue("read");
  await upstream(page).getByLabel("URL", { exact: true }).fill("http://127.0.0.1:9/mcp");
  await expect(reset).toHaveCount(0);
});
