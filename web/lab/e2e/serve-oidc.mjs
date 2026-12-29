// Starts every Writ site as a team would have them, linked to each other: the
// dev IdP, `writ lab` with sign-in, a gateway with its approvals site, and the
// inbox. The gateway holds calls to create_item for bob. Its admin token is in
// e2e/sites.spec.ts too.
import { cpSync, mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { execFileSync, spawn } from "node:child_process";

const [port = "8805", idpPort = "8806", approvalsPort = "8808", inboxPort = "8809", gatewayPort = "8810", adminPort = "8811"] = process.argv.slice(2);
const root = resolve(import.meta.dirname, "../../..");
const ws = mkdtempSync(join(tmpdir(), "writ-lab-oidc-e2e-"));
cpSync(join(root, "scenarios"), ws, { recursive: true });
const secret = "e2e_dev_secret_not_a_secret";
const env = { ...process.env, WRIT_DEV_OIDC_SECRET: secret, WRIT_LAB_OIDC_CLIENT_SECRET: secret, WRIT_OIDC_CLIENT_SECRET: secret, WRIT_APPROVALS_WEBHOOK: `http://127.0.0.1:${inboxPort}/hook` };
const sites = { Lab: port, Approvals: approvalsPort, Inbox: inboxPort };
const links = (self, flag = "-site-link") => Object.entries(sites).flatMap(([name, p]) => (name === self ? [] : [flag, `${name}=http://localhost:${p}`]));

const idp = spawn(
  join(root, "bin/writ-dev"),
  ["idp", "-listen", `127.0.0.1:${idpPort}`, "-issuer", `http://localhost:${idpPort}`, "-redirect", `http://localhost:${port}/auth/callback,http://localhost:${approvalsPort}/callback`,
    "-users", "alice@example.com,bob@example.com,carol@example.com,mallory@example.net"],
  { stdio: "inherit", env },
);
// Give the IdP a moment; the lab discovers it on first sign-in anyway.
await new Promise((r) => setTimeout(r, 300));
const lab = spawn(
  join(root, "bin/writ"),
  ["lab", "-listen", `127.0.0.1:${port}`, "-public-url", `http://localhost:${port}`, "-oidc-issuer", `http://localhost:${idpPort}`, "-oidc-client-id", "writ", "-dir", ws, ...links("Lab")],
  { stdio: "inherit", env },
);
const data = mkdtempSync(join(tmpdir(), "writ-gateway-e2e-"));
const settings = { upstreams: { fake: { mode: "readwrite", approval_classes: ["write"], approval_timeout_seconds: 60 } }, approvers: { fake: ["bob@example.com"] } };
writeFileSync(join(data, "settings.json"), JSON.stringify(settings));
execFileSync(join(root, "bin/writ"), ["policy", "build", "-dir", join(root, "policies"), "-settings", join(data, "settings.json"), "-out", join(data, "bundle.tar.gz")]);
const inbox = spawn(join(root, "bin/writ-dev"), ["inbox", "-listen", `127.0.0.1:${inboxPort}`, ...links("Inbox")], { stdio: "inherit", env });
const gateway = spawn(
  join(root, "bin/writ"),
  ["serve", "-listen", `127.0.0.1:${gatewayPort}`, "-upstream-name", "fake", "-upstream-cmd", `${join(root, "bin/writ-dev")} fake`, "-audit-db", join(data, "audit.db"),
    "-policy-config", join(root, "deploy/opa/local.yaml"), "-identity-dir", data, "-admin-listen", `127.0.0.1:${adminPort}`, "-approvals-listen", `127.0.0.1:${approvalsPort}`,
    "-oidc-issuer", `http://localhost:${idpPort}`, "-approvals-webhook-env", "WRIT_APPROVALS_WEBHOOK", ...links("Approvals", "-approvals-site-link")],
  { stdio: "inherit", env: { ...env, WRIT_ADMIN_TOKEN: "e2e-admin-token-not-a-secret", WRIT_POLICY_BUNDLE: join(data, "bundle.tar.gz") } },
);
const others = [idp, inbox, gateway];
const stop = () => [lab, ...others].forEach((p) => p.kill("SIGTERM"));
process.on("SIGTERM", stop);
process.on("SIGINT", stop);
lab.on("exit", (code) => {
  others.forEach((p) => p.kill("SIGTERM"));
  process.exit(code ?? 0);
});
