import { readFileSync } from 'node:fs';
import { expect, it } from 'vite-plus/test';
import {
  buildBundle,
  USER_LIBRARY_BYTES,
  USER_LIBRARY_TOTAL_BYTES,
} from '../../../../../design/systems/compiler.mjs';
import { DS_SCRIPT_BYTES } from '../src/design-system.js';
import { frameDesignSystem } from '../src/design-frame.js';

// #8033: the frame bootstrap admits a design system's script up to the cap the parent builds to,
// which is the added libraries' total plus the system's own 512 KiB; renderer.html mirrors it.
it('mirrors the design-script cap in the frame bootstrap', () => {
  expect(DS_SCRIPT_BYTES).toBe(USER_LIBRARY_TOTAL_BYTES + 512 * 1024);
  const renderer = readFileSync(new URL('../public/renderer.html', import.meta.url), 'utf8');
  const cap = /size\(value\.script\) <= ([\d.]+) \* 1024 \* 1024/.exec(renderer);
  expect(Number(cap?.[1]) * 1024 * 1024).toBe(DS_SCRIPT_BYTES);
});

/** A runtime-5 release whose added libraries' scripts total exactly `total` bytes. */
async function releaseWith(total: number) {
  const script = (bytes: number) => {
    const shell = '(function(){return {a:""};})';
    return `(function(){return {a:"${'x'.repeat(bytes - shell.length)}"};})`;
  };
  // Each library within its own cap; a third one carries the byte over the total.
  const sizes =
    total <= 2 * USER_LIBRARY_BYTES
      ? [USER_LIBRARY_BYTES, total - USER_LIBRARY_BYTES]
      : [USER_LIBRARY_BYTES, USER_LIBRARY_BYTES - 100, total - 2 * USER_LIBRARY_BYTES + 100];
  const names = sizes.map((_, index) => `lib-${index}`);
  return buildBundle(
    'local',
    {
      schema: 1,
      kind: 'design-system',
      name: 'Local',
      version: '1.0.0',
      runtime: '5',
      prefix: 'local',
      tokens: { css: '' },
      components: [],
      releases: [],
    },
    [
      {
        schema: 1,
        kind: 'component',
        tag: 'wide',
        props: {},
        slots: ['default'],
        libraries: names,
        css: '',
        source: 'export default () => () => null;',
      },
    ],
    async () => '0'.repeat(64),
    sizes.map((bytes, index) => ({
      name: names[index]!,
      package: `wide-${index}`,
      version: '1.0.0',
      sourceUrl: `https://esm.sh/wide-${index}@1.0.0?bundle&external=react,react-dom&target=es2022`,
      sha256: '0'.repeat(64),
      script: script(bytes),
    })),
  );
}

it('frames a release whose libraries are exactly the total and refuses one byte over', async () => {
  const exact = await releaseWith(USER_LIBRARY_TOTAL_BYTES);
  const frame = frameDesignSystem(exact);
  expect(new TextEncoder().encode(frame.script).byteLength).toBeLessThanOrEqual(DS_SCRIPT_BYTES);
  await expect(releaseWith(USER_LIBRARY_TOTAL_BYTES + 1)).rejects.toThrow(
    'exceed the bundle limit',
  );
});
