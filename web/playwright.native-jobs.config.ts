import { defineConfig } from "@playwright/test";

// Deliberately does not import the ordinary globalSetup: this suite must never spawn a
// packaged/dev daemon, run a provider CLI, discover accounts, or use ambient host state.
export default defineConfig({
  testDir: "./e2e/native-jobs",
  testMatch: "*.spec.ts",
  workers: 1,
  fullyParallel: false,
  use: { headless: true },
  outputDir: "../.dev/native-jobs-browser-results",
});
