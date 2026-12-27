// The design system a page frame carries (#5057) and a standalone export copies, built once so the two
// cannot differ: the CSS (the leaf's author CSS and the page host and base profiles, capped), the
// bounded Lucide icon nodes, and the `tmt-icon` element's script. The renderer inlines the CSS and the
// icons as constants (generate-renderer-style.mjs); the runtime build writes the CSS and the script as
// `assets/colab-page-ui.json` (`{style, script}`), which the export reads.
import { createRequire } from 'node:module';
import { readFile } from 'node:fs/promises';

// The injected page UI CSS cap, in bytes, the one figure the build and the runtime check share: the exact
// measured size, no headroom (GUI lead, #5794): 119,949 -> 125,075 bytes for the type ramp and the
// editorial layer. A change that grows it re-measures and asks again; #5809 cuts the injected static.css
// to what an author page can use and lowers this to its new exact figure.
// #5815 PR B over #5839: 125,199 -> 127,214 (+2,015), exact Linux measurement.
// https://github.com/tmt-ninja/tmt/actions/runs/41228247377/job/124616827384.
// #5821 palette B over #5840: its scope, ref tier, elevation scale, brand mark, and the text-action and
// accent-fill roles, 127,214 -> 144,011 (exact), temporary until B becomes the default and deletes the current
// blocks once the palette is chosen (#5963).
// #5866: baseline 144,011 + 11-byte theme/base layer order = 144,022, exact, no headroom.
// Measured with Node v26.12.1: node extensions/tmt-colab/scripts/generate-renderer-style.mjs --write
// #5981: stage @container copies generated from shell.css and list.css @media blocks, plus the compact
// title hide: 144,011 -> 145,773 (+1,762), exact, no headroom (GUI lead approval on #5981).
// Stripping remains #5809.
// #5963: global palette B removes the superseded palette: 145,773 -> 133,338 (-12,435), exact.
// Measured by buildPageUi() with Node v26.12.0; no headroom.
// Phone drawer scrim: the shell's `.tmt-ui-shell[data-drawer='open']::before` rule and its stage
// @container copy (#5981): 133,338 -> 133,660 (+322), exact, no headroom (GUI lead approval).
// Rail row reveal: the four `.tmt-ui-rail-menu-row` selectors that keep a tap-focused row link at
// rest (`:focus-within:not(:has(> a:focus:not(:focus-visible)))`): 133,660 -> 133,820 (+160), exact,
// no headroom (GUI lead approval). A page frame draws neither the shell drawer nor the rail, so
// #5809's stripping of app chrome recovers these bytes.
// Field help size: the description and error take the label's size in body weight (#6703):
// 133,820 -> 133,999 (+179), exact, no headroom (GUI lead approval on #6703).
// Top-bar control size: the shell's Search and common controls carry their own square, so a
// module's value never resizes them (#6750): 133,999 -> 134,059 (+60), exact, no headroom (GUI lead
// approval on #6750).
// Side menu collapse (#6833): the rail's collapse button, its collapsed and peek states and the bar's
// Go to menu: 134,059 -> 134,956 (+897), exact, no headroom (GUI lead approval on #6833). A page
// frame draws no rail, so #5809's stripping recovers these bytes too.
// Measured by buildPageUi() with Node v26.12.1.
// Chart and meter blocks (#6746): the unstacked area fill, line points and their legend shapes, bar
// values and the chart block's meter rows: 134,956 -> 135,476 (+520), exact, no headroom (GUI lead
// approval on #6824).
// #7026: semantic radii and ink controls, 135,476 to 135,876 raw bytes.
// #7218: the nine text colour and highlight tokens in both themes, and the editorial rules that draw
// an exported page's `data-color` and `data-highlight` from them: 135,876 -> 139,011 (+3,135), exact,
// no headroom (GUI lead approval on #7218).
// #7235: a table heading wraps only between words, 139,011 -> 139,053 (+42), exact.
// #7243: the topic surface token in both themes, which an exported page's topic section draws from:
// 139,053 -> 139,145 (+92), exact, no headroom (GUI lead approval on #7243).
// #7522: the rail's deeper branches, a branch's filter field, and a parent row's actions and reveal
// on its own line: 139,145 -> 139,649 (+504), exact, no headroom (GUI lead approval on #7522). A
// page frame draws no rail, so #5809 recovers these too.
// #7532: visible rail commands beside counts on coarse pointers, 139,649 -> 139,729 (+80).
// GUI lead approved the exact measurement with no headroom.
export const PAGE_UI_LIMIT = 139_729;

