import { describe, expect, it, vi } from "vitest";
import {
  createManagementClient,
  refreshable,
  REJECTED,
  Unauthorized
} from "./management";

function client(responses: Response[], router = "") {
  const calls: { url: string; init?: RequestInit }[] = [];
  const onUnauthorized = vi.fn();
  const api = createManagementClient({
    router,
    token: "secret",
    onUnauthorized,
    fetcher: async (url, init) => {
      calls.push({ url, init });
      return responses.shift()!;
    }
  });
  return { api, calls, onUnauthorized };
}

describe("management client", () => {
  it("signs the viewer out on 401", async () => {
    const { api, onUnauthorized } = client([new Response("", { status: 401 })]);
    await expect(api.models()).rejects.toBeInstanceOf(Unauthorized);
    expect(onUnauthorized).toHaveBeenCalledWith(REJECTED);
  });

  it("reports the router's error message, or the status", async () => {
    const { api } = client([
      new Response(JSON.stringify({ error: { message: "bad range" } }), {
        status: 400
      }),
      new Response("oops", { status: 502, statusText: "Bad Gateway" })
    ]);
    await expect(api.usage("1h", "1h", 0)).rejects.toThrow("bad range");
    await expect(api.models()).rejects.toThrow("502 Bad Gateway");
  });

  it("calls the configured router with encoded IDs and JSON bodies", async () => {
    const { api, calls } = client(
      [
        new Response(null, { status: 204 }),
        new Response(null, { status: 204 })
      ],
      "https://r.test"
    );
    await api.setCredential("config:openai/1", false);
    await api.resetCooldown("acct");
    expect(calls[0]!.url).toBe(
      "https://r.test/v8/management/credentials/config%3Aopenai%2F1/disable"
    );
    expect(calls[0]!.init!.method).toBe("POST");
    expect(calls[1]!.init!.body).toBe('{"account_id":"acct"}');
  });

  it("offers refresh for stored OAuth and service account logins only", () => {
    const base = { Provider: "openai", Protocol: "", Enabled: true };
    expect(refreshable({ ...base, ID: "acct", Kind: "oauth" })).toBe(true);
    expect(refreshable({ ...base, ID: "acct", Kind: "service_account" })).toBe(
      true
    );
    expect(refreshable({ ...base, ID: "config:acct", Kind: "oauth" })).toBe(
      false
    );
    expect(refreshable({ ...base, ID: "acct", Kind: "api_key" })).toBe(false);
  });
});
