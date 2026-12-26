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

import { cycloneUI } from "@cyclone-ui/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

// The router embeds the build from internal/api/dashboard/dist and serves it
// under /dashboard/. Asset URLs are relative, so the same build also works
// from any path on another host (see src/router.ts). In development, API calls
// stay same-origin and are proxied to a local router (MINDCTL_URL, default
// http://127.0.0.1:8080).
const router = process.env.MINDCTL_URL || "http://127.0.0.1:8080";

export default defineConfig({
  base: "./",
  // The router's policy blocks inline <style>, so the theme CSS is written to a
  // file the entry imports instead of being injected at runtime.
  plugins: [react(), cycloneUI({ outputCSS: "./src/tamagui.generated.css" })],
  build: {
    outDir: "../../internal/api/dashboard/dist",
    emptyOutDir: true,
    manifest: true
  },
  server: {
    proxy: {
      "/v8/management": router,
      "/dashboard/oidc": router
    }
  }
});
