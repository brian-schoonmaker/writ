import { expect, it } from "vitest";
import { moveScopes } from "./scopes";

it("moves an upstream's scopes to another, keeping levels and other scopes", () => {
  expect(moveScopes([{ name: "a", scopes: ["render:destructive", "files:read", "*"] }], "render", "fake")).toEqual([
    { name: "a", scopes: ["fake:destructive", "files:read", "*"] },
  ]);
});
