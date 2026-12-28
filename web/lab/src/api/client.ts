// A typed client for the lab API (/api/v1). Types come from the OpenAPI
// document (npm run gen:api), so the console and the server can't drift
// apart without the build noticing.
import type { components } from "./schema";

type S = components["schemas"];
export type Setup = S["Setup"];
export type Upstream = S["Upstream"];
export type Agent = NonNullable<Setup["agents"]>[number];
export type Scenario = S["Scenario"];
export type Step = S["Step"];
export type Expect = NonNullable<Step["expect"]>;
export type Tool = S["Tool"];
type RunSummary = S["RunSummary"];
export type Run = S["Run"];
export type Result = S["Result"];
export type StepResult = S["StepResult"];
export type CallResult = S["CallResult"];
export type Span = S["Span"];
export type Invalid = S["Invalid"];
export type HumanPrompt = S["HumanPrompt"];
type Decision = S["Decision"];
type TextFile = S["TextFile"];
export type DecisionReply = S["DecisionReply"];

interface SetupItem {
  file: string;
  setup: Setup;
}
interface ScenarioItem {
  file: string;
  setupName: string;
  scenario: Scenario;
}
interface FileView<T> {
  file: string;
  item: T;
  yaml: string;
}
export interface Validation {
  ok: boolean;
  kind?: string;
  /** What was checked, if it's valid. */
  parsed?: Setup | Scenario;
  problems?: string[];
  /** Allowed, but probably a mistake. */
  warnings?: string[];
}
/** What a setup's upstream can be in this lab. */
interface Upstreams {
  servers: { name: string; description?: string; type: "url" | "command" }[];
  /** Whether setups may use any server by URL. */
  urls: boolean;
  /** URLs a token is kept for. */
  tokens: string[];
}
/** How the lab runs and what the visitor may do (GET /api/v1/me). */
export interface Me {
  mode: "local" | "oidc";
  user?: { email: string; name?: string };
  can: { view?: boolean; edit?: boolean; run?: boolean; decide?: boolean };
  /** Other Writ sites to link to. */
  sites?: { name: string; url: string }[];
  login?: string;
}

export interface RunRequest {
  scenario?: string;
  scenarioSpec?: Scenario;
  setup?: string;
  setupSpec?: Setup;
}

/** An error response from the API, with each problem of an invalid file. */
export class ApiError extends Error {
  constructor(
    public status: number,
    message: string,
    public problems: string[] = [],
  ) {
    super(message);
  }
}

const base = "/api/v1";

async function request<T>(method: string, path: string, body?: unknown, headers: Record<string, string> = {}): Promise<T> {
  const init: RequestInit = { method, headers };
  if (body !== undefined) {
    init.headers = { ...headers, "Content-Type": "application/json" };
    init.body = JSON.stringify(body);
  }
  const res = await fetch(base + path, init);
  if (res.status === 401) {
    // Signed out (or the session expired): sign in, then come back here.
    window.location.assign(`/auth/login?next=${encodeURIComponent(window.location.pathname + window.location.search)}`);
    throw new ApiError(401, "Signing in…");
  }
  if (res.status === 204) return undefined as T;
  const text = await res.text();
  let data: unknown;
  try {
    data = text ? JSON.parse(text) : undefined;
  } catch {
    // Not from the API: a proxy's error page, or a path it doesn't serve.
    throw new ApiError(res.status, `The lab gave an unexpected answer (${`${res.status} ${res.statusText}`.trim()})`);
  }
  if (!res.ok) {
    const e = (data ?? {}) as { error?: string; problems?: string[] };
    throw new ApiError(res.status, e.error ?? res.statusText, e.problems ?? []);
  }
  return data as T;
}

const enc = encodeURIComponent;

/** Creating never replaces: 409 if the name is taken. */
const createOnly = { "If-None-Match": "*" };

