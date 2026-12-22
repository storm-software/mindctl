/* -------------------------------------------------------------------

                    🗲 Storm Software - Storm Dev

 This code was released as part of the Storm Dev project. Storm Dev
 is maintained by Storm Software under the Apache-2.0 license, and is
 free for commercial and private use. For more information, please visit
 our licensing page at https://stormsoftware.com/licenses/projects/storm-dev.

 Website:                  https://stormsoftware.com
 Repository:               https://github.com/storm-software/storm-dev
 Documentation:            https://docs.stormsoftware.com/projects/storm-dev
 Contact:                  https://stormsoftware.com/contact

 SPDX-License-Identifier:  Apache-2.0

 ------------------------------------------------------------------- */

// Copied unchanged from storm-software/storm-dev@d7eb0c5b
// (tools/scripts/src/device-flow.mjs); fix it there, then copy it again.

/* eslint-disable camelcase -- RFC 8628 device-flow fields */

// What service-key.mjs and storm-secrets.mjs share: auth's service API, the
// RFC 8628 device flow, and key files written whole.

import { randomBytes } from "node:crypto";
import { mkdir, rename, rm, writeFile } from "node:fs/promises";
import path from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

/** auth's API; AUTH_SERVICE_URL overrides it. */
export const base = (
  process.env.AUTH_SERVICE_URL || "https://stormsoftware.com/api/v1/auth"
).replace(/\/+$/, "");
// Not a browser, so no CSRF risk; Better Auth still checks the Origin of
// requests that carry a session.
const origin = new URL(base).origin;

export async function call(pathname, { headers = {}, body } = {}) {
  const response = await fetch(`${base}${pathname}`, {
    method: "POST",
    headers: { origin, "content-type": "application/json", ...headers },
    body: JSON.stringify(body ?? {}),
    redirect: "error",
    signal: AbortSignal.timeout(30_000)
  });
  const result = await response.json().catch(() => ({}));

  return { ok: response.ok, status: response.status, result };
}

/**
 * Replaces `file` with `key` (mode 0600) in one rename, so it's never
 * partial. Creates its directory (0700) if needed.
 */
export async function store(file, key) {
  await mkdir(path.dirname(file), { recursive: true, mode: 0o700 });
  const temporary = path.join(
    path.dirname(file),
    `.${path.basename(file)}.${randomBytes(6).toString("hex")}`
  );
  try {
    await writeFile(temporary, `${key}\n`, { mode: 0o600, flag: "wx" });
    await rename(temporary, file);
  } catch (error) {
    await rm(temporary, { force: true });
    throw error;
  }
}

/** A device code for `clientId`: `{device_code, user_code, verification_uri_complete, …}`. */
export async function deviceCode(clientId, scope) {
  const code = await call("/device/code", {
    body: { client_id: clientId, ...(scope ? { scope } : {}) }
  });
  if (!code.ok)
    throw new Error(`device code request failed (HTTP ${code.status})`);

  return code.result;
}

/**
 * Polls `redeem()` until the code is approved, then returns its result.
 * Stops on a refusal, a denial or the code's expiry.
 */
export async function untilApproved(redeem, { interval = 5, expires_in }) {
  let wait = interval * 1000;
  const deadline = Date.now() + expires_in * 1000;
  for (;;) {
    if (Date.now() > deadline) throw new Error("device sign-in expired");
    await sleep(wait);
    // A dropped connection or a server error is worth another poll.
    const polled = await redeem().catch(() => null);
    if (!polled || polled.status >= 500) continue;
    if (polled.ok) return polled.result;
    const error = polled.result.error ?? polled.result.code;
    if (error === "slow_down") wait += 5_000;
    else if (
      error !== "authorization_pending" &&
      error !== "AUTHORIZATION_PENDING"
    )
      throw new Error(
        `device sign-in failed: ${polled.result.message ?? error ?? polled.status}`
      );
  }
}
