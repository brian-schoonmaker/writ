// Starts the dev IdP and `writ lab` with sign-in, for the oidc browser tests.
import { cpSync, mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { spawn } from "node:child_process";

const [port = "8805", idpPort = "8806"] = process.argv.slice(2);
const root = resolve(import.meta.dirname, "../../..");
const ws = mkdtempSync(join(tmpdir(), "writ-lab-oidc-e2e-"));
cpSync(join(root, "scenarios"), ws, { recursive: true });
const secret = "e2e_dev_secret_not_a_secret";
const env = { ...process.env, WRIT_DEV_OIDC_SECRET: secret, WRIT_LAB_OIDC_CLIENT_SECRET: secret };

const idp = spawn(
  join(root, "bin/writ-dev"),
  ["idp", "-listen", `127.0.0.1:${idpPort}`, "-issuer", `http://localhost:${idpPort}`, "-redirect", `http://localhost:${port}/auth/callback`,
    "-users", "alice@example.com,bob@example.com,carol@example.com,mallory@example.net"],
  { stdio: "inherit", env },
);
// Give the IdP a moment; the lab discovers it on first sign-in anyway.
await new Promise((r) => setTimeout(r, 300));
const lab = spawn(
  join(root, "bin/writ"),
  ["lab", "-listen", `127.0.0.1:${port}`, "-public-url", `http://localhost:${port}`, "-oidc-issuer", `http://localhost:${idpPort}`, "-oidc-client-id", "writ", "-dir", ws],
  { stdio: "inherit", env },
);
const stop = () => {
  lab.kill("SIGTERM");
  idp.kill("SIGTERM");
};
process.on("SIGTERM", stop);
process.on("SIGINT", stop);
lab.on("exit", (code) => {
  idp.kill("SIGTERM");
  process.exit(code ?? 0);
});
