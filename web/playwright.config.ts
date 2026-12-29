import { defineConfig } from "@playwright/test";

// test/ui.sh starts what these tests need and sets HAPM_URL.
// HAPM_BROWSER=chromium uses the browser of `npx playwright install chromium`.
export default defineConfig({
  testDir: "e2e",
  workers: 1,
  timeout: 180_000,
  reporter: "list",
  use: { baseURL: process.env.HAPM_URL, channel: process.env.HAPM_BROWSER ?? "chrome", screenshot: "only-on-failure" },
});
