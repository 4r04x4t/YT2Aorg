// A page that watches itself: no request to another place, nothing in the console, no violation of the
// security policy.

/**
 * @param {import('@playwright/test').Page} page
 * @param {{addresses: () => string[], harmless: (text: string, url: string) => boolean}} options
 * @returns {Promise<{finish: () => Promise<string[]>}>} finish tells everything strange that was seen
 */
export async function watch(page, { addresses, harmless }) {
  /** @type {string[]} */
  const strange = [];
  page.on('console', (message) => {
    // Another program on this computer changed a network interface; the page just asks again.
    if (message.text().includes('net::ERR_NETWORK_CHANGED')) return;
    const { url } = message.location();
    if (!harmless(message.text(), url)) strange.push(`${message.type()}: ${message.text()} ${url}`);
  });
  page.on('pageerror', (error) => strange.push(`error: ${error.message}`));
  page.context().on('request', (request) => {
    if (!addresses().some((address) => request.url().startsWith(address))) {
      strange.push(`request to ${request.url()}`);
    }
  });
  await page.addInitScript(() => {
    window.violations = [];
    document.addEventListener('securitypolicyviolation', (event) => {
      window.violations.push(`${event.violatedDirective} ${event.blockedURI}`);
    });
  });
  return {
    async finish() {
      if (!page.isClosed()) strange.push(...(await page.evaluate(() => window.violations ?? [])));
      return strange;
    }
  };
}
