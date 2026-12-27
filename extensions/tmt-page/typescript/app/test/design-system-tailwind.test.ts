import { afterAll, beforeAll, expect, it } from 'vite-plus/test';
import {
  loadDesignSystem,
  tailwindThemeLayer,
  type DesignSystemBundle,
  type DesignSystemSource,
} from '../src/design-system.js';
import { pageMarkup } from '../src/page-markup.js';

function fakeDomParser(): typeof DOMParser {
  return class {
    parseFromString(html: string) {
      const elements: Array<{
        localName: string;
        attributes: Array<{ name: string; value: string }>;
        getAttribute(name: string): string | null;
      }> = [];
      for (const match of html.matchAll(/<([a-z][a-z0-9-]*)([^>]*)>/gi)) {
        const localName = match[1]!.toLowerCase();
        const attributes: Array<{ name: string; value: string }> = [];
        for (const attr of match[2]!.matchAll(/([a-z-]+)\s*=\s*"([^"]*)"/gi)) {
          attributes.push({ name: attr[1]!.toLowerCase(), value: attr[2]! });
        }
        elements.push({
          localName,
          attributes,
          getAttribute: (name) => attributes.find((a) => a.name === name)?.value ?? null,
        });
      }
      return {
        querySelector: (selector: string) => {
          const name = /^meta\[name="([^"]+)"\]$/.exec(selector)?.[1];
          if (!name) return null;
          return (
            elements.find((el) => el.localName === 'meta' && el.getAttribute('name') === name) ??
            null
          );
        },
        documentElement: {
          querySelectorAll: () => elements,
        },
      } as unknown as Document;
    }
  } as unknown as typeof DOMParser;
}

const previousDOMParser = globalThis.DOMParser;
beforeAll(() => {
  globalThis.DOMParser = fakeDomParser();
});
afterAll(() => {
  globalThis.DOMParser = previousDOMParser;
});

const tokens = `/* the system's tokens */
:root { --color-primary: #2255aa; --radius-card: 6px; --acme-gap: 4px; --breakpoint-xl: 90rem; }
[data-theme='dark'], :root[data-theme="dark"] { --color-primary: #88aaff; --shadow-soft: 0 1px 2px #0003; }
.card { --color-not-root: red; }
@media (min-width: 40rem) { :root { --color-media: blue; } }
html { --spacing: 0.3rem; --font-display: Georgia; }`;

it('aliases only Tailwind-namespaced tokens of top-level :root and [data-theme] rules (#7828)', () => {
  expect(tailwindThemeLayer(tokens)).toBe(
    '@theme inline reference {\n' +
      '  --color-primary: var(--color-primary);\n' +
      '  --radius-card: var(--radius-card);\n' +
      '  --shadow-soft: var(--shadow-soft);\n' +
      '  --spacing: var(--spacing);\n' +
      '  --font-display: var(--font-display);\n' +
      '}\n',
  );
});

it('gives a system that names its tokens otherwise no layer', () => {
  expect(tailwindThemeLayer(':root { --tmt-ui-sys-accent: #000; }')).toBe('');
  expect(tailwindThemeLayer('')).toBe('');
});

it('takes at most 256 names', () => {
  const many = `:root { ${Array.from({ length: 300 }, (_, i) => `--color-c${i}: #000;`).join(' ')} }`;
  expect(tailwindThemeLayer(many).match(/: var\(/g)).toHaveLength(256);
});

const sampleBundle: DesignSystemBundle = {
  schema: 1,
  system: 'acme',
  name: 'Acme',
  version: '1.0.0',
  runtime: '4',
  prefix: 'acme',
  tokensCss: ':root { --color-primary: #2255aa; }',
  hash: 'sha256-test',
  components: [
    {
      tag: 'acme-card',
      props: {},
      slots: ['default'],
      requires: ['badge'],
      css: '.acme-card { padding: 8px; }',
      code: 'return () => () => null;',
    },
    {
      tag: 'acme-badge',
      props: {},
      slots: ['default'],
      css: '.acme-badge { font-weight: 600; }',
      code: 'return () => () => null;',
    },
    {
      tag: 'acme-unused',
      props: {},
      slots: ['default'],
      css: '.acme-unused { color: red; }',
      code: 'return () => ({ className: "p-4" });',
    },
  ],
};

const sampleSource: DesignSystemSource = {
  release: async () => sampleBundle,
  draft: async () => sampleBundle,
  watch: () => () => {},
};

it('fast-paths script-free pages with zero DS tags to tokens-only CSS and zero runtime chunks (#8043)', async () => {
  const ds = await loadDesignSystem(
    pageMarkup('<meta name="tmt-ds" content="acme"><div class="hero">Plain HTML</div>'),
    sampleSource,
  );
  expect(ds?.script).toBe('');
  expect(ds?.style).toBe('@layer tmt-ui{:root { --color-primary: #2255aa; }}');
  expect(ds?.runtimeChunks).toEqual([]);
  expect(ds?.componentsUseUtilities).toBe(false);
  expect(ds?.tailwindTheme).toContain('--color-primary: var(--color-primary);');
});

it('tree-shakes DS components to the requires closure on script-free pages and keeps all on scripted pages (#8043)', async () => {
  const ds = await loadDesignSystem(
    pageMarkup('<meta name="tmt-ds" content="acme"><acme-card>Hello</acme-card>'),
    sampleSource,
  );
  expect(ds?.script).toContain('"acme-card"');
  expect(ds?.script).toContain('"acme-badge"');
  expect(ds?.script).not.toContain('"acme-unused"');
  expect(ds?.style).toContain('.acme-card');
  expect(ds?.style).toContain('.acme-badge');
  expect(ds?.style).not.toContain('.acme-unused');
  expect(ds?.componentsUseUtilities).toBe(false);
  expect(ds?.runtimeChunks).toEqual(['base', 'react']);

  const scripted = await loadDesignSystem(
    pageMarkup('<meta name="tmt-ds" content="acme"><div onclick="noop()">Hi</div>'),
    sampleSource,
  );
  expect(scripted?.script).toContain('"acme-card"');
  expect(scripted?.script).toContain('"acme-badge"');
  expect(scripted?.script).toContain('"acme-unused"');
  expect(scripted?.componentsUseUtilities).toBe(true);
  expect(scripted?.runtimeChunks).toEqual(['base', 'react']);
});
