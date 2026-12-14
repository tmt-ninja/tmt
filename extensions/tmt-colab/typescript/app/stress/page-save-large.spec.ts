import { expect, test, type Locator } from '@playwright/test';
import { createHash } from 'node:crypto';
import { pairBrowser, startDoor } from '../acceptance/harness/browser.js';
import { patchArgs, createPage, freePort, openPage, run } from '../acceptance/harness/ask.js';
import { distinct, openSource, save } from '../acceptance/harness/page-source.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';

// This case moves megabytes through traced actions. The browser close writes the whole trace
// inside the world's closer bound, even when the case passes. Its trace keeps every action, log
// and network event, but no DOM snapshot per action (each would hold the whole source twice,
// about 280 MB) and no screencast frame (about 960 JPEGs, 100 MB). The assertions compare bytes,
// which neither a snapshot nor a screenshot shows.
test.use({ trace: { mode: 'retain-on-failure', snapshots: false, screenshots: false } });
test.afterEach(disposeActiveWorlds);

// The trace also records each call's arguments, so `toHaveValue(text)` would write the whole
// source into it on every check. The page hashes its field instead, and only the digest travels.
const fieldDigest = (field: Locator) =>
  field.evaluate(async (element) => {
    const bytes = new TextEncoder().encode((element as HTMLTextAreaElement).value);
    const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes));
    return Array.from(digest, (byte) => byte.toString(16).padStart(2, '0')).join('');
  });
const expectFieldText = (field: Locator, text: string, timeout = 5_000) =>
  expect
    .poll(() => fieldDigest(field), { timeout })
    .toBe(createHash('sha256').update(text).digest('hex'));

test('a 1.5 MiB page takes a browser save, a CLI write and 80 small browser edits, byte for byte', async () => {
  test.setTimeout(900_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'save-author');
    const colab = world.binaries.colab;
    const read = (id: string) =>
      JSON.parse(run(world, colab, ['page', 'read', id, '--json'])) as { source: string };
    const big = 1.5 * 1024 * 1024;
    const a = distinct(big, 'a');
    const created = createPage(world, 'Save big', a);
    const page = await openPage(door, browser, created);
    const box = await openSource(page);
    await expectFieldText(box, a, 60_000);

    // The browser saves a different 1.5 MiB; the CLI reads exactly those bytes.
    const b = distinct(big, 'b');
    await box.fill(b);
    const started = Date.now();
    await save(page);
    await expect.poll(() => read(created.pageId).source === b, { timeout: 60_000 }).toBe(true);
    console.log(`SAVE_UPLOAD browser 1.5 MiB save reached the CLI in ${Date.now() - started} ms`);
    await expect(page.getByRole('alert')).toHaveCount(0);

    // A CLI write of another 1.5 MiB reaches the open browser, which then saves on top of it.
    const c = distinct(big, 'c');
    run(world, colab, patchArgs(world, created.pageId, ['--file', '-', '--json']), c);
    await expectFieldText(box, c, 60_000);
    const d = c + '<p>browser after CLI</p>';
    await box.fill(d);
    await save(page);
    await expect.poll(() => read(created.pageId).source === d, { timeout: 60_000 }).toBe(true);
    await page.reload();
    await expectFieldText(await openSource(page), d, 60_000);

    // Many small edits whose changes total far more than one 256 KiB update.
    const small = createPage(world, 'Save small', '<p>start</p>');
    const sp = await openPage(door, browser, small);
    const sbox = await openSource(sp);
    let current = '<p>start</p>';
    for (let i = 0; i < 80; i++) {
      const next = current + `<i>${distinct(8 * 1024, `s${i}`)}</i>`;
      await sbox.fill(next);
      await save(sp);
      await expect
        .poll(() => read(small.pageId).source === next, { timeout: 30_000, message: `edit ${i}` })
        .toBe(true);
      await expectFieldText(sbox, next);
      current = next;
    }
    expect(current.length).toBeGreaterThan(640 * 1024);
    await expect(sp.getByRole('alert')).toHaveCount(0);
  });
});
