import AxeBuilder from '@axe-core/playwright';
import { jobId, problemKeys } from '../../fake/data.js';
import { button, expect, heading, test } from './fixtures.js';

/** The job of a problem in the scenario `attention`. @param {string} key */
const problemId = (key) => jobId(problemKeys().indexOf(key));

const pages = {
  busy: [
    '/',
    '/add',
    '/jobs',
    '/jobs?view=history',
    `/jobs/${jobId(0)}`,
    `/jobs/${jobId(6)}`,
    '/channels',
    '/channels/new',
    '/channels/UCExample1Channel0000000',
    '/settings',
    '/settings/archive-keys',
    '/settings/routes',
    '/nothing'
  ],
  fresh: ['/', '/setup', '/settings/archive-keys', '/settings/routes'],
  attention: [
    '/',
    '/jobs?view=attention',
    `/jobs/${jobId(4)}`,
    `/jobs/${jobId(60)}`,
    ...['session_member', 'kept_private', 'recording_incomplete'].map((key) => `/jobs/${problemId(key)}`),
    '/channels',
    '/channels/UCExample1Channel0000000'
  ],
  large: ['/jobs']
};

/** Opens what is closed, so that it is looked at too. */
async function unfold(page) {
  await page.evaluate(() => document.querySelectorAll('details').forEach((one) => (one.open = true)));
}

async function violations(page) {
  const { violations: found } = await new AxeBuilder({ page })
    .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa', 'wcag22aa', 'best-practice'])
    .analyze();
  return found.map(({ id, nodes }) => `${id}: ${nodes.map((node) => node.target.join(' ')).join(', ')}`);
}

/** How far the page can be scrolled to the side. */
const overflow = (page) =>
  page.evaluate(() => {
    const { scrollWidth, clientWidth } = document.documentElement;
    if (scrollWidth <= clientWidth) return [];
    return [...document.querySelectorAll('body *')]
      .filter((node) => node.getBoundingClientRect().right > clientWidth + 1)
      .map((node) => `${node.tagName}.${node.className} ${node.textContent?.trim().slice(0, 40)}`)
      .slice(0, 5);
  });

for (const [scenario, paths] of Object.entries(pages)) {
  for (const language of ['en', 'hu']) {
    test.describe(`${scenario}, ${language}`, () => {
      test.use({ scenario, language });

      test('axe finds nothing in light and dark', async ({ page, app }) => {
        test.setTimeout(240_000);
        for (const path of paths) {
          await app.go(path);
          await page.waitForLoadState('networkidle').catch(() => {});
          await unfold(page);
          for (const colorScheme of ['light', 'dark']) {
            await page.emulateMedia({ colorScheme });
            expect([path, colorScheme, await violations(page)]).toEqual([path, colorScheme, []]);
          }
        }
      });

      test('nothing scrolls to the side at 320 pixels or with text twice as large', async ({ page, app }) => {
        test.setTimeout(240_000);
        for (const path of paths) {
          await page.setViewportSize({ width: 320, height: 640 });
          await app.go(path);
          await page.waitForLoadState('networkidle').catch(() => {});
          await unfold(page);
          expect([path, '320', await overflow(page)]).toEqual([path, '320', []]);
          await page.setViewportSize({ width: 640, height: 640 });
          await page.evaluate(() => {
            const sheet = new CSSStyleSheet();
            sheet.replaceSync(':root { font-size: 200% !important }');
            document.adoptedStyleSheets = [sheet];
          });
          expect([path, '200 %', await overflow(page)]).toEqual([path, '200 %', []]);
        }
      });
    });
  }
}

test('axe finds nothing on the login page, in the preview and in a dialog', async ({ page, server }) => {
  await page.goto(`${server.address}/login#t=used`);
  await expect(page.locator('.notice')).toBeVisible();
  expect(await violations(page)).toEqual([]);
  await page.evaluate(() => (window.location.hash = '#t=good'));
  await expect(heading(page)).toHaveText('Overview');

  await page.goto(`${server.address}/add`);
  await page.getByLabel('Links').fill('https://www.youtube.com/playlist?list=12\nno link');
  await button(page, 'Show preview').click();
  await expect(page.getByText(/Checking link/)).toBeVisible();
  expect(await violations(page)).toEqual([]);
  for (let i = 0; i < 3; i++) server.tick();
  await page.getByRole('radio', { name: 'Your own collection' }).check();
  await button(page, 'Archive 12 videos').click();
  await expect(page.getByText('Only letters, digits')).toBeVisible();
  expect(await violations(page)).toEqual([]);

  await page.goto(`${server.address}/add`);
  await button(page, 'Discard').click();
  const several = ['https://www.twitch.tv/videos/1000004', 'login', 'halfway', 'stored', '@toomany-some'];
  const links = several.map((name) => (name.startsWith('https') ? name : `https://www.youtube.com/${name}`));
  await page.getByLabel('Links').fill(links.join('\n'));
  await button(page, 'Show preview').click();
  for (let i = 0; i < links.length; i++) server.tick();
  await page.getByRole('radio', { name: 'Test collection' }).check();
  await expect(page.getByText(/the video exists nowhere/)).toBeVisible();
  expect(await violations(page)).toEqual([]);
  await page.setViewportSize({ width: 320, height: 640 });
  expect(await overflow(page)).toEqual([]);
  await page.setViewportSize({ width: 1280, height: 800 });

  await page.goto(`${server.address}/jobs/${jobId(3)}`);
  await button(page, 'Cancel the job').click();
  await expect(page.getByRole('dialog')).toBeVisible();
  expect(await violations(page)).toEqual([]);
});

