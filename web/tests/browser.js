// Without a browser the tests are skipped and say why; in CI they fail instead.
import { chromium, test as base } from '@playwright/test';

/** Skips a test before it asks for the browser. The global setup, in another process, left the reason. */
export const test = base.extend({
  browserIsHere: [
    async ({}, use, testInfo) => {
      const reason = process.env.YT2AORG_WEB_SKIP ?? '';
      testInfo.skip(Boolean(reason), reason);
      await use(undefined);
    },
    { auto: true }
  ]
});

/** @returns {Promise<string>} why Chromium does not start, or '' */
export async function missingBrowser() {
  try {
    const browser = await chromium.launch();
    await browser.close();
    return '';
  } catch (error) {
    const text = String(error instanceof Error ? error.message : error);
    if (text.includes("Executable doesn't exist")) {
      return "Chromium for Playwright is missing: run 'npx playwright install chromium' in the folder web";
    }
    return `Chromium does not start: ${text.split('\n').slice(0, 5).join(' ')}`;
  }
}

/** @param {string} reason @returns {boolean} whether the tests are skipped */
export function skipOrFail(reason) {
  if (!reason) return false;
  if (process.env.CI || process.env.YT2AORG_WEB_REQUIRED) {
    throw new Error(`These tests must run here, but ${reason}`);
  }
  process.stderr.write(
    `\nSKIPPED: all tests in the browser. ${reason}.\nYT2AORG_WEB_REQUIRED=1 makes this an error.\n\n`
  );
  process.env.YT2AORG_WEB_SKIP = reason;
  return true;
}

export default async function setup() {
  skipOrFail(await missingBrowser());
}
