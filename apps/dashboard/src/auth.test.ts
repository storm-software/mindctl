import { describe, expect, it } from "vitest";
import { authorizationUrl, finishSignIn, readToken, writeToken } from "./auth";

class MemoryStorage implements Storage {
  private items = new Map<string, string>();
  get length() {
    return this.items.size;
  }
  clear() {
    this.items.clear();
  }
  getItem(key: string) {
    return this.items.get(key) ?? null;
  }
  key(index: number) {
    return [...this.items.keys()][index] ?? null;
  }
  removeItem(key: string) {
    this.items.delete(key);
  }
  setItem(key: string, value: string) {
    this.items.set(key, value);
  }
}

const page = { origin: "https://ops.example.test", pathname: "/mindctl/" };
const config = {
  authorization_endpoint: "https://idp.test/authorize",
  client_id: "dash",
  scope: "openid mindctl:admin",
  resource: "https://mindctl.test"
};

describe("token storage", () => {
  it("keeps the token per tab and drops the legacy copy", () => {
    const session = new MemoryStorage();
    const legacy = new MemoryStorage();
    legacy.setItem("mindctl.management-token", "old");
    writeToken("new", session);
    expect(readToken(session, legacy)).toBe("new");
    expect(legacy.getItem("mindctl.management-token")).toBeNull();
    writeToken("", session);
    expect(readToken(session, legacy)).toBe("");
  });
});

describe("OIDC sign-in", () => {
  it("round-trips PKCE through the configured router with this page as redirect URI", async () => {
    const storage = new MemoryStorage();
    const url = await authorizationUrl(config, page, storage);
    expect(url.searchParams.get("redirect_uri")).toBe(
      "https://ops.example.test/mindctl/"
    );
    expect(url.searchParams.get("code_challenge_method")).toBe("S256");

    let sent: { url: string; body: URLSearchParams } | undefined;
    const token = await finishSignIn(
      new URLSearchParams({
        code: "c0de",
        state: url.searchParams.get("state")!
      }),
      "https://router.test",
      page,
      storage,
      async (target, init) => {
        sent = { url: target, body: init!.body as URLSearchParams };
        return new Response(JSON.stringify({ access_token: "at" }));
      }
    );
    expect(token).toBe("at");
    expect(sent!.url).toBe("https://router.test/dashboard/oidc/token");
    expect(sent!.body.get("redirect_uri")).toBe(
      "https://ops.example.test/mindctl/"
    );
    expect(sent!.body.get("code_verifier")).toMatch(/^[A-Za-z0-9_-]{43}$/);
    expect(storage.length).toBe(0);
  });

  it("refuses a response for another request", async () => {
    const storage = new MemoryStorage();
    await authorizationUrl(config, page, storage);
    await expect(
      finishSignIn(
        new URLSearchParams({ code: "c", state: "forged" }),
        "",
        page,
        storage
      )
    ).rejects.toThrow("did not match");
    await expect(
      finishSignIn(
        new URLSearchParams({ error: "access_denied" }),
        "",
        page,
        new MemoryStorage()
      )
    ).rejects.toThrow("access_denied");
  });
});
