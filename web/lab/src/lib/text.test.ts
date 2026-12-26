import { expect, it } from "vitest";
import { copyName } from "./text";

it("names copies within the rules for names", () => {
  expect(copyName("render-dev")).toBe("render-dev-copy");
  expect(copyName("a".repeat(64))).toHaveLength(64);
  expect(copyName(`${"a".repeat(58)}-bcdef`)).toBe(`${"a".repeat(58)}-copy`);
});
