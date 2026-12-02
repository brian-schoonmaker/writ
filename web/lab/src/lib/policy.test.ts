import { describe as group, expect, it } from "vitest";
import { applyEdit, describe, isOverridden, setIn, settingGroups, upstreamsOf } from "./policy";

const defaults = {
  allow_anonymous: true,
  upstreams: { fake: { mode: "readwrite" }, render: { mode: "readwrite", protected_environments: ["production"], protected_action: "deny" } },
};

group("policy settings", () => {
  it("lists the setup's upstream first", () => {
    expect(upstreamsOf(defaults, "render")).toEqual(["render", "fake"]);
    expect(settingGroups(["render"]).map((g) => g.id)).toEqual(["general", "render"]);
  });

  it("stores an edit as an override", () => {
    const d = applyEdit({}, defaults, ["upstreams", "render", "protected_action"], "approve");
    expect(d).toEqual({ upstreams: { render: { protected_action: "approve" } } });
    expect(isOverridden(d, ["upstreams", "render", "protected_action"])).toBe(true);
  });

  it("drops the override when an edit goes back to the default", () => {
    const d = applyEdit({ upstreams: { render: { protected_action: "approve" } } }, defaults, ["upstreams", "render", "protected_action"], "deny");
    expect(d).toEqual({});
  });

  it("keeps lists and maps whole", () => {
    expect(applyEdit({}, defaults, ["upstreams", "render", "protected_environments"], [])).toEqual({ upstreams: { render: { protected_environments: [] } } });
    expect(setIn({ a: { b: 1, c: 2 } }, ["a", "b"], undefined)).toEqual({ a: { c: 2 } });
  });

  it("describes values for people", () => {
    expect(describe(["production", "staging"])).toBe("production staging");
    expect(describe({ "evm-1": "production" })).toBe("evm-1 → production");
    expect(describe(false)).toBe("denied");
    expect(describe(undefined)).toBe("not set");
  });
});
