import { describe, expect, it } from "vitest";
import { loadRouterUrl, redirectUri, routerFetch } from "./router";

const respond = (status: number, body?: unknown) => async () =>
  new Response(body === undefined ? null : JSON.stringify(body), { status });

describe("loadRouterUrl", () => {
  it("is same-origin when the host has no config.json", async () => {
    expect(await loadRouterUrl(respond(404))).toBe("");
  });

  it("reads the router origin a separate host provides", async () => {
    expect(
      await loadRouterUrl(
        respond(200, { routerUrl: "https://router.example.test/" })
      )
    ).toBe("https://router.example.test");
  });

  it("ignores malformed or non-HTTP values", async () => {
    for (const body of [
      {},
      { routerUrl: 42 },
      { routerUrl: "javascript:alert(1)" },
      { routerUrl: "router" }
    ]) {
      expect(await loadRouterUrl(respond(200, body))).toBe("");
    }
    expect(
      await loadRouterUrl(async () => {
        throw new Error("offline");
      })
    ).toBe("");
  });
});

describe("routerFetch", () => {
  it("prefixes the router origin and never puts the token in the URL", async () => {
    const calls: [string, RequestInit | undefined][] = [];
    const fetcher = async (url: string, init?: RequestInit) => {
      calls.push([url, init]);
      return new Response("{}");
    };
    await routerFetch(
      "https://router.example.test",
      "/v8/management/models",
      "secret",
      undefined,
      fetcher
    );
    await routerFetch(
      "",
      "/v8/management/models",
      "secret",
      { method: "POST" },
      fetcher
    );
    expect(calls.map(([url]) => url)).toEqual([
      "https://router.example.test/v8/management/models",
      "/v8/management/models"
    ]);
    expect(new Headers(calls[1]![1]!.headers).get("Authorization")).toBe(
      "Bearer secret"
    );
    expect(calls[1]![1]!.method).toBe("POST");
    expect(calls[0]![1]!.credentials).toBe("omit");
  });
});

describe("redirectUri", () => {
  it("is the page's own URL wherever the dashboard is mounted", () => {
    expect(
      redirectUri({
        origin: "https://ops.example.test",
        pathname: "/tools/mindctl/"
      })
    ).toBe("https://ops.example.test/tools/mindctl/");
  });
});
