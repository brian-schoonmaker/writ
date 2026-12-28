// The policy settings a setup can change (policies/writ/data.json), how
// they're edited, and how an edit becomes an override. Pure, and tested.

export type Data = Record<string, unknown>;

type SettingKind = "bool" | "enum" | "choice" | "list" | "number" | "map";

export interface Setting {
  path: string[];
  label: string;
  kind: SettingKind;
  help: string;
  /** For enum, values; for choice, values as JSON. */
  options?: { value: string; label: string }[];
}

interface SettingGroup {
  id: string;
  title: string;
  settings: Setting[];
}

const modes = [
  { value: "readwrite", label: "read and write" },
  { value: "readonly", label: "read-only" },
];

const environmentSettings = (u: string): Setting[] => [
  { path: ["upstreams", u, "protected_environments"], label: "Protected environments", kind: "list", help: "Destructive calls on targets in these environments are denied or need approval." },
  {
    path: ["upstreams", u, "protected_action"],
    label: "In protected environments",
    kind: "enum",
    options: [
      { value: "deny", label: "deny destructive calls" },
      { value: "approve", label: "ask a human" },
    ],
    help: "Anything other than asking a human denies.",
  },
  { path: ["upstreams", u, "environments"], label: "Environments", kind: "map", help: "Environment IDs and the names policy uses for them." },
];

/** Every editable setting: general ones, then per upstream. */
export function settingGroups(upstreams: string[]): SettingGroup[] {
  const groups: SettingGroup[] = [
    {
      id: "general",
      title: "General",
      settings: [
        { path: ["allow_anonymous"], label: "Calls without a token", kind: "bool", help: "Whether calls without a Writ agent token are allowed. Production: off." },
        { path: ["default_mode"], label: "Default mode", kind: "enum", options: modes, help: "For upstreams that don't set their own mode." },
      ],
    },
  ];
  for (const u of upstreams) {
    // Environments come from looking targets up, which only the Render
    // adapter does; elsewhere these settings would do nothing.
    const lookups = u === "render";
    groups.push({
      id: u,
      title: u,
      settings: [
        { path: ["upstreams", u, "mode"], label: "Mode", kind: "enum", options: modes, help: "Read-only denies write and destructive tools, whatever tokens allow." },
        {
          path: ["upstreams", u, "approval_classes"],
          label: "Ask a person before",
          kind: "choice",
          options: [
            { value: "[]", label: "nothing" },
            { value: '["destructive"]', label: "destructive calls" },
            { value: '["write","destructive"]', label: "anything that changes something" },
            { value: '["read","write","destructive"]', label: "every call" },
          ],
          help: "These calls wait for an approver, whatever they touch.",
        },
        ...(lookups ? environmentSettings(u) : []),
        { path: ["upstreams", u, "approval_timeout_seconds"], label: "Approval timeout (seconds)", kind: "number", help: "How long a call waits for a human before it's denied." },
        { path: ["approvers", u], label: "Approvers", kind: "list", help: "Emails or @domains who may approve. The person an agent acts for never may." },
      ],
    });
  }
  return groups;
}

/** The upstreams the defaults know about, the setup's own first. */
export function upstreamsOf(defaults: Data, first: string): string[] {
  const all = Object.keys((defaults["upstreams"] as Data | undefined) ?? {});
  return [first, ...all.filter((u) => u !== first)].filter((u, i, a) => u && a.indexOf(u) === i);
}

export function getIn(data: Data | undefined, path: string[]): unknown {
  let v: unknown = data;
  for (const p of path) v = v && typeof v === "object" && !Array.isArray(v) ? (v as Data)[p] : undefined;
  return v;
}

/** data with path set to value (undefined removes it, pruning empty objects). */
export function setIn(data: Data, path: string[], value: unknown): Data {
  const [head, ...rest] = path;
  if (head === undefined) return data;
  const out: Data = { ...data };
  if (rest.length === 0) {
    if (value === undefined) delete out[head];
    else out[head] = value;
  } else {
    const child = setIn((out[head] as Data) ?? {}, rest, value);
    if (Object.keys(child).length === 0) delete out[head];
    else out[head] = child;
  }
  return out;
}

function sameValue(a: unknown, b: unknown): boolean {
  return JSON.stringify(a) === JSON.stringify(b);
}

/**
 * Applies an edit: setting a value equal to the default removes the
 * override rather than repeating the default.
 */
export function applyEdit(data: Data, defaults: Data, path: string[], value: unknown): Data {
  return setIn(data, path, sameValue(value, getIn(defaults, path)) ? undefined : value);
}

/** Whether the setup overrides a setting. */
export function isOverridden(data: Data, path: string[]): boolean {
  return getIn(data, path) !== undefined;
}

/** A setting's value for display: lists space-separated, maps as key → value. */
export function describe(v: unknown): string {
  if (v === undefined) return "not set";
  if (Array.isArray(v)) return v.length === 0 ? "none" : v.join(" ");
  if (v && typeof v === "object") return Object.entries(v as Data).map(([k, x]) => `${k} → ${String(x)}`).join(", ") || "none";
  if (typeof v === "boolean") return v ? "allowed" : "denied";
  return typeof v === "string" ? v : JSON.stringify(v);
}
