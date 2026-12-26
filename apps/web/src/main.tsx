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

import { ThemeProvider, useThemeMode } from "@cyclone-ui/state/theme";
import { config } from "@cyclone-ui/tokens/tamagui";
import { Theme } from "@tamagui/core";
import { MotionConfig } from "motion/react";
import type { PropsWithChildren } from "react";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import { Toaster } from "./components/ui/toast";
import "./global.css";
import "./tamagui.generated.css";

// The router and `mindctl dashboard serve` admit runtime <style> elements only
// with this response's nonce; a static host leaves the placeholder.
const meta = document.querySelector<HTMLMetaElement>(
  'meta[name="csp-nonce"]'
)?.content;
const nonce = meta && meta !== "__CSP_NONCE__" ? meta : undefined;

function BaseTheme({ children }: PropsWithChildren) {
  const mode = useThemeMode();

  return <Theme name={`${mode}_base`}>{children}</Theme>;
}

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    {/* Tabs animate with motion, whose popLayout adds a <style>. */}
    <MotionConfig nonce={nonce}>
      <ThemeProvider config={config} nonce={nonce}>
        <BaseTheme>
          <App />
          <Toaster position="bottom-right" nonce={nonce} />
        </BaseTheme>
      </ThemeProvider>
    </MotionConfig>
  </StrictMode>
);
