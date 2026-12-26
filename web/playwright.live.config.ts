import { defineConfig, devices } from "@playwright/test";

// The console on a real control plane with real hosts. deploy/test/run.sh sets them up.
export default defineConfig({
  testDir: "e2e-live",
  workers: 1,
  forbidOnly: !!process.env.CI,
  maxFailures: 1, // each step builds on the one before
  timeout: 8 * 60_000,
  expect: { timeout: 60_000 },
  reporter: "list",
  outputDir: "test-results/live",
  use: {
    ...devices["Desktop Chrome"], locale: "en-US", timezoneId: "America/Chicago", actionTimeout: 30_000,
    baseURL: process.env.CRAFTMATRIX_URL, ignoreHTTPSErrors: true, permissions: ["clipboard-read", "clipboard-write"],
  },
});
