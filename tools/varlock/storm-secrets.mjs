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
// (tools/varlock/storm-secrets.mjs); fix it there, then copy it again.
//
// A Varlock plugin for the platform secrets broker (secrets-worker), which
// reads Cloudflare's Secrets Store for machines that can't. Plan
// 2026-12-15-varlock-secrets-rotation, Task 4.
//
//   # @plugin(./tools/varlock/storm-secrets.mjs)
//   # @initStorm()          optional: url=, authUrl=, issuer=, organization=, github=
//   CLOUDFLARE_API_TOKEN=storm()        # the item's own name
//   STATE_KEY=storm("STATE_ACCESS_KEY") # or another one
//
// With organization=<ID>, a name not already `org_…` reads that
// organization's store entry, `org_<ID>__<NAME>`: the platform's deploy
// secrets are the global organization's.
//
// Credentials, the first that applies: a GitHub Actions run's OIDC token
// (needs `permissions: id-token: write`), exchanged at
// `/service/token/github`; or, with github=direct (or STORM_SECRETS_GITHUB=
// direct), sent to the broker itself, for a repository an organization
// registered as a reader of its secrets (plan 2026-12-17-org-secrets-vault);
// else the key in STORM_KEY_FILE (default ~/.config/storm/key), exchanged at
// `/service/token`. Either way, one 5-minute token and one broker call for
// every item a load resolves.

import { readFile, stat } from "node:fs/promises";
import { homedir } from "node:os";
import path from "node:path";
import { plugin } from "varlock/plugin-lib";
import { store } from "../scripts/src/device-flow.mjs";

const { SchemaError, ResolutionError } = plugin.ERRORS;

plugin.name = "storm-secrets";

const AUDIENCE = "secrets-platform";
const RESOLVE_PATH = "/api/v1/secrets/platform/resolve";
const KEY_TIP = [
  "Run `node tools/scripts/src/storm-secrets.mjs login` and approve the code",
  "(staff with two-factor on). A machine with no person at it uses a service",
  "user's svc_ key instead (STORM_KEY_FILE), granted",
  'token: ["secrets-platform"] in auth and registered by its organization',
  "as a reader of its secrets (set_secret_reader)."
].join("\n");
const DAY_MS = 24 * 60 * 60 * 1000;

const settings = {
  /** The broker; also the audience of a `direct` GitHub OIDC token. */
  url: "https://secrets.stormsoftware.com",
  /** Where auth's service endpoints answer. */
  authUrl: "https://stormsoftware.com/api/v1/auth",
  /** The token issuer: the audience a GitHub OIDC token is requested for. */
  issuer: "https://stormsoftware.com/api/v1/auth",
  /** Whose store entries bare names read; none: the bare name. */
  organization: "",
  /** `direct`: a GitHub run sends GitHub's own token to the broker. */
  github: ""
};

const trimmed = value => String(value).replace(/\/+$/, "");

const post = (url, init) =>
  fetch(url, {
    method: "POST",
    ...init,
    signal: AbortSignal.timeout(30_000)
  }).catch(error => {
    throw new ResolutionError(`Couldn't reach ${url}: ${error.message}`);
  });

/** A 5-minute token for the broker, from this run's or machine's credential. */
async function platformToken(env = process.env) {
  const exchange = async (endpoint, headers, body) => {
    const url = `${trimmed(settings.authUrl)}${endpoint}`;
    const response = await post(url, {
      // Better Auth answers a POST without a JSON content type with 415.
      headers: { ...headers, "content-type": "application/json" },
      body: JSON.stringify(body)
    });
    if (!response.ok) {
      throw new ResolutionError(
        `auth refused the credential at ${endpoint} (HTTP ${response.status})`,
        { tip: KEY_TIP }
      );
    }

    return (await response.json()).token;
  };

  if (env.ACTIONS_ID_TOKEN_REQUEST_URL && env.ACTIONS_ID_TOKEN_REQUEST_TOKEN) {
    // A registered repository's run proves itself to the broker directly.
    const direct =
      (settings.github || env.STORM_SECRETS_GITHUB?.trim()) === "direct";
    const url = new URL(env.ACTIONS_ID_TOKEN_REQUEST_URL);
    url.searchParams.set(
      "audience",
      trimmed(direct ? settings.url : settings.issuer)
    );
    const response = await fetch(url, {
      headers: {
        authorization: `Bearer ${env.ACTIONS_ID_TOKEN_REQUEST_TOKEN}`
      },
      signal: AbortSignal.timeout(30_000)
    });
    if (!response.ok) {
      throw new ResolutionError(
        `GitHub refused an OIDC token (HTTP ${response.status})`,
        { tip: "The job needs `permissions: id-token: write`." }
      );
    }
    const { value } = await response.json();
    if (direct) return value;

    return exchange(
      "/service/token/github",
      { authorization: `Bearer ${value}` },
      { aud: AUDIENCE }
    );
  }

  const file =
    env.STORM_KEY_FILE?.trim() || path.join(homedir(), ".config/storm/key");
  const key = await readFile(file, "utf8").then(
    text => text.trim(),
    () => ""
  );
  if (!key) {
    throw new ResolutionError(`No platform key in ${file}`, { tip: KEY_TIP });
  }

  return exchange(
    "/service/token",
    { "x-api-key": await rotated(file, key) },
    { aud: AUDIENCE }
  );
}

