// Looks for outdated browser patterns with the guides of the browser makers (PLAN.md, section 8).
// The tool would report its use to Google; it does not get the chance.
import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';

const tool = '../node_modules/modern-web-guidance/skills/modern-web-guidance/modern-web.mjs';
const path = (name) => fileURLToPath(new URL(name, import.meta.url));
const output = execFileSync(
  process.execPath,
  [path(tool), 'legacy-scan', path('../src'), '--json', '--telemetry=false'],
  { encoding: 'utf8', env: { ...process.env, DISABLE_TELEMETRY: '1' } }
);
const { totalFindings, guides, scannedFileCount } = JSON.parse(output);
process.stdout.write(`${scannedFileCount} files, ${totalFindings} outdated patterns\n`);
if (totalFindings > 0) {
  process.stdout.write(`${JSON.stringify(guides, null, 2)}\n`);
  process.exitCode = 1;
}
