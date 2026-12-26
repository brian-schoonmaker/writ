// Starts `writ lab` on a fresh copy of scenarios/ for the browser tests, with
// two real MCP servers to use: one listed as a command, one by URL.
import { cpSync, mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { spawn } from "node:child_process";

const [port = "8802", mcpPort = "8807"] = process.argv.slice(2);
const root = resolve(import.meta.dirname, "../../..");
const ws = mkdtempSync(join(tmpdir(), "writ-lab-e2e-"));
cpSync(join(root, "scenarios"), ws, { recursive: true });
// A file someone left broken, for yaml.spec.ts to fix.
writeFileSync(join(ws, "setups/broken.yaml"), "kind: Setup\nname: [\n");
process.stdout.write(`workspace ${ws}\n`);
const fake = [join(root, "bin/writ-dev"), "fake"];
const servers = join(mkdtempSync(join(tmpdir(), "writ-lab-e2e-servers-")), "servers.yaml");
writeFileSync(servers, JSON.stringify({ servers: [{ name: "notes", description: "Team notes", command: fake }] }));
const mcp = spawn(fake[0], [fake[1], "-listen", `127.0.0.1:${mcpPort}`], { stdio: "inherit" });
const lab = spawn(join(root, "bin/writ"), ["lab", "-servers", servers, "-listen", `127.0.0.1:${port}`, "-dir", ws], { stdio: "inherit" });
const stop = () => {
  lab.kill("SIGTERM");
  mcp.kill("SIGTERM");
};
process.on("SIGTERM", stop);
process.on("SIGINT", stop);
lab.on("exit", (code) => {
  mcp.kill("SIGTERM");
  process.exit(code ?? 0);
});
