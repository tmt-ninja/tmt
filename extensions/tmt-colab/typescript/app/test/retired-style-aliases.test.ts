import { expect, it } from 'vite-plus/test';
import { readdirSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

// Colab's own colour and font aliases are retired (#7113): nothing defines them any more, so a
// rule that still names one draws the inherited value. Each stood for this `tmt-ui` token.
const replacements: Record<string, string> = {
  '--c-text': '--tmt-ui-color-text',
  '--c-muted': '--tmt-ui-color-secondary',
  '--c-accent': '--tmt-ui-color-link',
  '--c-accent-soft': '--tmt-ui-surface-selection',
  '--c-working': '--tmt-ui-color-working',
  '--c-waiting': '--tmt-ui-color-waiting',
  '--c-blocked': '--tmt-ui-color-blocked',
  '--c-paper': '--tmt-ui-surface-paper',
  '--c-sheet': '--tmt-ui-surface-sheet',
  '--c-rule': '--tmt-ui-surface-rule',
  '--f-body': '--tmt-ui-font-body',
  '--f-display': '--tmt-ui-font-display',
  '--f-mono': '--tmt-ui-font-mono',
};
const source = fileURLToPath(new URL('../src/', import.meta.url));

it('no app stylesheet names a retired --c-* or --f-* alias', () => {
  const stylesheets = readdirSync(source, { recursive: true, encoding: 'utf8' })
    .filter((file) => file.endsWith('.css'))
    .sort();
  const uses = stylesheets.flatMap((file) =>
    readFileSync(path.join(source, file), 'utf8')
      .split('\n')
      .flatMap((line, index) =>
        [...line.matchAll(/(?<![\w-])--[cf]-[a-z][\w-]*/g)].map(
          ([alias]) =>
            `src/${file}:${index + 1} ${alias}: use ${replacements[alias] ?? 'a tmt-ui token'}`,
        ),
      ),
  );
  expect(uses).toEqual([]);
});
