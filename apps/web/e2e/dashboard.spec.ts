import { expect, test, type Page } from "@playwright/test";

const TOKEN = "e2e-management-token";

/** Fails the test on any Content Security Policy violation. */
async function watchPolicy(page: Page) {
  const violations: string[] = [];
  page.on("console", message => {
    if (/Content Security Policy/i.test(message.text()))
      violations.push(message.text());
  });
  return violations;
}

async function signIn(page: Page, path = "/dashboard/") {
  await page.goto(path);
  await page.getByLabel("Management token").fill(TOKEN);
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByRole("button", { name: "Sign out" })).toBeVisible();
}

test("token sign-in, rejection and sign-out", async ({ page }) => {
  const violations = await watchPolicy(page);
  await page.goto("/dashboard/");
  // No OIDC issuer is configured, so only the token form is offered.
  await expect(
    page.getByRole("button", { name: "Sign in with single sign-on" })
  ).toHaveCount(0);

  await page.getByLabel("Management token").fill("wrong");
  await page.getByRole("button", { name: "Sign in", exact: true }).click();
  await expect(page.getByRole("main").getByRole("alert")).toContainText(
    "Your sign-in was rejected or has expired."
  );

  await signIn(page);
  expect(
    await page.evaluate(() =>
      sessionStorage.getItem("mindctl.management-token")
    )
  ).toBe(TOKEN);
  expect(
    await page.evaluate(() => localStorage.getItem("mindctl.management-token"))
  ).toBeNull();

  await page.reload();
  await expect(page.getByRole("button", { name: "Sign out" })).toBeVisible();
  await page.getByRole("button", { name: "Sign out" }).click();
  await expect(page.getByLabel("Management token")).toBeVisible();
  expect(
    await page.evaluate(() =>
      sessionStorage.getItem("mindctl.management-token")
    )
  ).toBeNull();
  expect(violations).toEqual([]);
});

test("an expired token signs the viewer out", async ({ page }) => {
  await signIn(page);
  await page.route("**/v8/management/**", route =>
    route.fulfill({ status: 401, body: "" })
  );
  await page.getByRole("tab", { name: "Models" }).click();
  await expect(page.getByRole("main").getByRole("alert")).toContainText(
    "Your sign-in was rejected or has expired."
  );
  await expect(page.getByLabel("Management token")).toBeVisible();
});

test("styles apply under the router's policy", async ({ page }) => {
  const violations = await watchPolicy(page);
  const response = await page.goto("/dashboard/");
  const policy = response!.headers()["content-security-policy"]!;
  expect(policy).toContain("script-src 'self';");
  expect(policy).toMatch(/style-src 'self' 'nonce-[A-Za-z0-9+/]+=*';/);
  await expect(page.getByLabel("Management token")).toBeVisible();
  const background = await page.evaluate(
    () =>
      getComputedStyle(document.querySelector("main")!.parentElement!)
        .backgroundColor
  );
  expect(background).not.toBe("rgba(0, 0, 0, 0)");
  expect(violations).toEqual([]);
});

test("usage filters, totals, chart and tables", async ({ page }) => {
  const violations = await watchPolicy(page);
  const hour = new Date(Math.floor(Date.now() / 3600e3) * 3600e3).toISOString();
  const row = {
    Bucket: hour,
    Provider: "openai",
    ModelID: "gpt-e2e",
    AccountID: "config:openai",
    Status: "succeeded",
    Attempts: 3,
    AutoAttempts: 2,
    Completed: 3,
    LatencyMillis: 3000,
    InputTokens: 1200,
    CachedInputTokens: 200,
    CacheWriteInputTokens: 0,
    OutputTokens: 300,
    TotalTokens: 1500,
    ActualCost: 0.03,
    BaselineCost: 0.04,
    CompressionSavings: 0.001,
    ToolSavings: 0.0196
  };
  const ranges: string[] = [];
  await page.route("**/v8/management/usage?**", route => {
    ranges.push(new URL(route.request().url()).searchParams.get("range")!);
    return route.fulfill({
      json: {
        Rows: [
          row,
          {
            ...row,
            Status: "failed",
            Attempts: 1,
            AutoAttempts: 0,
            Completed: 0,
            LatencyMillis: 0,
            TotalTokens: 0,
            ActualCost: 0,
            BaselineCost: 0,
            CompressionSavings: 0,
            // Omitted from the JSON, as by a router without tool savings.
            ToolSavings: undefined
          }
        ],
        Recent: [
          {
            ...row,
            CreatedAt: hour,
            Tier: "T4",
            Auto: true,
            LatencyMillis: 950
          }
        ]
      }
    });
  });
  await signIn(page);

  const totals = page.getByRole("list", { name: "Totals" });
  await expect(
    totals.getByRole("listitem").filter({ hasText: "Requests" })
  ).toContainText("4");
  await expect(
    totals.getByRole("listitem").filter({ hasText: "Success rate" })
  ).toContainText("75.0%");
  await expect(
    totals.getByRole("listitem").filter({ hasText: "Saved" })
  ).toContainText("$0.030650.5% vs baseline");
  // Empty buckets draw nothing; the current hour has a bar.
  await expect(
    page.locator(".recharts-bar-rectangle path").first()
  ).toBeVisible();

  const byModel = page.getByRole("table").first();
  await expect(byModel.getByRole("row").nth(1)).toContainText("openai/gpt-e2e");
  await expect(byModel.getByRole("row").nth(1)).toContainText("$0.0306");
  await expect(
    page.getByRole("table").nth(2).getByRole("row").nth(1)
  ).toContainText("succeeded");

  await page
    .getByRole("group", { name: "Time range" })
    .getByRole("button", { name: "7d" })
    .click();
  await expect.poll(() => ranges.at(-1)).toBe("168h");
  await page
    .getByRole("group", { name: "Chart metric" })
    .getByRole("button", { name: "Cost" })
    .click();
  await expect(
    page
      .getByRole("group", { name: "Chart metric" })
      .getByRole("button", { name: "Cost" })
  ).toHaveAttribute("aria-pressed", "true");
  expect(violations).toEqual([]);
});