test('every control is large enough for a finger', async ({ page, app }) => {
  for (const path of pages.busy) {
    await app.go(path);
    await page.waitForLoadState('networkidle').catch(() => {});
    await unfold(page);
    const small = await page.evaluate(() => {
      const controls =
        'button, select, textarea, input:not([type=checkbox], [type=radio]), label.choice, nav a, summary';
      return [...document.querySelectorAll(controls)]
        .map((node) => [node, node.getBoundingClientRect()])
        .filter(([, box]) => box.width > 0 && (box.width < 43.5 || box.height < 43.5))
        .map(([node, box]) => `${node.tagName} ${node.textContent?.trim()} ${box.width}x${box.height}`);
    });
    expect([path, small]).toEqual([path, []]);
  }
});

for (const language of ['en', 'hu']) {
  test.describe(`the steps of a job, ${language}`, () => {
    test.use({ language });

    test('have names that do not run into each other', async ({ page, app }) => {
      await app.go(`/jobs/${jobId(0)}`);
      await page.locator('main ol li').first().waitFor();
      for (const width of [320, 360, 375, 390, 412, 480, 768]) {
        await page.setViewportSize({ width, height: 800 });
        const touching = await page.evaluate(async () => {
          // Chromium may measure the list and its steps by two different widths until it has painted.
          const painted = () =>
            new Promise((done) => {
              requestAnimationFrame(done);
            });
          await painted();
          await painted();
          const steps = [...document.querySelectorAll('main ol li')];
          const lines = (/** @type {Element} */ step) => {
            const range = document.createRange();
            range.selectNodeContents(step.lastElementChild ?? step);
            return [...range.getClientRects()];
          };
          const close = (/** @type {DOMRect} */ a, /** @type {DOMRect} */ b) =>
            a.right + 3 > b.left && a.bottom > b.top && b.bottom > a.top;
          // Every step is once the current one, whose name is bold.
          return steps.flatMap((current) => {
            for (const step of steps) step.classList.toggle('current', step === current);
            return steps
              .slice(1)
              .filter((step, index) => lines(steps[index]).some((a) => lines(step).some((b) => close(a, b))))
              .map((step) => `${current.textContent?.trim()}: ${step.textContent?.trim()}`);
          });
        });
        expect([width, touching]).toEqual([width, []]);
      }
    });
  });
}

test('the focus is always visible and never behind the menu', async ({ page, app }) => {
  await app.go('/settings');
  await page.waitForLoadState('networkidle').catch(() => {});
  /** Everything that takes the focus shows a ring, and nothing lies on top of it. */
  const hidden = () =>
    page.evaluate(() => {
      const node = document.activeElement;
      if (!node || node === document.body) return null;
      const box = node.getBoundingClientRect();
      const top = document.elementFromPoint(box.x + box.width / 2, box.y + Math.min(box.height / 2, 20));
      const seen = Boolean(top && (node.contains(top) || top.contains(node)));
      const ring = getComputedStyle(node).outlineStyle !== 'none';
      return seen && ring ? null : `${node.tagName} ${node.textContent?.trim().slice(0, 30)}`;
    });
  for (let i = 0; i < 25; i++) {
    await page.keyboard.press('Tab');
    await expect.poll(hidden).toBe(null);
  }
});

/** Words that stand in two lines, because their column is narrower than they are. Settings have no words. */
const brokenWords = (page) =>
  page.evaluate(() => {
    const texts = [...document.querySelectorAll('dt, legend, label, h1, h2')].flatMap((node) => {
      const walker = document.createTreeWalker(node, NodeFilter.SHOW_TEXT);
      const found = [];
      while (walker.nextNode()) found.push(/** @type {Text} */ (walker.currentNode));
      return found;
    });
    const lines = (/** @type {Text} */ text, /** @type {number} */ start, /** @type {number} */ length) => {
      const range = document.createRange();
      range.setStart(text, start);
      range.setEnd(text, start + length);
      return new Set([...range.getClientRects()].map(({ top }) => Math.round(top))).size;
    };
    return texts
      .filter((text) => !text.parentElement?.closest('code, .mono'))
      .flatMap((text) =>
        [...text.data.matchAll(/[\p{L}\d]+/gu)]
          .filter(({ index, 0: word }) => lines(text, index, word.length) > 1)
          .map(([word]) => word)
      );
  });

for (const language of ['en', 'hu']) {
  test.describe(`names of things, ${language}`, () => {
    test.use({ language });

    test('are never broken in the middle of a word', async ({ page, app }) => {
      const addresses = [`/jobs/${jobId(6)}`, `/jobs/${jobId(11)}`, '/channels/new', '/settings', '/'];
      for (const width of [320, 360, 390, 430, 600, 1280]) {
        await page.setViewportSize({ width, height: 800 });
        for (const path of addresses) {
          await app.go(path);
          await page.waitForLoadState('networkidle').catch(() => {});
          expect([path, width, await brokenWords(page)]).toEqual([path, width, []]);
        }
      }
    });
  });
}
