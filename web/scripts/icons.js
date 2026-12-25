// Draws the PNG icons from public/icon.svg. Run it by hand after a change of the drawing.
import { chromium } from '@playwright/test';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

const folder = new URL('../public/', import.meta.url);
const svg = readFileSync(new URL('icon.svg', folder), 'utf8');
const browser = await chromium.launch();
for (const size of [192, 512]) {
  const page = await browser.newPage({ viewport: { width: size, height: size } });
  await page.setContent(`<style>body{margin:0}svg{display:block;width:100vw}</style>${svg}`);
  const path = fileURLToPath(new URL(`icon-${size}.png`, folder));
  await page.screenshot({ path, omitBackground: true });
}
await browser.close();
