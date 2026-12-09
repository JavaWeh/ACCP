import { defineConfig } from "@playwright/test";

export default defineConfig({
  testDir: "./tests",
  testMatch: [
    "ui.spec.ts",
    "diff.spec.ts",
    "returnTo.spec.ts",
    "event-stream.spec.ts",
    "routing.spec.ts",
    "mywork.spec.ts",
    "notifications.spec.ts",
    "audit.spec.ts",
    "gitProviders.spec.ts",
    "comments.spec.ts",
    "toolTimeline.spec.ts",
    "savedViews.spec.ts",
    "interactions.spec.ts",
    "dagModel.spec.ts",
  ],
  timeout: 30000,
  workers: 1,
  use: {
    locale: "zh-CN",
    channel: process.env.ACCP_UI_BROWSER || "chromium",
    baseURL: "http://127.0.0.1:18083",
    viewport: { width: 1440, height: 1000 },
    trace: "off",
    screenshot: "only-on-failure",
  },
  webServer: process.env.ACCP_UI_MANAGED_SERVER
    ? undefined
    : {
        command:
          "node node_modules/vite/bin/vite.js --host 127.0.0.1 --port 18083 --strictPort",
        url: "http://127.0.0.1:18083",
        reuseExistingServer: false,
      },
  reporter: [["list"]],
  outputDir: "test-results/ui",
});
