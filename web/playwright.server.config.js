import { defineConfig } from '@playwright/test';

/**
 * The real program with the built page in a real browser. archive.org and yt-dlp are copies, see tests/server.
 * The program is built from this source tree; YT2AORG_WEB_BINARY=/path/to/yt2aorg tests another one.
 */
export default defineConfig({
  testDir: 'tests/server',
  globalSetup: './tests/server/setup.js',
  fullyParallel: true,
  forbidOnly: Boolean(process.env.CI),
  retries: process.env.CI ? 1 : 0,
  workers: process.env.CI ? 2 : 3,
  timeout: 120_000,
  expect: { timeout: 20_000 },
  outputDir: 'test-results/server',
  reporter: [['list'], ['html', { open: 'never', outputFolder: 'playwright-report/server' }]],
  use: {
    actionTimeout: 30_000,
    viewport: { width: 1280, height: 800 },
    locale: 'en-GB',
    timezoneId: 'Europe/Budapest',
    contextOptions: { reducedMotion: 'reduce' },
    launchOptions: {
      // The browser finds no other computer. One made-up name leads to this one, for the test of rebinding.
      args: [
        '--host-resolver-rules=MAP rebind.example 127.0.0.1, MAP * ~NOTFOUND, EXCLUDE localhost, EXCLUDE 127.0.0.1'
      ]
    },
    trace: 'retain-on-failure'
  }
});