/**
 * A person's key (`dev_`) a day old, swapped for a new one first, so a
 * laptop needs no timer; the old one works for another hour. A failed swap
 * keeps the old key, which still has days left.
 */
async function rotated(file, key) {
  if (!key.startsWith("dev_")) return key;
  const { mtimeMs } = await stat(file);
  if (Date.now() - mtimeMs < DAY_MS) return key;
  try {
    const response = await post(
      `${trimmed(settings.authUrl)}/service/rotate-key`,
      {
        headers: { "x-api-key": key, "content-type": "application/json" },
        body: "{}"
      }
    );
    if (!response.ok) return key;
    const { key: next } = await response.json();
    await store(file, next);

    return next;
  } catch {
    return key;
  }
}

/** The values of `names`, in one broker call. */
async function fetchValues(names) {
  const response = await post(`${trimmed(settings.url)}${RESOLVE_PATH}`, {
    headers: {
      authorization: `Bearer ${await platformToken()}`,
      "content-type": "application/json"
    },
    body: JSON.stringify({ names })
  });
  const body = await response.json().catch(() => ({}));
  if (response.status === 403) {
    throw new ResolutionError(
      `The broker refused ${body.refused?.join(", ") || "these names"}`,
      {
        tip: "An organization's secret must exist and its organization must register this caller as a reader (/admin/secrets, set_secret_reader); a GitHub run reads only in the registered environment. A platform name must be granted in secrets-worker's platform.ts."
      }
    );
  }
  if (!response.ok || !body.values) {
    throw new ResolutionError(
      `The broker failed (HTTP ${response.status}): ${body.error ?? "no answer"}`
    );
  }

  return body.values;
}

// Varlock resolves items in parallel: names asked for within a few
// milliseconds of each other share one call.
let pending;
function read(name) {
  if (!pending) {
    const batch = { names: new Set() };
    batch.values = new Promise(resolve => {
      setTimeout(resolve, 25);
    }).then(() => {
      pending = undefined;

      return fetchValues([...batch.names]);
    });
    pending = batch;
  }
  pending.names.add(name);

  return pending.values.then(values => {
    if (typeof values[name] !== "string") {
      throw new ResolutionError(`The broker returned no value for ${name}`);
    }

    return values[name];
  });
}

plugin.registerRootDecorator({
  name: "initStorm",
  description: "Where the platform secrets broker and auth answer",
  isFunction: true,
  process(argsVal) {
    const { url, authUrl, issuer, organization, github } =
      argsVal.objArgs ?? {};

    return { url, authUrl, issuer, organization, github };
  },
  async execute(resolvers) {
    for (const [setting, resolver] of Object.entries(resolvers)) {
      if (resolver) settings[setting] = String(await resolver.resolve());
    }
  }
});

plugin.registerResolverFunction({
  name: "storm",
  label: "Read a platform secret through secrets-worker",
  impliesSensitive: true,
  argsSchema: { type: "array", arrayMaxLength: 1 },
  process() {
    const [nameArg] = this.arrArgs ?? [];
    if (nameArg && !nameArg.isStatic) {
      throw new SchemaError("storm() takes a secret's name as a plain string");
    }
    const name = nameArg ? String(nameArg.staticValue) : this.parent?.key;
    if (!name) throw new SchemaError("storm() needs a secret's name");

    return { name };
  },
  async resolve({ name }) {
    return read(
      settings.organization && !name.startsWith("org_")
        ? `org_${settings.organization}__${name}`
        : name
    );
  }
});