export const api = {
  me: () => request<Me>("GET", "/me"),
  signOut: async () => {
    const res = await fetch("/auth/logout", { method: "POST", headers: { "Content-Type": "application/json" }, body: "{}" });
    if (!res.ok) throw new ApiError(res.status, `${res.status} ${res.statusText}`.trim());
  },
  setups: () => request<{ items: SetupItem[]; invalid: Invalid[] }>("GET", "/setups"),
  setup: (name: string) => request<FileView<Setup>>("GET", `/setups/${enc(name)}`),
  saveSetup: (s: Setup, create: boolean) => request<FileView<Setup>>("PUT", `/setups/${enc(s.name)}`, s, create ? createOnly : {}),
  saveSetupYaml: (name: string, yaml: string, create: boolean) => request<FileView<Setup>>("PUT", `/setups/${enc(name)}`, { yaml }, create ? createOnly : {}),
  renameSetup: (name: string, to: string) => request<FileView<Setup>>("POST", `/setups/${enc(name)}/rename`, { name: to }),
  deleteSetup: (name: string) => request<void>("DELETE", `/setups/${enc(name)}`),

  scenarios: () => request<{ items: ScenarioItem[]; invalid: Invalid[] }>("GET", "/scenarios"),
  scenario: (name: string) =>
    request<FileView<Scenario> & { setupName: string }>("GET", `/scenarios/${enc(name)}`),
  saveScenario: (s: Scenario, create: boolean) =>
    request<FileView<Scenario> & { setupName: string }>("PUT", `/scenarios/${enc(s.name)}`, s, create ? createOnly : {}),
  saveScenarioYaml: (name: string, yaml: string, create: boolean) =>
    request<FileView<Scenario> & { setupName: string }>("PUT", `/scenarios/${enc(name)}`, { yaml }, create ? createOnly : {}),
  renameScenario: (name: string, to: string) => request<FileView<Scenario>>("POST", `/scenarios/${enc(name)}/rename`, { name: to }),
  deleteScenario: (name: string) => request<void>("DELETE", `/scenarios/${enc(name)}`),

  /** A setup or scenario file's text, whether or not it loads. */
  file: (path: string) => request<TextFile>("GET", `/file?path=${enc(path)}`),
  saveFile: (path: string, yaml: string) => request<TextFile>("PUT", `/file?path=${enc(path)}`, { yaml }),
  validateYaml: (yaml: string) => request<Validation>("POST", "/validate", { yaml }),
  /** The YAML that saving this would write. */
  previewYaml: (item: Setup | Scenario) => request<{ yaml: string }>("POST", "/yaml", item),
  validate: (item: Setup | Scenario) => request<Validation>("POST", "/validate", item),
  tools: (kind: string) => request<{ kind: string; tools: Tool[] }>("GET", `/upstreams/${enc(kind)}/tools`),
  upstreams: () => request<Upstreams>("GET", "/upstreams"),
  connect: (u: Upstream) => request<{ tools: Tool[] }>("POST", "/upstreams/connect", u),
  setToken: (url: string, token: string) => request<void>("PUT", "/upstreams/token", { url, token }),
  policyPreview: (data: Record<string, unknown>, upstream: Upstream) =>
    request<{ data: Record<string, unknown> }>("POST", "/policy/preview", { data, upstream }),

  startRun: (req: RunRequest) => request<RunSummary>("POST", "/runs", req),
  runs: () => request<{ runs: RunSummary[] }>("GET", "/runs"),
  run: (id: string) => request<Run>("GET", `/runs/${enc(id)}`),
  cancelRun: (id: string) => request<void>("POST", `/runs/${enc(id)}/cancel`, {}),
  decide: (id: string, d: Decision) => request<DecisionReply>("POST", `/runs/${enc(id)}/decisions`, d),
};

/**
 * Follows a run's server-sent events: onStep for each finished step (earlier
 * ones first), onHuman when a human step waits for a person, then onDone
 * with the result. Returns a function that stops
 * following.
 */
export function followRun(
  id: string,
  onStep: (s: StepResult) => void,
  onDone: (r: Result) => void,
  onError: (message: string) => void = () => {},
  onHuman: (p: HumanPrompt) => void = () => {},
): () => void {
  const es = new EventSource(`${base}/runs/${enc(id)}/events`);
  es.addEventListener("step", (e) => onStep(JSON.parse((e as MessageEvent<string>).data) as StepResult));
  es.addEventListener("human", (e) => onHuman(JSON.parse((e as MessageEvent<string>).data) as HumanPrompt));
  es.addEventListener("done", (e) => {
    onDone(JSON.parse((e as MessageEvent<string>).data) as Result);
    es.close();
  });
  es.onerror = () => {
    if (es.readyState === EventSource.CLOSED) onError("lost the connection to the lab");
  };
  return () => es.close();
}
