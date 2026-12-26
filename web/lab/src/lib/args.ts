// What a tool's input schema says about its arguments: hints to fill them in
// by, starting values, and what looks wrong. Only ever advice: sending a call
// its server would refuse is a fair thing to try.
import type { Tool } from "../api/client";

interface Schema {
  type?: string | string[];
  description?: string;
  enum?: unknown[];
  const?: unknown;
  default?: unknown;
  items?: Schema;
  anyOf?: Schema[];
  oneOf?: Schema[];
  properties?: Record<string, Schema>;
  required?: string[];
  additionalProperties?: unknown;
}

export interface Param {
  name: string;
  required: boolean;
  /** The JSON types it takes, null left out; empty when the schema doesn't say. */
  types: string[];
  nullable: boolean;
  /** The type in words, e.g. "string", "string[]", "number or string". */
  label: string;
  description: string;
  options: unknown[];
  default?: unknown;
}

const schemaOf = (tool: Tool | undefined): Schema => (tool?.inputSchema ?? {}) as Schema;

function typesOf(s: Schema): string[] {
  if (s.type) return [s.type].flat();
  const any = s.anyOf ?? s.oneOf ?? [];
  const types = any.map(typesOf);
  // One alternative that doesn't say means anything goes.
  return types.some((t) => t.length === 0) ? [] : [...new Set(types.flat())];
}

function optionsOf(s: Schema): unknown[] {
  if (s.enum) return s.enum;
  return s.const === undefined ? [] : [s.const];
}

function labelOf(s: Schema, types: string[]): string {
  const items = s.items ?? [...(s.anyOf ?? []), ...(s.oneOf ?? [])].find((a) => a.items)?.items;
  const item = items ? typesOf(items) : [];
  return types.map((t) => (t === "array" && item.length === 1 ? `${item[0]}[]` : t)).join(" or ");
}

/** A tool's parameters, required ones first. */
export function params(tool: Tool | undefined): Param[] {
  const schema = schemaOf(tool);
  const required = schema.required ?? [];
  const props = schema.properties ?? {};
  const names = [...new Set([...required, ...Object.keys(props)])];
  return names.map((name) => {
    const s = props[name] ?? {};
    const all = typesOf(s);
    const types = all.filter((t) => t !== "null");
    return {
      name,
      required: required.includes(name),
      types,
      nullable: all.includes("null"),
      label: labelOf(s, types),
      description: s.description ?? "",
      options: optionsOf(s),
      ...(s.default !== undefined ? { default: s.default } : {}),
    };
  });
}

const empty: Record<string, unknown> = { number: 0, integer: 0, boolean: false, array: [], object: {} };

/** A value to start from: the default, the first choice, or an empty one. */
export function startValue(p: Param): unknown {
  if (p.default !== undefined) return p.default;
  if (p.options.length > 0) return p.options[0];
  return empty[p.types[0] ?? ""] ?? "";
}

/** Example arguments for a tool: its required parameters, to fill in. */
export function exampleArgs(tool: Tool | undefined): Record<string, unknown> {
  return Object.fromEntries(params(tool).filter((p) => p.required).map((p) => [p.name, startValue(p)]));
}

function isType(v: unknown, type: string): boolean {
  switch (type) {
    case "array":
      return Array.isArray(v);
    case "object":
      return typeof v === "object" && v !== null && !Array.isArray(v);
    case "integer":
      return Number.isInteger(v);
    default:
      return typeof v === type;
  }
}

/** What the server will probably refuse, in words. */
export function argWarnings(tool: Tool | undefined, args: Record<string, unknown>): string[] {
  if (!tool) return [];
  const known = params(tool);
  const out: string[] = [];
  for (const p of known) {
    const v = args[p.name];
    if (v === undefined) {
      if (p.required) out.push(`${p.name} is required`);
    } else if (v === null) {
      if (!p.nullable && p.types.length > 0) out.push(`${p.name} should be ${p.label}, not null`);
    } else if (p.types.length > 0 && !p.types.some((t) => isType(v, t))) {
      out.push(`${p.name} should be ${p.label}`);
    } else if (p.options.length > 0 && !p.options.includes(v)) {
      out.push(`${p.name} should be one of ${p.options.map(String).join(", ")}`);
    } else if (p.required && v === "") {
      out.push(`${p.name} is empty`);
    }
  }
  const schema = schemaOf(tool);
  if (schema.properties && !schema.additionalProperties) {
    for (const name of Object.keys(args)) if (!known.some((p) => p.name === name)) out.push(`${tool.name} has no parameter ${name}`);
  }
  return out;
}