export async function buildPageUi() {
  // The author-facing part of the leaf is injected in the `tmt-ui` layer with the page host profile. The layer order is declared first, so the frame's own
  // rules win over the starter's, which win over the classes; an author's unlayered CSS beats all three.
  const compactCss = (css) =>
    css
      .replace(/\/\*[\s\S]*?\*\//g, '')
      .replace(/\s+/g, ' ')
      .replace(/ ?([{};,]) ?/g, '$1')
      .trim();
  const sharedCss = await readFile(
    new URL('../../../design/browser-ui/generated/static.css', import.meta.url),
    'utf8',
  );
  const shellStart = '/* App shell rules */';
  const shellEnd = '/* App shell end */';
  const start = sharedCss.indexOf(shellStart);
  const end = sharedCss.indexOf(shellEnd);
  if (
    start < 0 ||
    end <= start ||
    sharedCss.lastIndexOf(shellStart) !== start ||
    sharedCss.lastIndexOf(shellEnd) !== end
  )
    throw new Error('static.css must delimit exactly one app shell fragment');
  const staticCss = sharedCss.slice(0, start) + sharedCss.slice(end + shellEnd.length);
  // The editorial layer (#5794) sets an author page's own text: its `.tmt-ui-prose` container is the
  // painted page's body, in the starter's layer, so the classes and an author's CSS both win over it.
  const scopeMarker = '/* DS scope rules */';
  const scopeIndex = staticCss.indexOf(scopeMarker);
  if (scopeIndex < 0 || staticCss.indexOf(scopeMarker, scopeIndex + 1) >= 0)
    throw new Error('static.css must contain exactly one DS scope marker');
  const scopeEndMarker = '/* DS scope end */';
  const scopeEnd = staticCss.indexOf(scopeEndMarker, scopeIndex + scopeMarker.length);
  if (scopeEnd < 0 || staticCss.indexOf(scopeEndMarker, scopeEnd + 1) >= 0)
    throw new Error('static.css must contain exactly one DS scope end marker');
  const scopeCss = staticCss.slice(scopeIndex + scopeMarker.length, scopeEnd);
  const partCss = staticCss.slice(0, scopeIndex) + staticCss.slice(scopeEnd + scopeEndMarker.length);
  const editorialCss = (
    await readFile(
      new URL('../../../design/browser-ui/generated/editorial.css', import.meta.url),
      'utf8',
    )
  ).replaceAll(':where(.tmt-ui-prose)', ':where([data-colab-design] body)');
  const hostCss = await readFile(
    new URL('../typescript/app/src/page-host.css', import.meta.url),
    'utf8',
  );
  const baseCss = await readFile(
    new URL('../typescript/app/src/page-base.css', import.meta.url),
    'utf8',
  );
  // The tokens follow the viewer's `data-theme`; they also follow `data-colab-scheme`, the scheme the page
  // itself paints, which the frame measures from the page's canvas colour. A page that paints its own light
  // body under a dark viewer then gets light-theme components on it. Each theme block names both selectors,
  // and the second has the higher specificity, so the painted scheme wins over the viewer's.
  // A block is one at the start of a line: palette B's scoped blocks (#5821) end in the same selector.
  const schemed = ['light', 'dark'].reduce((css, name) => {
    const block = `\n[data-theme='${name}'] {`;
    if (css.split(block).length !== 2)
      throw new Error(`static.css must hold exactly one ${block.trim()} token block`);
    return css.replace(block, `\n[data-theme='${name}'],\n:root[data-colab-scheme='${name}'] {`);
  }, partCss);
  // Quoted strings must survive the compaction untouched.
  const quoted = (css) => css.match(/"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'/g) ?? [];
  if (quoted(compactCss(schemed)).join('\n') !== quoted(schemed).join('\n'))
    throw new Error('Compacting static.css would change a quoted string');
  const pageUiStyle = `@layer colab-frame,tmt-starter,theme,base,tmt-ui,tmt-ds-scope;${compactCss(baseCss)}@layer tmt-starter{${compactCss(editorialCss)}}@layer tmt-ui{${compactCss(schemed)}${compactCss(hostCss)}}@layer tmt-ds-scope{${compactCss(scopeCss)}}`
    // Double quotes keep the formatter from rewriting the single-quoted literal that holds it.
    .replaceAll("'", '"');
  if (Buffer.byteLength(pageUiStyle) > PAGE_UI_LIMIT)
    throw new Error(
      `The injected page UI CSS is ${Buffer.byteLength(pageUiStyle)} bytes, over its ${PAGE_UI_LIMIT} byte cap`,
    );
  // `<tmt-icon name="check">` (#5057): the frame expands the element to inline SVG from the Lucide icons
  // the page runtime already lists (src/runtime/icons.ts is the one list), so a page names an icon in
  // kebab-case and ships no icon code. Only the drawn nodes are kept; the frame adds the Colab defaults.
  const app = createRequire(new URL('../typescript/app/package.json', import.meta.url));
  const lucide = app('lucide-react');
  const { createElement } = app('react');
  const { renderToStaticMarkup } = app('react-dom/server');
  const listed = [
    ...(
      await readFile(new URL('../typescript/app/src/runtime/icons.ts', import.meta.url), 'utf8')
    ).matchAll(/^ {2}([A-Za-z0-9]+): lucide\.\1,$/gm),
  ].map((match) => match[1]);
  if (listed.length < 50) throw new Error('Could not read the runtime icon list');
  const kebab = (name) =>
    name
      .replace(/([a-z0-9])([A-Z])/g, '$1-$2')
      .replace(/([A-Za-z])(\d)/g, '$1-$2')
      .toLowerCase();
  const iconNodes = {};
  for (const name of listed.toSorted()) {
    const markup = renderToStaticMarkup(createElement(lucide[name]));
    const inner = markup.match(/^<svg[^>]*>([\s\S]*)<\/svg>$/)?.[1];
    if (!inner || !new RegExp(`class="[^"]*\\blucide-${kebab(name)}\\b`).test(markup))
      throw new Error(`Lucide icon ${name} is not drawn as lucide-${kebab(name)}`);
    iconNodes[kebab(name)] = inner.replaceAll('></path>', '/>').replaceAll('></circle>', '/>').replaceAll('></rect>', '/>').replaceAll('></line>', '/>').replaceAll('></polyline>', '/>').replaceAll('></ellipse>', '/>').replaceAll('></polygon>', '/>');
  }
  const pageIcons = JSON.stringify(iconNodes);

  // The `tmt-icon` element and the paint measurement are regions of renderer.html between marker comments,
  // so the frame and the export run the same code. In the export they are one head script of their own.
  const renderer = await readFile(
    new URL('../typescript/app/public/renderer.html', import.meta.url),
    'utf8',
  );
  // The code of a region of renderer.html between two markers, dedented, so the frame and the export
  // run the same text.
  const region = (name) => {
    const from = renderer.indexOf(`// BEGIN ${name}`);
    const to = renderer.indexOf(`// END ${name}`);
    if (from < 0 || to <= from) throw new Error(`Missing renderer ${name.toLowerCase()} markers`);
    return renderer
      .slice(renderer.indexOf('\n', from) + 1, to)
      .split('\n')
      .map((line) => line.replace(/^ {10}/, ''))
      .join('\n')
      .trim();
  };
  // The export measures the painted scheme the way the frame does (data-colab-scheme, #5057): once the
  // body exists, and again when the page's own paint or the theme changes.
  const driver = `const swatch = document.createElement('canvas').getContext('2d', { willReadFrequently: true });
let timer;
const measure = () => {
  timer = undefined;
  if (document.body && swatch) document.documentElement.dataset.colabScheme = paintedScheme(swatch);
};
const schedule = () => {
  if (timer === undefined) timer = setTimeout(measure, 0);
};
document.addEventListener('DOMContentLoaded', () => {
  measure();
  const observer = new MutationObserver(schedule);
  for (const node of [document.documentElement, document.body])
    observer.observe(node, { attributes: true, attributeFilter: ['class', 'style', 'data-theme'] });
  matchMedia('(prefers-color-scheme: dark)').addEventListener('change', schedule);
});
window.addEventListener('load', measure);`;
  const pageUiScript = `(()=>{const iconNodes=${pageIcons};\n${region('PAGE ICON ELEMENT')}\n${region('PAGE SCHEME')}\n${driver}\n})();\n`;
  for (const [name, text, end] of [
    ['style', pageUiStyle, '</style'],
    ['script', pageUiScript, '</script'],
  ])
    if (text.includes('<!--') || text.toLowerCase().includes(end))
      throw new Error(`The page UI ${name} could end its own element or open a comment`);
  // A page that pins a design system loads the runtime for its components, and the runtime's reset
  // sits above the starter's layer (#5917). Unless the page asked for the runtime itself, the frame
  // adds this copy of the editorial layer for its body inside the design system's own layer.
  const dsProseStyle = `@layer tmt-ui{${compactCss(
    editorialCss.replaceAll(':where([data-colab-design] body)', ':where(body)'),
  )}}`.replaceAll("'", '"');
  return { staticCss, editorialCss, pageUiStyle, iconNodes, pageIcons, pageUiScript, dsProseStyle };
}
