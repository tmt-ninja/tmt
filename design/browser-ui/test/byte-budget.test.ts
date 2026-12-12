import { expect, it } from 'vite-plus/test';
import { readFileSync } from 'node:fs';
import { gzipSync } from 'node:zlib';

/** #5815 / #5840: GUI approved each PR's exact measured delta, without headroom.
 * Shared rail, attention dot and metric roles: 22,685 -> 23,006 bytes (+321), Linux CI:
 * https://github.com/tmt-ninja/tmt/actions/runs/41228247407/job/124619513775.
 * A second-merging overlap rebases and re-measures; later growth requires owner approval. */
/** #5821: palette B's scope, the ref tier, the Select, Skeleton, Empty, Card and Surface parts, the
 * elevation scale, component motion, the text-action and accent-fill roles, the floating dock and
 * the chip height, 23,006 -> 27,134. Switching to B as the default deletes the current palette's
 * blocks and lowers this; pending GUI approval with the Linux CI measurement on its PR. */
// #7026: semantic radii and ink controls, 27,134 to 27,241 gzip bytes.
// #7218: the nine text colour and highlight tokens in both themes, with #7226's shell rules on the
// combined head, 27,241 to 27,300 gzip bytes.
// #7235: a table heading wraps only between words, 27,300 to 27,306.
// #7242: the shared floating bar passes pointer input through and lets inner routes scroll
// underneath it. Long phone titles leave space beside the pill: 27,306 to 27,451, no headroom.
// #7258: structural pointer hit areas for all laid-out bar children, 27,451 to 27,464.
// #7243: the topic surface token in both themes, 27,464 to 27,482.
// #7113: the shell's head top and marked head row, 27,482 to 27,596.
// #7305: a hosted route's head top is the pill's row by default, and a view with no head row opts
// out, 27,596 to 27,604.
// #7415: the shell's notices row, moved from Colab, 27,604 to 27,608.
// #7522: the rail's deeper branches, a branch's filter field, and a parent row's actions and reveal
// on its own line, 27,608 to 27,671 (GUI lead approval on #7522).
// #7544: a page's head row matches the bar's top row, never its notices row, 27,671 to 27,672
// (GUI lead approval on #7544).
// #7532: visible rail commands beside counts on coarse pointers, 27,672 to 27,718 (+46).
// GUI lead approved the exact measurement with no headroom.
const approvedGzipBytes = 27_718;
/** #5794: the editorial layer is its own entry, loaded only by prose surfaces, so it has its own cap.
 * #5821: prose tables scroll under the compact width, 951 -> 999 bytes. Pending GUI approval with the
 * Linux CI measurement on its PR; no headroom. */
// #7218: an exported page's `data-color` and `data-highlight` drawn from their tokens, 999 to 1,190.
// #7235: a table heading wraps only between words, 1,190 to 1,196.
const approvedEditorialGzipBytes = 1_196;
/** Work home loads its own CSS. #6619's section state marks plus #6613's drag handle, Next line
 * and rank badge, shared with the #6624 display tags, and #6997's continuous progress bar (which
 * replaced #6619's and #6953's segments) measure at most 1,620 gzip bytes on macOS. */
// #7026: semantic radii, 1,620 to 1,623 gzip bytes.
const approvedWorkGzipBytes = 1_623;

const gzipped = (name: string) =>
  gzipSync(readFileSync(new URL(`../generated/${name}.css`, import.meta.url)), { level: 9 }).length;

it('keeps the shipped stylesheets within the approved gzip cap', () => {
  expect(gzipped('static') + gzipped('ui')).toBeLessThanOrEqual(approvedGzipBytes);
});

it('keeps the editorial layer within its approved gzip cap', () => {
  expect(gzipped('editorial')).toBeLessThanOrEqual(approvedEditorialGzipBytes);
});

/** #5821 A4: the rich input ships in its own entry. No other entry reaches Lexical or its stylesheet,
 * and the shared stylesheets carry none of its rules, so the shared caps above do not pay for it. */
it('keeps Lexical and the rich input out of every shared entry', () => {
  const manifest = JSON.parse(readFileSync(new URL('../package.json', import.meta.url), 'utf8'));
  const seen = new Set<string>();
  const reached: string[] = [];
  const visit = (url: URL) => {
    if (seen.has(url.href)) return;
    seen.add(url.href);
    const source = readFileSync(url, 'utf8');
    for (const [, specifier] of source.matchAll(/(?:from|import)\s*\(?\s*['"]([^'"]+)['"]/g)) {
      if (/^(@lexical\/|lexical$)/.test(specifier!) || specifier!.includes('rich-input'))
        reached.push(`${url.pathname.split('/browser-ui/')[1]} -> ${specifier}`);
      if (!specifier!.startsWith('.')) continue;
      const base = new URL(specifier!.replace(/\.js$/, ''), url);
      const file = ['.ts', '.tsx', '/index.ts']
        .map((ext) => new URL(`${base.href}${ext}`))
        .find((candidate) => {
          try {
            readFileSync(candidate);
            return true;
          } catch {
            return false;
          }
        });
      if (file) visit(file);
    }
  };
  // Its own entry, the gallery and the docs site (Colab's Design route loads it) reach it by design.
  const showcases = [
    './rich-input',
    './rich-input-control',
    './docs-embed',
    './docs-patterns',
    './docs-components',
  ];
  for (const [name, target] of Object.entries(manifest.exports) as [string, string][])
    if (/\.tsx?$/.test(target) && !showcases.includes(name) && !name.startsWith('./gallery'))
      visit(new URL(`../${target.slice(2)}`, import.meta.url));
  expect(reached).toEqual([]);
  for (const name of ['static', 'ui'])
    expect(
      readFileSync(new URL(`../generated/${name}.css`, import.meta.url), 'utf8'),
    ).not.toContain('tmt-rich-input');
});

it('keeps the Work home parts within their approved gzip cap', () => {
  expect(gzipped('work')).toBeLessThanOrEqual(approvedWorkGzipBytes);
});
