/* -------------------------------------------------------------------

                      🗲 Storm Software - Mindctl

 This code was released as part of the Mindctl project. Mindctl
 is maintained by Storm Software under the Apache-2.0 license, and is
 free for commercial and private use. For more information, please visit
 our licensing page at https://stormsoftware.com/licenses/projects/mindctl.

 Website:                  https://stormsoftware.com
 Repository:               https://github.com/storm-software/mindctl
 Documentation:            https://docs.stormsoftware.com/projects/mindctl
 Contact:                  https://stormsoftware.com/contact

 SPDX-License-Identifier:  Apache-2.0

 ------------------------------------------------------------------- */

// Sign-in: a management token typed by the viewer, or an OIDC access token
// from the router's issuer (authorization code with PKCE). Either way the
// token lives only in this tab's sessionStorage.
import { redirectUri, routerFetch } from "./router";

const TOKEN_KEY = "mindctl.management-token";
const SIGN_IN_KEY = "mindctl.sign-in";

export interface SignInConfig {
  authorization_endpoint: string;
  client_id: string;
  scope: string;
  resource: string;
}

// Earlier versions kept the token in localStorage, so that copy is removed.
export function readToken(
  storage: Storage = sessionStorage,
  legacy: Storage = localStorage
): string {
  try {
    legacy.removeItem(TOKEN_KEY);
    return storage.getItem(TOKEN_KEY) || "";
  } catch {
    return "";
  }
}
export function writeToken(value: string, storage: Storage = sessionStorage) {
  try {
    if (value) storage.setItem(TOKEN_KEY, value);
    else storage.removeItem(TOKEN_KEY);
  } catch {
    // in memory only
  }
}

/** The router's OIDC settings, or null when it has none (token sign-in only). */
export async function loadSignInConfig(
  router: string
): Promise<SignInConfig | null> {
  try {
    const response = await routerFetch(router, "/dashboard/oidc", "");

    return response.ok ? ((await response.json()) as SignInConfig) : null;
  } catch {
    return null;
  }
}

const base64url = (bytes: ArrayBuffer | Uint8Array) =>
  btoa(String.fromCharCode(...new Uint8Array(bytes)))
    .replace(/\+/g, "-")
    .replace(/\//g, "_")
    .replace(/=+$/, "");
const randomString = () =>
  base64url(crypto.getRandomValues(new Uint8Array(32)));

/** Builds the issuer's authorization URL and remembers the PKCE verifier. */
export async function authorizationUrl(
  config: SignInConfig,
  location: Pick<Location, "origin" | "pathname">,
  storage: Storage = sessionStorage
): Promise<URL> {
  if (!crypto.subtle)
    throw new Error("single sign-on needs HTTPS or localhost");
  const verifier = randomString();
  const challenge = base64url(
    await crypto.subtle.digest("SHA-256", new TextEncoder().encode(verifier))
  );
  const pending = { state: randomString(), verifier };
  storage.setItem(SIGN_IN_KEY, JSON.stringify(pending));
  const url = new URL(config.authorization_endpoint);
  for (const [key, value] of Object.entries({
    response_type: "code",
    client_id: config.client_id,
    redirect_uri: redirectUri(location),
    scope: config.scope,
    resource: config.resource,
    state: pending.state,
    code_challenge: challenge,
    code_challenge_method: "S256"
  }))
    url.searchParams.set(key, value);
  return url;
}

/** Redeems the code the issuer redirected back with, through the router. */
export async function finishSignIn(
  params: URLSearchParams,
  router: string,
  location: Pick<Location, "origin" | "pathname">,
  storage: Storage = sessionStorage,
  fetcher?: (url: string, init?: RequestInit) => Promise<Response>
): Promise<string> {
  let pending: { state?: string; verifier?: string } = {};
  try {
    pending = JSON.parse(storage.getItem(SIGN_IN_KEY) || "{}");
  } catch {
    // no pending sign-in
  }
  storage.removeItem(SIGN_IN_KEY);
  if (params.has("error"))
    throw new Error(
      params.get("error_description") || params.get("error") || "sign-in failed"
    );
  if (
    !pending.state ||
    !pending.verifier ||
    params.get("state") !== pending.state
  )
    throw new Error("the response did not match this browser's request");
  const response = await routerFetch(
    router,
    "/dashboard/oidc/token",
    "",
    {
      method: "POST",
      body: new URLSearchParams({
        code: params.get("code") || "",
        code_verifier: pending.verifier,
        redirect_uri: redirectUri(location)
      })
    },
    fetcher
  );
  if (!response.ok)
    throw new Error("the identity provider rejected the sign-in");
  return ((await response.json()) as { access_token: string }).access_token;
}
