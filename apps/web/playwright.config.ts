import { defineConfig, devices } from "@playwright/test";

// Runs the release binary (nx run mindctl:build) with e2e/router.yaml, and the
// same binary as a dashboard host for another origin. State stays under tmp/.
const state = "../../tmp/web-e2e";
const binary = "../../dist/apps/mindctl/mindctl";
const env = {
  // serve updates connected clients' settings, so keep it out of the real home.
  HOME: `${process.cwd()}/${state}/home`,
  XDG_STATE_HOME: `${process.cwd()}/${state}/state`,
  // The fake agents come first.
  PATH: `${process.cwd()}/e2e/agents:${process.env.PATH}`,
  XDG_CONFIG_HOME: `${process.cwd()}/${state}/config`,
  E2E_GATEWAY_TOKEN: "e2e-gateway-token",
  E2E_CLASSIFIER_TOKEN: "e2e-classifier-token",
  E2E_MANAGEMENT_TOKEN: "e2e-management-token",
  E2E_PROVIDER_KEY: "e2e-provider-key",
  E2E_ENCRYPTION_KEY: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
};

/** Where programs on the router's machine keep their records. */
export const ROUTER_HOME = env.HOME;

/** Another machine with mindctl, which joins the router through its relay. */
export const MACHINE = {
  binary,
  env: {
    ...env,
    HOME: `${process.cwd()}/${state}/machine/home`,
    XDG_STATE_HOME: `${process.cwd()}/${state}/machine/state`,
    XDG_CONFIG_HOME: `${process.cwd()}/${state}/machine/config`
  }
};

export default defineConfig({
  testDir: "e2e",
  // The thread tests take up to 20 seconds on a fast machine.
  timeout: 60_000,
  // Each thread test also runs agents and git, so more of them at once time out.
  workers: process.env.CI ? undefined : 6,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 1 : 0,
  use: {
    baseURL: "http://127.0.0.1:18787",
    timezoneId: "UTC",
    trace: "retain-on-failure"
  },
  projects: [{ name: "chromium", use: { ...devices["Desktop Chrome"] } }],
  webServer: [
    {
      // This server starts first. A machine paired by an earlier run would keep
      // the next one from joining in time.
      command: `rm -rf ${state} && mkdir -p ${state}/state ${state}/config ${state}/home && ${binary} serve --config e2e/router.yaml`,
      url: "http://127.0.0.1:18787/dashboard/",
      env,
      reuseExistingServer: false
    },
    {
      command: `${binary} dashboard serve --router-url http://127.0.0.1:18787 --listen 127.0.0.1:18790`,
      url: "http://127.0.0.1:18790/dashboard/",
      env,
      reuseExistingServer: false
    },
    {
      command: `mkdir -p ${state}/machine/state ${state}/machine/config ${state}/machine/home && ${binary} serve --config e2e/machine.yaml`,
      url: "http://127.0.0.1:18791/dashboard/",
      env: MACHINE.env,
      reuseExistingServer: false
    }
  ]
});
