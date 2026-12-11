// Checks the built page runtime against its reviewed pin (#1693).
// Exact bytes and versions make a changed dependency or build output a reviewed diff.
// Usage: node verify-runtime.mjs <app dist directory> [--update]
//   --update  rewrites app/runtime-pin.json from the build, for a deliberate dependency change.
import { createHash } from 'node:crypto';
import { readdirSync, readFileSync, statSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { BUILTIN_LIBRARIES } from '../../../design/systems/compiler.mjs';

// A chunk's raw bytes: the bound the frame enforces on each script it is handed at bind (#6085).
const MAX_CHUNK_BYTES = 1024 * 1024;
const MAX_THEME_BYTES = 16 * 1024;
const app = new URL('../typescript/app/', import.meta.url).pathname;
const [directory, flag] = process.argv.slice(2);
if (!directory) throw new Error('usage: verify-runtime.mjs <dist directory> [--update]');

const read = (path) => readFileSync(path, 'utf8');
const manifest = JSON.parse(read(join(app, 'package.json')));
const installed = (name) =>
  JSON.parse(read(join(app, 'node_modules', name, 'package.json'))).version;
const packages = Object.fromEntries(
  ['react', 'react-dom', 'htm', '@tailwindcss/browser', 'lucide-react', 'dayjs'].map((name) => [
    name,
    installed(name),
  ]),
);
for (const { version } of Object.values(BUILTIN_LIBRARIES)) {
  const [name, expected] = version.split('@');
  const actual = name === 'radix-ui'
    ? JSON.parse(read(join(app, 'node_modules/@tmt/browser-ui/node_modules/radix-ui/package.json'))).version
    : packages[name];
  if (actual !== expected) throw new Error(`Built-in library ${name}: expected ${expected}, installed ${actual}`);
}
const { builtChunks, wasmChunk, chunkVector, gzipLength } = await import('./runtime-chunks.mjs');
const assets = readdirSync(join(directory, 'assets'));
const themeBytes = readFileSync(join(directory, 'assets/colab-runtime.css'));
const hash = (content) => createHash('sha256').update(content).digest('hex');
// One file per built chunk, in vector order: the parent loads a page's chunks in this order.
const chunks = builtChunks.map(({ name }) => {
  const found = assets.filter((file) =>
    new RegExp(`^colab-runtime-${name}-[0-9a-f]{16}\\.js$`).test(file),
  );
  if (found.length !== 1) throw new Error(`expected one ${name} chunk, found ${found.length}`);
  const bytes = readFileSync(join(directory, 'assets', found[0]));
  return {
    name,
    path: `assets/${found[0]}`,
    sha256: hash(bytes),
    length: bytes.length,
    gzip: gzipLength(bytes),
    bytes,
  };
});
const wasmFiles = assets.filter((file) => /^colab-runtime-terminal-[0-9a-f]{16}\.wasm$/.test(file));
if (wasmFiles.length !== 1)
  throw new Error(`expected one terminal renderer, found ${wasmFiles.length}`);
const wasmBytes = readFileSync(join(directory, 'assets', wasmFiles[0]));
const glueBytes = readFileSync(join(app, 'terminal-frame-assets/tmt_tui_wasm.js'));
chunks.push({
  name: wasmChunk.name,
  kind: 'wasm',
  path: `assets/${wasmFiles[0]}`,
  sha256: hash(wasmBytes),
  length: wasmBytes.length,
  gzip: gzipLength(wasmBytes),
  glue: { sha256: hash(glueBytes), length: glueBytes.length, gzip: gzipLength(glueBytes) },
  bytes: wasmBytes,
});
// The standalone copy's binder (#6157), which carries the hashes of these chunks.
const binderBytes = readFileSync(join(directory, 'assets/colab-standalone-binder.js'));
for (const bytes of [
  readFileSync(join(directory, 'renderer.html')),
  binderBytes,
  ...chunks.filter((chunk) => chunk.kind !== 'wasm').map(({ bytes }) => bytes),
]) {
  if (/es-module-lexer|Acorn\.Parser|The package must end with one local export list/.test(bytes.toString()))
    throw new Error('Design intake parser escaped into the renderer, runtime or standalone binder');
}
const built = {
  version: 2,
  packages,
  chunks: chunks.map(({ bytes: _bytes, ...chunk }) => chunk),
  theme: { path: 'assets/colab-runtime.css', sha256: hash(themeBytes), length: themeBytes.length },
  binder: {
    path: 'assets/colab-standalone-binder.js',
    sha256: hash(binderBytes),
    length: binderBytes.length,
  },
};

const pinPath = join(app, 'runtime-pin.json');
if (flag === '--update') {
  writeFileSync(pinPath, `${JSON.stringify(built, null, 2)}\n`);
  console.log('runtime-pin.json updated');
  process.exit(0);
}

const failures = [];
const expect = (ok, message) => ok || failures.push(message);
const pin = JSON.parse(read(pinPath));
for (const [name, version] of Object.entries(packages)) {
  const declared = manifest.dependencies[name];
  expect(declared === version, `${name}: package.json says ${declared}, installed ${version}`);
  expect(
    pin.packages[name] === version,
    `${name}: pin says ${pin.packages[name]}, installed ${version}`,
  );
}
expect(
  JSON.stringify(pin.chunks) === JSON.stringify(built.chunks),
  'runtime chunks differ from runtime-pin.json',
);
expect(
  JSON.stringify(pin.theme) === JSON.stringify(built.theme),
  'runtime theme differs from runtime-pin.json',
);
expect(
  JSON.stringify(pin.binder) === JSON.stringify(built.binder),
  'standalone binder differs from runtime-pin.json',
);
for (const chunk of chunks.filter((entry) => entry.kind !== 'wasm'))
  expect(
    binderBytes.includes(chunk.sha256),
    `the standalone binder does not carry the ${chunk.name} chunk's hash`,
  );
const stray = assets.filter(
  (file) =>
    /^(colab-runtime[-.].*\.js|entry-.*\.js)$/.test(file) &&
    !chunks.some((chunk) => chunk.path === `assets/${file}`),
);
expect(stray.length === 0, `unpinned runtime scripts: ${stray.join(', ')}`);
// The budget is gzip -9 of every chunk together; each chunk also has its own vector cap.
const total = chunks.reduce((sum, chunk) => sum + chunk.gzip, 0);
expect(
  total <= chunkVector.gzipBudget,
  `runtime is ${total} gzip bytes, over ${chunkVector.gzipBudget}`,
);
for (const chunk of chunks) {
  const cap = chunkVector.chunks.find((entry) => entry.name === chunk.name).gzipCap;
  expect(chunk.gzip <= cap, `${chunk.name} is ${chunk.gzip} gzip bytes, over its ${cap}`);
  expect(
    chunk.length <= MAX_CHUNK_BYTES,
    `${chunk.name} is ${chunk.length} bytes, over ${MAX_CHUNK_BYTES}`,
  );
  if (chunk.kind === 'wasm') {
    expect(chunk.length <= 614400, 'terminal wasm exceeds its 600 KiB cap');
    expect(
      chunk.length + glueBytes.length <= MAX_CHUNK_BYTES,
      'terminal wasm and glue exceed their raw cap',
    );
    expect(
      chunk.gzip + gzipLength(glueBytes) <= 524288,
      'terminal wasm and glue exceed their gzip cap',
    );
    continue;
  }
  const text = chunk.bytes.toString('utf8');
  // The frame injects each chunk as an inline script: it must not close its own tag, must not need
  // `process`, must not load a source map, and must not need eval (the frame has no unsafe-eval).
  expect(!text.toLowerCase().includes('</script'), `${chunk.name}: contains a script end tag`);
  expect(!text.includes('<' + '!--'), `${chunk.name}: contains an HTML comment opener`);
  expect(!text.includes('process.env'), `${chunk.name}: reads process.env`);
  expect(!text.includes('sourceMappingURL'), `${chunk.name}: references a source map`);
  expect(
    !/\beval\s*\(/.test(text) && !text.includes('new Function('),
    `${chunk.name}: uses eval or new Function`,
  );
}
// The theme goes into a `<style type="text/tailwindcss">` block: an `@import` there makes the
// browser build skip its own default import of Tailwind, and `</style` would end the block.
const theme = themeBytes.toString('utf8');
expect(
  themeBytes.length <= MAX_THEME_BYTES,
  `theme is ${themeBytes.length} bytes, over ${MAX_THEME_BYTES}`,
);
expect(!theme.includes('@import'), 'theme contains @import');
expect(!theme.toLowerCase().includes('</style'), 'theme contains a style end tag');
expect(!theme.includes('<' + '!--'), 'theme contains an HTML comment opener');
// The design system a standalone export carries (#5057) is first-party generated output, not a pinned
// dependency: it must be exactly what the renderer inlines and fit the same cap.
const { buildPageUi, PAGE_UI_LIMIT } = await import('./page-ui.mjs');
const { pageUiStyle, pageUiScript } = await buildPageUi();
const pageUi = read(join(directory, 'assets/colab-page-ui.json'));
expect(
  pageUi === JSON.stringify({ style: pageUiStyle, script: pageUiScript }),
  'colab-page-ui.json differs from the renderer design system and tmt-icon script',
);
expect(Buffer.byteLength(pageUiStyle) <= PAGE_UI_LIMIT, 'the page UI style is over its cap');
for (const [name, text, end] of [
  ['colab-page-ui.json style', pageUiStyle, '</style'],
  ['colab-page-ui.json script', pageUiScript, '</script'],
]) {
  expect(!text.toLowerCase().includes(end), `${name} contains an element end tag`);
  expect(!text.includes('<' + '!--'), `${name} contains an HTML comment opener`);
}
// The app's first paint: index.html and every script, module preload and stylesheet it names. A
// fixed budget, never written by --update (#6746): 2,574,566 bytes measured on 2026-11-27, plus a
// 12% margin. A large feature loads on demand rather than joining this set; the whole app has its
// own, larger bound (APP_BYTES in app_inventory.rs).
const EAGER_BYTES = 2.75 * 1024 * 1024;
const eager = [
  'index.html',
  ...new Set(
    [
      ...read(join(directory, 'index.html')).matchAll(
        /<(?:script|link)\b[^>]*\b(?:src|href)="\.\/([^"]+)"/g,
      ),
    ].map((match) => match[1]),
  ),
];
const eagerBytes = eager.reduce((sum, file) => sum + statSync(join(directory, file)).size, 0);
expect(
  eagerBytes <= EAGER_BYTES,
  `the app's first paint loads ${eagerBytes} bytes in ${eager.length} files, over its ${EAGER_BYTES}-byte budget`,
);
const notices = read(join(directory, 'THIRD-PARTY-NOTICES.txt'));
for (const name of Object.keys(packages))
  expect(
    notices.includes(`\n## ${name} - ${packages[name]} (`),
    `notices lack ${name} ${packages[name]}`,
  );

if (failures.length) {
  console.error(`Page runtime check failed:\n- ${failures.join('\n- ')}`);
  process.exit(1);
}
console.log(
  `page runtime ok: ${chunks.map((chunk) => `${chunk.name} ${chunk.length}/${chunk.gzip}`).join(', ')} (raw/gzip); total gzip ${total}; theme ${themeBytes.length} bytes; first paint ${eagerBytes} bytes in ${eager.length} files`,
);
