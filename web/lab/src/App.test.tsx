import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MemoryRouter } from "react-router";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import { MeProvider } from "./me";

afterEach(() => vi.unstubAllGlobals());

const bob = { mode: "oidc", user: { email: "bob@example.com" }, can: { view: true } };

describe("signing out", () => {
  // Someone who thinks they're signed out may leave the browser to others.
  it.each([
    ["can't reach the lab", () => Promise.reject(new TypeError("Failed to fetch")), "Failed to fetch"],
    ["is refused", () => Promise.resolve(new Response("bad gateway", { status: 502, statusText: "Bad Gateway" })), "502 Bad Gateway"],
  ])("says so if it %s", async (_, logout, why) => {
    vi.stubGlobal("fetch", (url: string) => {
      if (url === "/auth/logout") return logout();
      return Promise.resolve(Response.json(url === "/api/v1/me" ? bob : { runs: [] }));
    });
    render(
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter initialEntries={["/runs"]}>
          <MeProvider>
            <App />
          </MeProvider>
        </MemoryRouter>
      </QueryClientProvider>,
    );
    await userEvent.click(await screen.findByRole("button", { name: "Sign out" }));
    const alert = await screen.findByRole("alert");
    expect(alert).toHaveTextContent("You're still signed in");
    expect(alert).toHaveTextContent(why);
  });
});
