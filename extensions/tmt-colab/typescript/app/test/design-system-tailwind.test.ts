import { expect, it } from 'vite-plus/test';
import { tailwindThemeLayer } from '../src/design-system.js';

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
