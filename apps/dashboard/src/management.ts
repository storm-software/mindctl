import { routerFetch } from "./router";

// Shapes of the /v8/management/ responses (Go structs without JSON tags, so
// field names are PascalCase).
export interface Model {
  ID: string;
  Provider: string;
  Tier: string;
}
export interface Credential {
  ID: string;
  Provider: string;
  Kind: string;
  Protocol: string;
  Enabled: boolean;
}
export interface QuotaAccount {
  ID: string;
  Provider: string;
  Cooling: boolean;
  Until: string;
}
export interface UsageTokens {
  InputTokens: number;
  CachedInputTokens: number;
  CacheWriteInputTokens: number;
  OutputTokens: number;
  TotalTokens: number;
  ActualCost: number;
  BaselineCost: number;
  CompressionSavings: number;
  /** Absent from routers that predate tool context savings. */
  ToolSavings?: number;
}
export interface UsageRow extends UsageTokens {
  Bucket: string;
  Provider: string;
  ModelID: string;
  AccountID: string;
  Status: string;
  Attempts: number;
  AutoAttempts: number;
  Completed: number;
  LatencyMillis: number;
}
export interface UsageAttempt extends UsageTokens {
  ID: string;
  CreatedAt: string;
  Provider: string;
  ModelID: string;
  AccountID: string;
  Status: string;
  Tier: string;
  Auto: boolean;
  LatencyMillis: number;
}
export interface UsageReport {
  Rows: UsageRow[];
  Recent: UsageAttempt[];
}

/** Thrown after a 401, once onUnauthorized has signed the viewer out. */
export class Unauthorized extends Error {
  constructor() {
    super("unauthorized");
  }
}

export const REJECTED = "Your sign-in was rejected or has expired.";

export interface ManagementOptions {
  router: string;
  token: string;
  onUnauthorized: (message: string) => void;
  fetcher?: (url: string, init?: RequestInit) => Promise<Response>;
}

export type ManagementClient = ReturnType<typeof createManagementClient>;

export function createManagementClient({
  router,
  token,
  onUnauthorized,
  fetcher
}: ManagementOptions) {
  async function call(path: string, init?: RequestInit): Promise<Response> {
    const response = await routerFetch(
      router,
      `/v8/management/${path}`,
      token,
      init,
      fetcher
    );
    if (response.status === 401) {
      onUnauthorized(REJECTED);
      throw new Unauthorized();
    }
    if (!response.ok) {
      let message = `${response.status} ${response.statusText}`.trim();
      try {
        message =
          ((await response.json()) as { error?: { message?: string } }).error
            ?.message || message;
      } catch {
        // keep the status text
      }
      throw new Error(message);
    }
    return response;
  }
  const json = async <T>(path: string) =>
    (await (await call(path)).json()) as T;
  const post = async (path: string, body?: unknown) => {
    await call(path, {
      method: "POST",
      ...(body === undefined
        ? {}
        : {
            body: JSON.stringify(body),
            headers: { "Content-Type": "application/json" }
          })
    });
  };
  const id = encodeURIComponent;

  return {
    models: async () => (await json<{ models: Model[] }>("models")).models,
    usage: (range: string, bucket: string, offsetSeconds: number) =>
      json<UsageReport>(
        `usage?range=${range}&bucket=${bucket}&offset=${offsetSeconds}`
      ),
    credentials: async () =>
      (await json<{ credentials: Credential[] }>("credentials")).credentials,
    quota: async () =>
      (await json<{ accounts: QuotaAccount[] }>("quota")).accounts,
    config: async () => (await call("config")).text(),
    setCredential: (credential: string, enabled: boolean) =>
      post(`credentials/${id(credential)}/${enabled ? "enable" : "disable"}`),
    refreshCredential: (credential: string) =>
      post(`credentials/${id(credential)}/refresh`),
    resetCooldown: (accountId: string) =>
      post("cooldown/reset", { account_id: accountId })
  };
}

/** A credential the router can refresh: an OAuth or service account login. */
export const refreshable = (credential: Credential) =>
  (credential.Kind === "oauth" || credential.Kind === "service_account") &&
  !credential.ID.startsWith("config:");
