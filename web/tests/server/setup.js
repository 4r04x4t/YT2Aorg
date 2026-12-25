// Runs once before the tests with the real server: is everything here, and the program built?
import { execFileSync } from 'node:child_process';
import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { missingBrowser, skipOrFail } from '../browser.js';

const root = fileURLToPath(new URL('../../../', import.meta.url));

export default async function setup() {
  const reason = (await missingBrowser()) || missingHere();
  if (skipOrFail(reason)) return undefined;
  const folder = mkdtempSync(join(tmpdir(), 'yt2aorg-web-build-'));
  process.env.YT2AORG_WEB_FOLDER = folder;
  // The certificate of the test's archive.org, made by the tool that comes with Go.
  const goroot = execFileSync('go', ['env', 'GOROOT'], { encoding: 'utf8' }).trim();
  const names = 'archive.org,s3.us.archive.org,www.youtube.com,localhost,127.0.0.1';
  execFileSync(
    'go',
    [
      'run',
      join(goroot, 'src/crypto/tls/generate_cert.go'),
      '--ca',
      '--ecdsa-curve=P256',
      '--duration=24h',
      `--host=${names}`
    ],
    { cwd: folder, stdio: ['ignore', 'ignore', 'pipe'] }
  );
  process.env.YT2AORG_WEB_BINARY ||= build(join(folder, 'yt2aorg'));
  return () => rmSync(folder, { recursive: true, force: true });
}

/** @param {string} program */
function build(program) {
  execFileSync('go', ['build', '-o', program, './cmd/yt2aorg'], {
    cwd: root,
    stdio: 'inherit',
    env: { ...process.env, CGO_ENABLED: '0' }
  });
  return program;
}

/** @returns {string} what these tests need besides a browser */
function missingHere() {
  if (process.platform !== 'linux') return 'the program accepts the test certificates only on Linux';
  try {
    execFileSync('go', ['version'], { stdio: 'ignore' });
  } catch {
    return 'Go is not installed';
  }
  const program = process.env.YT2AORG_WEB_BINARY;
  return program && !existsSync(program) ? `YT2AORG_WEB_BINARY names ${program}, which does not exist` : '';
}
