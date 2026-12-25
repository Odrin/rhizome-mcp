import { defineConfig } from "@playwright/test";

process.env.BOARD_TEST_RENDERER ||= "preview";

export default defineConfig({
  testDir: "./tests",
  timeout: 120_000,
  workers: 1,
  retries: 0,
  forbidOnly: true,
  use: { browserName: "chromium", headless: true, timezoneId: "UTC" },
});
