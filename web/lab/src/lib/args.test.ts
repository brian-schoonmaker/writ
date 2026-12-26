import { describe, expect, it } from "vitest";
import type { Tool } from "../api/client";
import { argWarnings, exampleArgs, params } from "./args";

const tool: Tool = {
  name: "make",
  class: "write",
  inputSchema: {
    required: ["name", "size", "tags", "kind"],
    properties: {
      note: { anyOf: [{ type: "string" }, { type: "null" }], description: "Free text" },
      name: { type: "string" },
      size: { type: "integer", default: 3 },
      tags: { type: ["null", "array"], items: { type: "string" } },
      kind: { enum: ["big", "small"] },
      any: { anyOf: [{ type: "string" }, {}] },
    },
  },
};

describe("argument hints", () => {
  it("reads types however the server writes them, required first", () => {
    expect(params(tool).map((p) => [p.name, p.required, p.label, p.nullable])).toEqual([
      ["name", true, "string", false],
      ["size", true, "integer", false],
      ["tags", true, "string[]", true],
      ["kind", true, "", false],
      ["note", false, "string", true],
      ["any", false, "", false],
    ]);
    expect(params(undefined)).toEqual([]);
  });

  it("starts from defaults, first choices, and empty values", () => {
    expect(exampleArgs(tool)).toEqual({ name: "", size: 3, tags: [], kind: "big" });
  });

  it("points out what the server would refuse", () => {
    expect(argWarnings(tool, { name: "a", size: 1, tags: null, kind: "small", note: null, any: 4 })).toEqual([]);
    expect(argWarnings(tool, { name: "", size: 1.5, tags: "x", kind: "huge", extra: 1 })).toEqual([
      "name is empty",
      "size should be integer",
      "tags should be string[]",
      "kind should be one of big, small",
      "make has no parameter extra",
    ]);
    expect(argWarnings(tool, {})).toContain("name is required");
    // Nothing known about the tool, or it takes anything: nothing to say.
    expect(argWarnings(undefined, { x: 1 })).toEqual([]);
    expect(argWarnings({ name: "t", inputSchema: { properties: {}, additionalProperties: {} } }, { x: 1 })).toEqual([]);
  });
});
