import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: "./tests",
  timeout: 120_000,
  workers: 1,
  retries: 0,
  forbidOnly: true,
  use: { browserName: "chromium", headless: true, timezoneId: "UTC" },
});
