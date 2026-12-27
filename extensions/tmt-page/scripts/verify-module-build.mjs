// Checks that the built Colab module carries the app build it shipped beside (#4282): the update
// row compares that stamp with the build the server serves, so a module built before a different
// app build (a reordered or partial build) would show a permanent update row a reload cannot clear.
// Usage: node verify-module-build.mjs <app dist directory>
import { createHash } from 'node:crypto';
import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const ENTRY = /\/assets\/index-[A-Za-z0-9_-]{8}\.js/g;

/** The stamp the module in `directory` carries; throws when it is missing, ambiguous or not the
 * entry the directory's `index.html` loads. */
export function verifyModuleBuild(directory) {
  // The native app inventory admits only the HTML entries and the notices at the root; a chunk a
  // lazy import split out must sit under assets/ (#5866: a root chunk refused the whole app).
  const root = readdirSync(directory, { withFileTypes: true })
    .filter((entry) => entry.isFile() && !/\.(html|txt)$/.test(entry.name))
    .map((entry) => entry.name);
  if (root.length) throw new Error(`Only HTML and notices sit at the build root: ${root.join(', ')}`);
  const module = readFileSync(join(directory, 'assets/colab-module.js'), 'utf8');
  const stamps = [...new Set(module.match(ENTRY) ?? [])];
  if (stamps.length !== 1)
    throw new Error(`colab-module.js must carry exactly one app build, found ${stamps.length}.`);
  const [stamp] = stamps;
  if (!existsSync(join(directory, stamp)))
    throw new Error(`colab-module.js carries ${stamp}, which this build does not contain.`);
  const file = stamp.slice(1).replaceAll(/[.*+?^${}()|[\]\\]/g, '\\$&');
  const loaded = new RegExp(`<script\\b[^>]*\\btype="module"[^>]*\\bsrc="[^"]*${file}"`);
  if (!loaded.test(readFileSync(join(directory, 'index.html'), 'utf8')))
    throw new Error(`colab-module.js carries ${stamp}, but index.html loads another entry.`);
  return stamp;
}

// The whiteboard's fonts travel as bytes inside its script (#9466), so no package names their license.
const FONTS = {
  'e4423b318e11432aff2e6e865e300b7ca270f92321a3f56632268fede01c1b48': 'Excalifont',
  '6d1626aac658786e37e78e0adce3ffffddbd75abc923d72e45a7168bd80053da': 'Nunito',
};
// The component's compiled HarfBuzz and woff2, by name and by the first bytes of each. They would need
// notices of their own.
const FONT_TOOLS = /hb_(?:subset|blob)|AGFzbQEAAAAB(?:mwMr|\+gIu)/;

/** The fonts inside the scripts of `directory`, each with its license in the notices. */
export function verifyBoardBuild(directory) {
  const notices = readFileSync(join(directory, 'THIRD-PARTY-NOTICES.txt'), 'utf8');
  const fonts = new Set();
  for (const file of readdirSync(join(directory, 'assets'))) {
    if (/\.(?:woff2?|ttf|otf)$/.test(file)) throw new Error(`A font without a known license: ${file}`);
    if (!/\.(?:js|css)$/.test(file)) continue;
    const text = readFileSync(join(directory, 'assets', file), 'utf8');
    if (FONT_TOOLS.test(text)) throw new Error(`${file} carries HarfBuzz or woff2 without a notice.`);
    for (const [, bytes] of text.matchAll(/data:(?:font|application)\/[\w.+-]*(?:woff2?|ttf|otf|truetype|opentype)[\w.+-]*;base64,([A-Za-z0-9+/=]+)/g)) {
      const hash = createHash('sha256').update(Buffer.from(bytes, 'base64')).digest('hex');
      const font = FONTS[hash];
      if (!font) throw new Error(`${file} carries a font without a known license: ${hash}`);
      const notice = notices.split(`\n## ${font} font (OFL-1.1)\n`)[1]?.split('\n## ')[0] ?? '';
      if (!/^\s*Copyright /.test(notice) || !notice.includes('SIL OPEN FONT LICENSE Version 1.1'))
        throw new Error(`The notices miss the license of ${font}.`);
      fonts.add(font);
    }
  }
  return [...fonts].toSorted();
}

if (process.argv[1] === fileURLToPath(import.meta.url)) {
  const [directory] = process.argv.slice(2);
  if (!directory) throw new Error('usage: verify-module-build.mjs <dist directory>');
  console.log(`colab module build ok: ${verifyModuleBuild(directory)}`);
  const fonts = verifyBoardBuild(directory);
  if (fonts.length !== Object.keys(FONTS).length)
    throw new Error(`The whiteboard has other fonts now: ${fonts.join(', ') || 'none'}`);
  console.log(`whiteboard fonts ok: ${fonts.join(', ')}`);
}