test("models and config come from the router", async ({ page }) => {
  await signIn(page);
  await page.getByRole("tab", { name: "Models" }).click();
  await expect(page).toHaveURL(/#models$/);
  await expect(page.getByRole("table").getByRole("row").nth(1)).toContainText(
    "gpt-e2e"
  );

  await page.getByRole("tab", { name: "Config" }).click();
  const yaml = page.getByLabel("Configuration YAML");
  await expect(yaml).toContainText("E2E_MANAGEMENT_TOKEN");
  await expect(yaml).not.toContainText(TOKEN);

  // Back/forward follow the hash.
  await page.goBack();
  await expect(page.getByRole("tab", { name: "Models" })).toHaveAttribute(
    "aria-selected",
    "true"
  );
});

test("credential actions and cooldown reset", async ({ page }) => {
  // The e2e router has only its configured credential, which lives in the YAML
  // and cannot be toggled, so a stored OAuth login is added here.
  const stored = {
    ID: "acct-1",
    Provider: "openai",
    Kind: "oauth",
    Protocol: "openai",
    Enabled: true
  };
  const posts: string[] = [];
  await page.route("**/v8/management/credentials", async route => {
    const response = await route.fetch();
    const { credentials } = await response.json();
    return route.fulfill({ json: { credentials: [...credentials, stored] } });
  });
  await page.route("**/v8/management/credentials/acct-1/*", route => {
    const action = route.request().url().split("/").pop()!;
    posts.push(action);
    if (action !== "refresh") stored.Enabled = action === "enable";
    return route.fulfill({ status: 204 });
  });
  await signIn(page, "/dashboard/#accounts");

  const configured = page.getByRole("row").filter({ hasText: "config:openai" });
  await expect(configured).toContainText("ready");
  await expect(configured.getByRole("button")).toHaveCount(0);

  const row = page.getByRole("row").filter({ hasText: "acct-1" });
  await row.getByRole("button", { name: "Disable" }).click();
  await expect(row).toContainText("disabled");
  await row.getByRole("button", { name: "Enable" }).click();
  await expect(row).toContainText("ready");
  await row.getByRole("button", { name: "Refresh token" }).click();
  await expect.poll(() => posts).toEqual(["disable", "enable", "refresh"]);

  const until = new Date(Date.now() + 600e3).toISOString();
  await page.route("**/v8/management/quota", route =>
    route.fulfill({
      json: {
        accounts: [
          { ID: "acct-1", Provider: "openai", Cooling: true, Until: until }
        ]
      }
    })
  );
  let reset = "";
  await page.route("**/v8/management/cooldown/reset", route => {
    reset = route.request().postData() ?? "";
    return route.fulfill({ status: 204 });
  });
  await page.reload();
  await expect(row).toContainText("cooling until");
  await row.getByRole("button", { name: "Reset cooldown" }).click();
  await expect.poll(() => reset).toBe('{"account_id":"acct-1"}');
});

test("single sign-on through the router's issuer", async ({ page }) => {
  await page.route("**/dashboard/oidc", route =>
    route.fulfill({
      json: {
        authorization_endpoint: "https://idp.e2e.test/authorize",
        client_id: "dashboard",
        scope: "openid",
        resource: "http://127.0.0.1:18787"
      }
    })
  );
  await page.route("https://idp.e2e.test/authorize?**", route => {
    const request = new URL(route.request().url());
    const back = new URL(request.searchParams.get("redirect_uri")!);
    back.search = new URLSearchParams({
      code: "e2e-code",
      state: request.searchParams.get("state")!
    }).toString();
    return route.fulfill({
      status: 302,
      headers: { location: back.toString() }
    });
  });
  let redeemed: URLSearchParams | undefined;
  await page.route("**/dashboard/oidc/token", route => {
    redeemed = new URLSearchParams(route.request().postData() ?? "");
    return route.fulfill({ json: { access_token: TOKEN } });
  });

  await page.goto("/dashboard/");
  await page
    .getByRole("button", { name: "Sign in with single sign-on" })
    .click();
  await expect(page.getByRole("button", { name: "Sign out" })).toBeVisible();
  expect(redeemed?.get("code")).toBe("e2e-code");
  expect(redeemed?.get("redirect_uri")).toBe(
    "http://127.0.0.1:18787/dashboard/"
  );
  await expect(page).toHaveURL("http://127.0.0.1:18787/dashboard/");
});

test("a dashboard on another host manages the router", async ({ page }) => {
  const violations = await watchPolicy(page);
  await signIn(page, "http://127.0.0.1:18790/dashboard/#models");
  await expect(page.getByRole("table").getByRole("row").nth(1)).toContainText(
    "gpt-e2e"
  );
  expect(violations).toEqual([]);
});
