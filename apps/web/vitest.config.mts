import { defineConfig } from "vitest/config";

// Unit tests cover plain modules; the Tamagui compiler in vite.config.mts
// does not run under Vitest.
export default defineConfig({
  test: {
    environment: "node",
    include: ["src/**/*.test.{ts,tsx}"]
  }
});
