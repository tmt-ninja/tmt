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
  const expiry = Number(defaults?.match(/"pageExpiryDays": (\d+)/)?.[1]);
  expect(Number.isSafeInteger(expiry)).toBe(true);
  expect(settings).toHaveProperty('colabSettingsReferenceDefaults', {
    open: true,
    pageExpiryDays: expiry,
    sample: true,
  });
});
