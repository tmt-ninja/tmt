import { readFileSync } from 'node:fs';
import { expect, test } from 'vite-plus/test';
import * as settings from '../src/colab-settings-source.js';

test('reference defaults agree with the cited native definitions', () => {
  const source = readFileSync(
    new URL('../../../../../go/internal/colabcmd/settings.go', import.meta.url),
    'utf8',
  );
  const defaults = source.match(/out := object\{([^\n]+)\}/)?.[1];
  expect(defaults).toContain('"source": "default"');
  expect(defaults).toContain('"open": true');
  expect(defaults).toContain('"pageExpiryDays": expiryDays(fields)');
  const expiryReader = source.match(
    /^func expiryDays\(fields object\) \*uint64 \{([\s\S]*?)^\}/m,
  )?.[1];
  const expiry = Number(expiryReader?.match(/days := uint64\((\d+)\)/)?.[1]);
  expect(Number.isSafeInteger(expiry)).toBe(true);
  expect(settings).toHaveProperty('colabSettingsReferenceDefaults', {
    open: true,
    pageExpiryDays: expiry,
    sample: true,
  });
});
