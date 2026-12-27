// Appends the licenses of page-runtime packages the default build never bundles to the app's THIRD-PARTY-NOTICES.txt (#1693). React and
// Lucide are bundled by the default build too, so Vite's own notices already carry them.
// Usage: node runtime-notices.mjs <app dist directory>. Running it twice changes nothing.
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

const MARK = '<!-- page runtime -->';
const packages = [
  ['dayjs', 'MIT'],
  ['acorn', 'MIT'],
  ['es-module-lexer', 'MIT'],
  ['htm', 'Apache-2.0'],
  ['@tailwindcss/browser', 'MIT'],
];

const [directory] = process.argv.slice(2);
if (!directory) throw new Error('usage: runtime-notices.mjs <dist directory>');
// These are direct dependencies of the app, so they sit under its own node_modules.
const modules = new URL('../typescript/app/node_modules/', import.meta.url).pathname;
const file = join(directory, 'THIRD-PARTY-NOTICES.txt');
const current = readFileSync(file, 'utf8');
const base = current.includes(MARK) ? current.slice(0, current.indexOf(MARK)) : current;
let added = `${MARK}\n`;
for (const [name, license] of packages) {
  const root = join(modules, name);
  const { version } = JSON.parse(readFileSync(join(root, 'package.json'), 'utf8'));
  const heading = `## ${name} - ${version} (${license})`;
  const text = readFileSync(join(root, 'LICENSE'), 'utf8').trim();
  if (!base.includes(heading)) added += `\n${heading}\n\n${text}\n`;
}
// The whiteboard's two fonts travel inside its script, where no package names their license (#9466).
for (const [font, name] of [['Excalifont', 'excalifont'], ['Nunito', 'nunito']]) {
  const license = new URL(`../typescript/app/src/board/LICENSE.${name}`, import.meta.url);
  added += `\n## ${font} font (OFL-1.1)\n\n${readFileSync(license, 'utf8').trim()}\n`;
}
const emojiLicense = new URL('../../../design/browser-ui/src/emoji-picker/LICENSE.unicode', import.meta.url);
added += `\n## Unicode Emoji 17.0 and CLDR 48 (Unicode-3.0)\n\n${readFileSync(emojiLicense, 'utf8').trim()}\n`;
writeFileSync(file, `${base.trimEnd()}\n\n${added}`);
