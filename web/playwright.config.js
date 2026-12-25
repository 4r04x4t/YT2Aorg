import { defineConfig } from '@playwright/test';

/** Every test starts its own fake server with the built page, so nothing is shared and all run at once. */
export default defineConfig({
  testDir: 'tests/e2e',
  // Without a browser it skips the tests and says so; in CI it fails.
  globalSetup: './tests/browser.js',
  fullyParallel: true,
  forbidOnly: Boolean(process.env.CI),
  // A second try is reported as flaky; it only covers a busy machine.
  retries: process.env.CI ? 1 : 0,
  workers: process.env.CI ? 2 : 4,
  timeout: 60_000,
  expect: { timeout: 10_000 },
  reporter: [['list'], ['html', { open: 'never' }]],
  use: {
    locale: 'en-GB',
    timezoneId: 'Europe/Budapest',
    contextOptions: { reducedMotion: 'reduce' },
    trace: 'retain-on-failure'
  },
  projects: [
    { name: 'desktop', use: { viewport: { width: 1280, height: 800 } } },
    { name: 'phone', use: { viewport: { width: 360, height: 740 }, isMobile: true, hasTouch: true } }
  ]
});
