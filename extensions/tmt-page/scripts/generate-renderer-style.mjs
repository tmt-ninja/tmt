import { readFile, writeFile } from 'node:fs/promises';
import { buildPageUi } from './page-ui.mjs';
import { buildMockupRendererHtml, buildRendererBind } from './renderer-bind.mjs';

const tokens = JSON.parse(
  await readFile(new URL('../../../design/tokens/tokens.json', import.meta.url), 'utf8'),
);
const file = new URL('../typescript/app/public/renderer.html', import.meta.url);
const mockupFile = new URL('../typescript/app/public/mockup-renderer.html', import.meta.url);
const mode = process.argv[2];
if (process.argv.length !== 3 || !['--write', '--check'].includes(mode))
  throw new Error('Use --write or --check');

// The opaque renderer cannot fetch styles. Project its paint roles, the shared circle and the page
// frame at build time.
const roles = [
  ['surface', 'annotation-highlight'],
  ['surface', 'annotation-highlight-hover'],
  ['surface', 'annotation-highlight-selected'],
  ['color', 'annotation-rule'],
  ['color', 'annotation-rule-selected'],
  ['surface', 'annotation-action'],
  ['color', 'annotation-on-action'],
  ['surface', 'sheet'],
  ['color', 'text'],
  ['surface', 'rule'],
];
const variables = (theme) =>
  roles
    .map(
      ([group, name]) =>
        `--tmt-ui-${group}-${name}:${tokens.browser[group][name][theme].toLowerCase()};`,
    )
    .join('');
// A template rule tag (#6333) takes the scheme the page paints, which the frame sets on the tag
// (`data-scheme`), under its own names so a design system's working roles never recolour it.
const ruleVariables = (theme) =>
  `--colab-rule-surface:${tokens.browser.surface['working-soft'][theme].toLowerCase()};--colab-rule-ink:${tokens.browser.color.working[theme].toLowerCase()};`;
