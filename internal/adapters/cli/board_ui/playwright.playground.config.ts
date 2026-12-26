import { defineConfig } from "@playwright/test";
export default defineConfig({
  testDir: "./playground/tests",
  workers: 1,
  retries: 0,
  forbidOnly: true,
  use: {
    browserName: "chromium",
    timezoneId: "UTC",
    baseURL: "http://127.0.0.1:4173",
  },
  webServer: {
    command: "npm run playground",
    url: "http://127.0.0.1:4173/playground/",
    reuseExistingServer: false,
    timeout: 30000,
  },
});
