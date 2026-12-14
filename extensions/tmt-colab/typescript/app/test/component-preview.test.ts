import { mkdtempSync, mkdirSync, writeFileSync, rmSync, renameSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { expect, it } from 'vite-plus/test';
import { previewDigest, previewDirectory } from '../component-preview.js';

it('keeps the local build default and refuses an empty override', () => {
  expect(previewDirectory(undefined)).toBe('node_modules/.colab-preview');
  expect(() => previewDirectory(' ')).toThrow(/COLAB_APP_E2E_DIST/);
});

it('admits only the same complete e2e build after transfer', ({ onTestFinished }) => {
  const root = mkdtempSync(join(tmpdir(), 'colab preview '));
  onTestFinished(() => rmSync(root, { recursive: true, force: true }));
  const dist = join(root, 'output');
  mkdirSync(join(dist, 'src'), { recursive: true });
  const manifest = join(dist, 'colab-e2e.sha256');
  const entry = join(dist, 'src/main.tsx.js');
  const lazy = join(dist, 'lazy.js');
  writeFileSync(join(dist, 'index.html'), 'index');
  expect(() => previewDirectory(dist)).toThrow(/colab-e2e.sha256/);
  writeFileSync(manifest, 'invalid');
  expect(() => previewDirectory(dist)).toThrow(/Incomplete/);
  writeFileSync(entry, 'entry');
  writeFileSync(lazy, 'lazy');
  writeFileSync(manifest, previewDigest(dist, 'different-revision'));
  expect(() => previewDirectory(dist)).toThrow(/revision mismatch/);
  writeFileSync(manifest, previewDigest(dist));
  const copy = join(root, 'downloaded');
  renameSync(dist, copy);
  expect(previewDirectory(copy)).toBe(copy);
  const chunk = join(copy, 'lazy.js');
  writeFileSync(chunk, 'LAZY');
  expect(() => previewDirectory(copy)).toThrow(/contents/);
  rmSync(chunk);
  expect(() => previewDirectory(copy)).toThrow(/contents/);
});
