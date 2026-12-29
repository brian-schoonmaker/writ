import { defineConfig, devices } from "@playwright/test";

// Runs the console against real servers, built first
// (make lab-ui && go build -o bin/ ./cmd/...):
//   local: `writ lab` as on a developer's machine (loopback, no sign-in), on
//          a throwaway copy of scenarios/;
//   oidc:  `writ lab` as a team would run it, with sign-in through the dev
//          IdP (writ-dev idp) and the lab policy deciding who may do what,
//          next to the approvals site and the dev inbox.
const local = 8802;
const oidc = 8805;
const idp = 8806;
const approvals = 8808; // also in e2e/sites.spec.ts, as are the next three
const inbox = 8809;
const gateway = 8810;
const admin = 8811;
const mcp = 8807; // also in e2e/servers.spec.ts

export default defineConfig({
  testDir: "e2e",
  timeout: 60_000,
  fullyParallel: false,
  workers: 1,
  reporter: process.env.CI ? [["list"], ["html", { open: "never" }]] : "list",
  use: { trace: "retain-on-failure" },
  projects: [
    { name: "local", testIgnore: /(oidc|sites)\.spec\.ts/, use: { ...devices["Desktop Chrome"], baseURL: `http://localhost:${local}` } },
    { name: "oidc", testMatch: /(oidc|sites)\.spec\.ts/, use: { ...devices["Desktop Chrome"], baseURL: `http://localhost:${oidc}` } },
  ],
  webServer: [
    { command: `node e2e/serve.mjs ${local} ${mcp}`, url: `http://localhost:${local}/api/v1/health`, reuseExistingServer: false, timeout: 30_000 },
    { command: `node e2e/serve-oidc.mjs ${oidc} ${idp} ${approvals} ${inbox} ${gateway} ${admin}`, url: `http://localhost:${oidc}/api/v1/health`, reuseExistingServer: false, timeout: 30_000 },
  ],
});
