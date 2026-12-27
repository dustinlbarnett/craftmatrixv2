import { defineConfig, devices } from "@playwright/test";

// Every flow runs in both themes. The second one proves that no screen depends on the first.
const themes = ["default", "test"] as const;

export default defineConfig<{ theme: string }>({
  testDir: "e2e",
  globalSetup: "./e2e/setup.ts",
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  timeout: 20_000,
  expect: { timeout: 5_000 },
  reporter: "list",
  // Requests of a page with a service worker do not reach page.route(). install.spec.ts allows it.
  use: { ...devices["Desktop Chrome"], locale: "en-US", timezoneId: "America/Chicago", trace: "retain-on-failure", serviceWorkers: "block" },
  projects: themes.map((theme) => ({ name: theme, use: { theme } })),
});
