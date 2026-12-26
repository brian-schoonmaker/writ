import { describe, expect, it } from "vitest";
import { movePolicy, moveScopes, sameUpstream, upstreamName } from "./scopes";

it("moves an upstream's scopes to another, keeping levels and other scopes", () => {
  expect(moveScopes([{ name: "a", scopes: ["render:destructive", "files:read", "*"] }], "render", "fake")).toEqual([
    { name: "a", scopes: ["fake:destructive", "files:read", "*"] },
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
