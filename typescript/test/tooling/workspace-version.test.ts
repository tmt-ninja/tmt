import { fileURLToPath } from 'node:url';
import { expect, it } from 'vite-plus/test';
import { componentMap } from '../../scripts/ci-scope.mjs';
import { captureVersionState } from '../../scripts/release-version-injection.mjs';
import { cliVersion } from '../support/workspace-version.js';

it('uses the CLI version that release preparation reads before injection', () => {
  const snapshot = captureVersionState({
    root: fileURLToPath(new URL('../../../', import.meta.url)),
    files: ['go/VERSION'],
    metadata: null,
    product: 'cli',
    cut: 'a'.repeat(40),
    map: componentMap(),
  });
  expect(snapshot.manifest).toBe('go/VERSION');
  expect(cliVersion()).toBe(snapshot.oldVersion);
  expect(snapshot.source).toBe(`${cliVersion()}\n`);
});
