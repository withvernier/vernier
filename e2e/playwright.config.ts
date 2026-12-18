import { defineConfig } from "@playwright/test";

const projects = (["light", "dark"] as const).flatMap((colorScheme) =>
  [390, 1024, 1440].map((width) => ({
    name: `${colorScheme}-${width}`,
    use: { colorScheme, viewport: { width, height: 900 } },
  })),
);

export default defineConfig({
  projects,
  workers: 2,
  forbidOnly: Boolean(process.env.CI),
  reporter: [["list"], ["html", { open: "never" }]],
  use: {
    channel: process.env.CHROME_CHANNEL || undefined,
    serviceWorkers: "block",
    timezoneId: "Europe/Moscow",
    locale: "ru-RU",
    reducedMotion: "reduce",
    deviceScaleFactor: 1,
    screenshot: "only-on-failure",
    trace: "retain-on-failure",
  },
  snapshotPathTemplate: "{testDir}/.baselines/{platform}/{projectName}/{testName}/{arg}{ext}",
  updateSnapshots: "none",
});
