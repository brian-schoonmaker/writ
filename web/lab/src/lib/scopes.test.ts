import { describe, expect, it } from "vitest";
import { loosens, movePolicy, moveScopes, sameUpstream, setToolClass, upstreamName, withClasses } from "./scopes";

it("moves an upstream's scopes to another, keeping levels and other scopes", () => {
  expect(moveScopes([{ name: "a", scopes: ["render:destructive", "render/list_logs@staging", "files:read", "*"] }], "render", "fake")).toEqual([
    { name: "a", scopes: ["fake:destructive", "fake/list_logs@staging", "files:read", "*"] },
  ]);
});

it("names upstreams as the engine does", () => {
  expect(upstreamName({ kind: "render-sim" })).toBe("render");
  expect(upstreamName({ kind: "server", name: "github" })).toBe("github");
  expect(upstreamName({ kind: "url", url: "http://x/" })).toBe("upstream");
});

it("compares upstreams by server, not by what a setup calls them", () => {
  expect(sameUpstream({ kind: "url", url: "http://x/", name: "a" }, { kind: "url", url: "http://x/" })).toBe(true);
  expect(sameUpstream({ kind: "server", name: "a" }, { kind: "server", name: "b" })).toBe(false);
});

describe("moving policy", () => {
  const data = { upstreams: { a: { mode: "readwrite", approval_classes: ["write"] } }, approvers: { a: ["bob@example.com"] } };
  it("follows a rename", () => {
    expect(movePolicy(data, "a", "b", true)).toEqual({ upstreams: { b: { mode: "readwrite", approval_classes: ["write"] } }, approvers: { b: ["bob@example.com"] } });
  });
  it("leaves permission to write behind for another server", () => {
    expect(movePolicy(data, "a", "b", false)).toEqual({ upstreams: { b: { approval_classes: ["write"] } }, approvers: { b: ["bob@example.com"] } });
    expect(movePolicy({ upstreams: { a: { mode: "readwrite" } } }, "a", "a", false)).toEqual({});
  });
});

describe("what tools do", () => {
  const u = { kind: "url" as const, url: "http://x/", toolClasses: { ask: "read" as const } };
  it("is the setup's word over the server's", () => {
    expect(withClasses([{ name: "ask", class: "unknown" }, { name: "drop", class: "destructive" }], u).map((t) => t.class)).toEqual(["read", "destructive"]);
  });
  it("is set per tool, and leaves nothing behind when the last goes", () => {
    expect(setToolClass(u, "drop", "destructive").toolClasses).toEqual({ ask: "read", drop: "destructive" });
    expect(setToolClass(u, "ask", undefined)).toEqual({ kind: "url", url: "http://x/" });
  });
  it("flags answers that allow more than the server's label", () => {
    expect(loosens("read", "destructive")).toBe(true);
    expect(loosens("destructive", "read")).toBe(false);
    expect(loosens("read", "unknown")).toBe(false);
  });
});
