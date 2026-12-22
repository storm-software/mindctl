#!/usr/bin/env node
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
// (tools/scripts/src/storm-secrets.mjs); fix it there, then copy it again.

/**
 * A person's machine key for the platform secrets broker (plan
 * 2026-12-15-varlock-secrets-rotation, Task 4b), which Varlock's
 * storm-secrets plugin exchanges for tokens:
 *
 *   storm-secrets login [machine]   Prints a code; you approve it at /device
 *     (signed in, with two-factor on). The key goes to STORM_KEY_FILE
 *     (default ~/.config/storm/key, mode 0600), replacing this machine's
 *     previous one. `machine` defaults to the host name.
 *   storm-secrets logout            Revokes the key and deletes the file.
 *   storm-secrets registry-token    Prints an hour-long registry.stormsoftware.com
 *     token for you (npm, Go and images: what you may install and publish),
 *     and nothing else, so it pipes into `docker login -u token
 *     --password-stdin` or a .netrc. No registry token is stored.
 *
 * The plugin rotates the key once it's a day old; one unused for 7 days
 * expires, and `login` is needed again. AUTH_SERVICE_URL overrides the auth
 * API (default https://stormsoftware.com/api/v1/auth).
 */

import { readFile, rm } from "node:fs/promises";
import { homedir, hostname } from "node:os";
import path from "node:path";
import { call, deviceCode, store, untilApproved } from "./device-flow.mjs";

const CLIENT_ID = "storm-secrets";
const MACHINE = /^[a-z0-9][\w.-]{0,62}$/i;
const file =
  process.env.STORM_KEY_FILE?.trim() ||
  path.join(homedir(), ".config/storm/key");

async function login(machine = hostname().split(".")[0]) {
  if (!MACHINE.test(machine))
    throw new Error(
      `name this machine with letters, digits, ".", "-" or "_" (got "${machine}")`
    );
  const code = await deviceCode(
    CLIENT_ID,
    `platform-secrets machine:${machine}`
  );
  console.log(
    `Open ${code.verification_uri_complete ?? code.verification_uri} and approve code ${code.user_code} to let "${machine}" read platform secrets as you. It expires in ${Math.round(code.expires_in / 60)} minutes.`
  );
  const { key, expiresAt } = await untilApproved(
    async () =>
      call("/service/developer-key", {
        body: { device_code: code.device_code }
      }),
    code
  );
  await store(file, key);
  console.log(
    `Wrote the key for "${machine}" to ${file}; it expires ${expiresAt} unless used.`
  );
}

async function logout() {
  const key = (await readFile(file, "utf8").catch(() => "")).trim();
  if (key) {
    const revoked = await call("/service/developer-key/revoke", {
      headers: { "x-api-key": key }
    });
    // An expired or revoked key has nothing left to revoke.
    if (!revoked.ok && revoked.status !== 401)
      throw new Error(`revocation failed (HTTP ${revoked.status})`);
  }
  await rm(file, { force: true });
  console.log(`Signed this machine out; ${file} is gone.`);
}

async function registryToken() {
  const key = (await readFile(file, "utf8").catch(() => "")).trim();
  if (!key) throw new Error(`no machine key in ${file}: run storm-secrets login`);
  const { ok, status, result } = await call("/service/token", {
    headers: { "x-api-key": key },
    body: { aud: "registry-worker" }
  });
  if (!ok || typeof result.token !== "string")
    throw new Error(
      status === 401
        ? "the machine key was refused: it expired, was revoked, or you lost access (storm-secrets login)"
        : `the exchange failed (HTTP ${status})`
    );
  process.stdout.write(`${result.token}\n`);
}

const [command, ...args] = process.argv.slice(2);
try {
  if (command === "login" && args.length <= 1) await login(...args);
  else if (command === "logout" && args.length === 0) await logout();
  else if (command === "registry-token" && args.length === 0)
    await registryToken();
  else {
    console.error(
      "Usage: storm-secrets login [machine] | storm-secrets logout | storm-secrets registry-token"
    );
    process.exitCode = 2;
  }
} catch (error) {
  console.error(`storm-secrets ${command}: ${error.message}`);
  process.exitCode = 1;
}
