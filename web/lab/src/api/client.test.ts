import { afterEach, expect, it, vi } from "vitest";
import { api, type Setup } from "./client";

afterEach(() => vi.unstubAllGlobals());

const setup: Setup = { apiVersion: "writ.dev/v1alpha1", kind: "Setup", name: "x", upstream: { kind: "fake" } };

it("explains an answer that isn't JSON instead of showing a parse error", async () => {
  vi.stubGlobal("fetch", async () => new Response("404 page not found\n", { status: 404, statusText: "Not Found" }));
  await expect(api.setup("x")).rejects.toMatchObject({ status: 404, message: "The lab gave an unexpected answer (404 Not Found)" });
});

it("creates without replacing, and replaces only when editing", async () => {
  const sent: (string | null)[] = [];
  vi.stubGlobal("fetch", async (_url: string, init: RequestInit) => {
    sent.push(new Headers(init.headers).get("If-None-Match"));
    return new Response("{}");
  });
  await api.saveSetup(setup, true);
  await api.saveSetup(setup, false);
  expect(sent).toEqual(["*", null]);
});
