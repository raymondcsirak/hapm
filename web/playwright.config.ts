import { defineConfig } from "@playwright/test";

// test/ui.sh starts what these tests need and sets HAPM_URL.
export default defineConfig({
  testDir: "e2e",
  workers: 1,
  reporter: "list",
  use: { baseURL: process.env.HAPM_URL, channel: "chrome", screenshot: "only-on-failure" },
});
