import { defineConfig, devices } from "@playwright/test";

// Runs the console against a real `writ lab` (bin/writ, with the console
// embedded) serving a throwaway copy of the repository's scenarios.
// Build first: make lab-ui && go build -o bin/ ./cmd/...
const port = 8802;

export default defineConfig({
  testDir: "e2e",
  timeout: 60_000,
  fullyParallel: false,
  workers: 1,
  reporter: process.env.CI ? [["list"], ["html", { open: "never" }]] : "list",
  use: { baseURL: `http://localhost:${port}`, trace: "retain-on-failure" },
  projects: [{ name: "chromium", use: { ...devices["Desktop Chrome"] } }],
  webServer: {
    command: `node e2e/serve.mjs ${port}`,
    url: `http://localhost:${port}/api/v1/health`,
    reuseExistingServer: false,
    timeout: 30_000,
  },
});
