// Starts `writ lab` on a fresh copy of scenarios/ for the browser tests.
import { cpSync, mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { spawn } from "node:child_process";

const port = process.argv[2] ?? "8802";
const root = resolve(import.meta.dirname, "../../..");
const ws = mkdtempSync(join(tmpdir(), "writ-lab-e2e-"));
cpSync(join(root, "scenarios"), ws, { recursive: true });
process.stdout.write(`workspace ${ws}\n`);
const lab = spawn(join(root, "bin/writ"), ["lab", "-listen", `127.0.0.1:${port}`, "-dir", ws], { stdio: "inherit" });
const stop = () => lab.kill("SIGTERM");
process.on("SIGTERM", stop);
process.on("SIGINT", stop);
lab.on("exit", (code) => process.exit(code ?? 0));
