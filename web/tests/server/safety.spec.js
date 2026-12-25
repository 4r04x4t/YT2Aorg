import http from 'node:http';
import https from 'node:https';
import { once } from 'node:events';
import { add, button, expect, heading, login, ready, test, watchLink } from './fixtures.js';

/** A server on a free port of this computer. */
async function listen(server) {
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  return server.address().port;
}

test.describe('other pages', () => {
  // The browser reports what it was refused; that is the point.
  test.use({ provoked: /40[13]$|net::ERR_/ });

  test('a page of another program on this computer can do nothing with the login', async ({
    page,
    world
  }) => {
    world.publish('EXAMPLE0001', { title: 'A walk by the river' });
    await ready(page, world);
    const release = world.holdDownload('EXAMPLE0001');
    await add(page, world, [watchLink('EXAMPLE0001')]);

    const stranger = http.createServer((_, response) => {
      response.writeHead(200, { 'Content-Type': 'text/html' }).end('<!doctype html><title>x</title>');
    });
    const other = await page.context().newPage();
    // 127.0.0.1 with another port: the browser sends the cookie along, whatever SameSite says.
    const elsewhere = `http://127.0.0.1:${await listen(stranger)}/`;
    world.addresses.push(elsewhere);
    await other.goto(elsewhere);
    // The page never sees these answers, not even their status; only the protocol of the browser does.
    const protocol = await page.context().newCDPSession(other);
    await protocol.send('Network.enable');
    // The two events of one request come from two processes, in any order.
    const [requests, statuses] = [new Map(), new Map()];
    const status = (/** @type {string} */ name) =>
      [...statuses].find(([requestId]) => requests.get(requestId) === name)?.[1];
    protocol.on('Network.requestWillBeSent', ({ requestId, request }) => {
      requests.set(requestId, `${request.method} ${new URL(request.url).pathname}`);
    });
    protocol.on('Network.responseReceivedExtraInfo', ({ requestId, statusCode }) => {
      statuses.set(requestId, statusCode);
    });
    const seen = await other.evaluate(async (address) => {
      const simple = { method: 'POST', body: '{"text":"x"}', credentials: 'include', mode: 'no-cors' };
      const write = await fetch(`${address}/api/v1/previews`, /** @type {RequestInit} */ (simple)).catch(
        () => null
      );
      const read = await fetch(`${address}/api/v1/overview`, { credentials: 'include' }).catch(() => null);
      const end = await fetch(`${address}/api/v1/sessions`, {
        method: 'DELETE',
        credentials: 'include'
      }).catch(() => null);
      return [write, read, end];
    }, world.address);
    expect(seen).toEqual([null, null, null]);
    await expect.poll(() => status('POST /api/v1/previews')).toBe(403);
    await expect.poll(() => status('GET /api/v1/overview')).toBe(403);
    await other.close();
    stranger.close();

    await page.goto(`${world.address}/`);
    await expect(heading(page)).toHaveText('Overview');
    release();
  });
});

test.describe('a name that suddenly means this computer', () => {
  test.use({ provoked: /421$|Cross-Origin-Opener-Policy header has been ignored/ });

  test('gets nothing', async ({ page, world }) => {
    await world.start();
    world.address = `http://rebind.example:${world.port}`;
    const answer = await page.goto(world.address);
    expect(answer?.status()).toBe(421);
    expect(answer?.headers()['content-security-policy']).toContain("default-src 'none'");
  });
});

test.describe('with HTTPS', () => {
  // What the page still asked for when the logout arrived is refused.
  test.use({ ignoreHTTPSErrors: true, provoked: /^\/api\/v1\/(session|overview|settings\S*) 401$/ });

  /** The name of the cookie proves that the browser treats it as one for this host and HTTPS only. */
  async function expectSecureLogin(page) {
    const [cookie] = await page.context().cookies();
    expect(cookie).toMatchObject({ secure: true, httpOnly: true, sameSite: 'Strict' });
    expect(cookie?.name).toMatch(/^__Host-yt2aorg_/);
    await expect(page.getByText('Updates arrive at once.')).toBeVisible();
    await page.goto(new URL('/settings', page.url()).href);
    await button(page.locator('main'), 'Log out').click();
    await expect(page.getByText('You are logged out.')).toBeVisible();
  }

  test('of its own, with certificate files', async ({ page, world }) => {
    const { file, keyFile } = world.given.tls;
    world.address = `https://localhost:${world.port}`;
    world.configure(`  tls_cert: ${file}\n  tls_key: ${keyFile}\n  public_url: ${world.address}`);
    await world.start();
    await login(page, world);
    await expectSecureLogin(page);
  });

  test('of a proxy in front of it', async ({ page, world }) => {
    const proxy = https.createServer(world.given.tls, (request, response) => {
      const { url: path, method, headers } = request;
      const inner = http.request({ host: '127.0.0.1', port: world.port, path, method, headers }, (answer) => {
        response.writeHead(answer.statusCode ?? 502, answer.headers);
        answer.pipe(response);
      });
      inner.on('error', () => response.destroy());
      response.on('close', () => inner.destroy());
      request.pipe(inner);
    });
    world.address = `https://localhost:${await listen(proxy)}`;
    world.configure(`  public_url: ${world.address}`);
    await world.start();
    expect(world.printed).not.toContain('ssh ');
    await login(page, world);
    await expectSecureLogin(page);
    proxy.closeAllConnections();
    proxy.close();
  });
});