const numberStyle = await readFile(
  new URL('../typescript/app/src/annotation-number.css', import.meta.url),
  'utf8',
);
const referenceStyle = await readFile(new URL('../typescript/app/src/components/comment-reference-chip.css', import.meta.url), 'utf8');
// Fallback annotation roles follow the painted scheme. They sit below page design-system tokens,
// so a pinned system can supply its own roles while ordinary pages retain these defaults.
const css = `@layer colab-frame{:root{${variables('light')}}:root[data-theme="dark"]{${variables('dark')}}:root[data-colab-scheme="light"]{${variables('light')}}:root[data-colab-scheme="dark"]{${variables('dark')}}[data-colab-rule]{${ruleVariables('light')}}[data-colab-rule][data-scheme="dark"]{${ruleVariables('dark')}}}${numberStyle.replace(/\/\*[\s\S]*?\*\//g, '').replace(/\s+/g, ' ').trim()}${referenceStyle.replace(/\/\*[\s\S]*?\*\//g, '').replace(/\s+/g, ' ').trim()}`;
const referenceComponent = await readFile(new URL('../typescript/app/src/components/comment-reference-chip.js', import.meta.url), 'utf8');
const frameStyle = (
  await readFile(new URL('../typescript/app/src/page-frame.css', import.meta.url), 'utf8')
)
  .replace(/\/\*[\s\S]*?\*\//g, '')
  .replace(/\s+/g, ' ')
  // Double quotes keep the formatter from rewriting the single-quoted literal that holds it.
  .replaceAll("'", '"')
  .trim();
// The design system the frame injects into every page (#5057) and the icons it draws; page-ui.mjs builds
// both, and the standalone export carries the same bytes.
const { staticCss, editorialCss, pageUiStyle, iconNodes, pageIcons, dsProseStyle } = await buildPageUi();
// `page check` reads the same two lists the frame draws from: a `tmt-ui-*` class it does not know and an
// icon name it does not know are findings, not silent no-ops.
const classes = [...new Set([...(staticCss + editorialCss).matchAll(/\.(tmt-ui-[A-Za-z0-9_-]+)/g)].map((m) => m[1]))].sort();
const names = new URL('./page-ui-names.json', import.meta.url);
const namesText = `${JSON.stringify({ classes, icons: Object.keys(iconNodes).sort() }, null, 1)}\n`;
const source = await readFile(file, 'utf8');
// Each generated constant sits between a pair of marker comments in renderer.html.
const generate = (text, name, constant, value) => {
  const start = `          // BEGIN GENERATED ${name}`;
  const end = `          // END GENERATED ${name}`;
  const from = text.indexOf(start);
  const to = text.indexOf(end);
  if (from < 0 || to <= from) throw new Error(`Missing renderer ${name.toLowerCase()} markers`);
  const literal = `'${value.replaceAll('\\', '\\\\').replaceAll("'", "\\'")}'`;
  return `${text.slice(0, from)}${start}\n          const ${constant} =\n            ${literal};\n${text.slice(to)}`;
};
const expected = generate(
  generate(generate(source, 'ANNOTATION TOKENS', 'annotationTokens', css), 'PAGE FRAME', 'pageFrame', frameStyle),
  'PAGE UI',
  'pageUi',
  pageUiStyle,
);
const withIcons = generate(expected, 'PAGE ICONS', 'pageIcons', pageIcons);
const startComponent = '          // BEGIN GENERATED THREAD REFERENCE COMPONENT';
const endComponent = '          // END GENERATED THREAD REFERENCE COMPONENT';
const componentStart = withIcons.indexOf(startComponent);
const componentEnd = withIcons.indexOf(endComponent);
if (componentStart < 0 || componentEnd <= componentStart) throw new Error('Missing thread reference component markers');
const withComponent = `${withIcons.slice(0, componentStart)}${startComponent}\n${referenceComponent.trim().split('\n').map((line) => `          ${line}`).join('\n')}\n${withIcons.slice(componentEnd)}`;
const startBind = '        // BEGIN GENERATED RENDERER BIND';
const endBind = '        // END GENERATED RENDERER BIND';
const bindStart = withComponent.indexOf(startBind);
const bindEnd = withComponent.indexOf(endBind);
if (bindStart < 0 || bindEnd <= bindStart) throw new Error('Missing renderer bind markers');
const complete = `${withComponent.slice(0, bindStart)}${startBind}\n${buildRendererBind(dsProseStyle)}\n${withComponent.slice(bindEnd)}`;

const starterAt = pageUiStyle.indexOf('@layer tmt-starter{');
if (starterAt <= 0) throw new Error('Missing @layer tmt-starter{ in pageUiStyle');
const colabFramePrefix = pageUiStyle.slice(0, starterAt);
// The slim shell takes everything it shares with a page frame from renderer.html's FRAME regions,
// marker lines included, so a change there reaches both shells or fails --check (#8064).
const frameRegion = (name) => {
  const begin = complete.indexOf(`// BEGIN FRAME ${name}\n`);
  const end = complete.indexOf(`// END FRAME ${name}\n`, begin);
  if (begin < 0 || end < 0) throw new Error(`Missing FRAME ${name} markers`);
  const lineStart = complete.lastIndexOf('\n', begin) + 1;
  return complete.slice(lineStart, complete.indexOf('\n', end));
};
const completeMockup = buildMockupRendererHtml({
  regions: {
    helpers: frameRegion('HELPERS'),
    setup: frameRegion('SETUP'),
    core: frameRegion('CORE'),
    links: frameRegion('LINKS'),
    messages: frameRegion('MESSAGES'),
  },
  colabFramePrefix,
  frameStyle,
  dsProseStyle,
});

if (mode === '--write') {
  await writeFile(file, complete);
  await writeFile(mockupFile, completeMockup);
  await writeFile(names, namesText);
} else if (
  source !== complete ||
  (await readFile(mockupFile, 'utf8').catch(() => '')) !== completeMockup ||
  (await readFile(names, 'utf8').catch(() => '')) !== namesText
)
  throw new Error('Renderer generated styles or shells are stale');
