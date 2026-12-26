// Where the dashboard finds its router. The router's own dashboard is
// same-origin; a dashboard hosted elsewhere (`mindctl dashboard serve`, or any
// static host) ships a config.json beside index.html naming the router.

type Fetcher = (url: string, init?: RequestInit) => Promise<Response>;

/** Returns the router origin from ./config.json, or "" for same-origin. */
export async function loadRouterUrl(
  fetcher: Fetcher = (url, init) => fetch(url, init)
): Promise<string> {
  try {
    const response = await fetcher("./config.json", { cache: "no-store" });
    if (!response.ok) return "";
    const { routerUrl } = (await response.json()) as { routerUrl?: unknown };
    if (typeof routerUrl !== "string") return "";
    const url = new URL(routerUrl);
    return url.protocol === "https:" || url.protocol === "http:"
      ? url.origin
      : "";
  } catch {
    return "";
  }
}

/**
 * Calls router path (such as /v8/management/models) with the bearer token in
 * the Authorization header. Cookies are never sent, so the router's CORS
 * grant needs no credentials mode.
 */
export function routerFetch(
  router: string,
  path: string,
  token: string,
  init: RequestInit = {},
  fetcher: Fetcher = (url, request) => fetch(url, request)
): Promise<Response> {
  const headers = new Headers(init.headers);
  if (token) headers.set("Authorization", `Bearer ${token}`);
  return fetcher(`${router}${path}`, { ...init, headers, credentials: "omit" });
}

/** The OIDC redirect URI: this page, wherever it is mounted. */
export function redirectUri(
  location: Pick<Location, "origin" | "pathname">
): string {
  return `${location.origin}${location.pathname}`;
}
