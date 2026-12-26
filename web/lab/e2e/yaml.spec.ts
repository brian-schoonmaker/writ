import { expect, test, type APIRequestContext, type Page } from "@playwright/test";

const text = (page: Page) => page.getByLabel("YAML", { exact: true });
const view = (page: Page, name: "Form" | "YAML") => page.getByRole("group", { name: "Edit as" }).getByRole("button", { name });
const save = (page: Page) => page.getByRole("button", { name: "Save", exact: true });
const saved = async (request: APIRequestContext, path: string) => (await (await request.get(`/api/v1/${path}`)).json()).yaml as string;

const setup = (name: string) => `# Hand-written.
apiVersion: writ.dev/v1alpha1
kind: Setup
name: ${name}
upstream: {kind: render-sim}
agents:
  - name: bot # the only one
    scopes: ["render:read"]
`;
const scenario = (name: string, setupFile: string) => `apiVersion: writ.dev/v1alpha1
kind: Scenario
name: ${name}
setup: ${setupFile} # shared
steps:
  # Reading is fine.
  - call: {agent: bot, tool: list_services}
    expect: {outcome: ok}
`;

test("paste a setup as YAML, then edit it in the form: comments stay", async ({ page, request }) => {
  await page.goto("/setups/new");
  await view(page, "YAML").click();
  await expect(text(page)).toHaveValue(/kind: Setup/);
  await text(page).fill("kind: Setup\nname: [");
  await expect(page.getByRole("alert")).toContainText("parse");
  await expect(view(page, "Form")).toBeDisabled();
  await expect(save(page)).toBeDisabled();
  await text(page).fill(setup("pasted"));
  await expect(save(page)).toBeEnabled();
  await save(page).click();
  await expect(page).toHaveURL(/\/setups\/pasted$/);
  expect(await saved(request, "setups/pasted")).toBe(setup("pasted"));

  // The form changes one thing in it.
  await page.getByLabel("Task", { exact: true }).fill("ship v2");
  await view(page, "YAML").click();
  const want = setup("pasted").replace('["render:read"]\n', '["render:read"]\n').replace("bot # the only one\n", "bot # the only one\n    task: ship v2\n");
  await expect(text(page)).toHaveValue(want);
  await save(page).click();
  await expect(page.getByText("Unsaved changes")).toHaveCount(0);
  expect(await saved(request, "setups/pasted")).toBe(want);

  // And the text changes the form.
  await text(page).fill(want.replace("ship v2", "ship v3"));
  await expect(save(page)).toBeEnabled();
  await view(page, "Form").click();
  await expect(page.getByLabel("Task", { exact: true })).toHaveValue("ship v3");
  await view(page, "YAML").click();
  await text(page).fill(want.replace("name: pasted", "name: sneaky"));
  await expect(page.getByRole("alert")).toContainText("Use Rename to change it");
  await expect(save(page)).toBeDisabled();
});

test("edit a scenario as YAML, run it unsaved, and come back to the text", async ({ page, request }) => {
  await request.put("/api/v1/setups/yaml-run", { data: { yaml: setup("yaml-run") } });
  await page.goto("/scenarios/new");
  await view(page, "YAML").click();
  await text(page).fill(setup("oops"));
  await expect(page.getByRole("alert")).toContainText("this page edits a Scenario");
  await text(page).fill(scenario("typed-in", "yaml-run"));
  await page.getByRole("button", { name: "▶ Run (unsaved)" }).click();
  await expect(page.getByText("✓ passed").first()).toBeVisible({ timeout: 30_000 });
  await page.goBack();
  await expect(text(page)).toHaveValue(scenario("typed-in", "yaml-run"));
  await expect(save(page)).toBeEnabled();
  await save(page).click();
  await expect(page).toHaveURL(/\/scenarios\/typed-in$/);
  expect(await saved(request, "scenarios/typed-in")).toBe(scenario("typed-in", "setups/yaml-run.yaml"));
  expect((await request.delete("/api/v1/scenarios/typed-in")).status()).toBe(204);
});

test("rename a setup and its scenario, and duplicate both", async ({ page, request }) => {
  await request.put("/api/v1/setups/before", { data: { yaml: setup("before") } });
  await request.put("/api/v1/scenarios/uses-it", { data: { yaml: scenario("uses-it", "before") } });

  await page.goto("/setups/before");
  await page.getByRole("button", { name: "Rename…" }).click();
  await page.getByLabel("New name").fill("render-dev");
  await page.getByRole("button", { name: "Rename", exact: true }).click();
  await expect(page.getByRole("alert")).toContainText("already exists");
  await page.getByLabel("New name").fill("after");
  await page.getByRole("button", { name: "Rename", exact: true }).click();
  await expect(page).toHaveURL(/\/setups\/after$/);
  await expect(page.getByText("setups/after.yaml")).toBeVisible();
  expect(await saved(request, "scenarios/uses-it")).toBe(scenario("uses-it", "setups/after.yaml"));

  await page.getByRole("button", { name: "Duplicate" }).click();
  await expect(page.getByLabel("Name", { exact: true }).first()).toHaveValue("after-copy");
  await expect(page.getByTestId("agent-row").getByLabel("Name", { exact: true })).toHaveValue("bot");
  await save(page).click();
  await expect(page).toHaveURL(/\/setups\/after-copy$/);

  await page.goto("/scenarios/uses-it");
  await page.getByRole("button", { name: "Rename…" }).click();
  await page.getByLabel("New name").fill("still-uses-it");
  await page.getByLabel("New name").press("Enter");
  await expect(page).toHaveURL(/\/scenarios\/still-uses-it$/);
  await page.getByRole("button", { name: "Duplicate" }).click();
  await expect(page.getByLabel("Name", { exact: true })).toHaveValue("still-uses-it-copy");
  await expect(page.getByLabel("Setup", { exact: true })).toHaveValue("after");
  page.once("dialog", (d) => void d.accept());
  await page.goto("/scenarios");
  expect((await request.delete("/api/v1/scenarios/still-uses-it")).status()).toBe(204);
});

test("a file that doesn't even parse is listed, and can be fixed", async ({ page, request }) => {
  await page.goto("/setups");
  await expect(page.getByText("setups/broken.yaml doesn't load")).toBeVisible();
  await page.getByRole("link", { name: "Open setups/broken.yaml" }).click();
  await expect(text(page)).toHaveValue("kind: Setup\nname: [\n");
  await expect(page.getByRole("alert")).toContainText("parse");
  await expect(save(page)).toBeDisabled();
  await text(page).fill(setup("mended"));
  await expect(save(page)).toBeEnabled();
  await save(page).click();
  await expect(page).toHaveURL(/\/setups\/mended$/);
  await expect(page.getByText("setups/broken.yaml")).toBeVisible();
  expect(await saved(request, "setups/mended")).toBe(setup("mended"));
});
