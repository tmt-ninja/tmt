import { pageAction } from '../test/page-actions.js';
import { expect, test, type Page } from '@playwright/test';
import { createHash } from 'node:crypto';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { pairBrowser, startDoor } from '../acceptance/harness/browser.js';
import { patchArgs, createPage, freePort, openPage, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';

// #1627: browser saves and native CLI compaction allow more than 200 subsequent
// appends. Every reader retains the exact source and the neighbouring page.
const text = (n: number, tag: string) => `<p>${tag.repeat(Math.max(0, n - 7))}</p>`;
const hash = (source: string) => createHash('sha256').update(source).digest('base64url');

// Correlate only this page's Save request and reply. Keep frame contents out of failure reports.
type ObservedSave = { id: string; base: string; state: string; revision?: string };
function watchSaves(page: Page, saves: ObservedSave[]) {
  page.on('websocket', (socket) => {
    if (!new URL(socket.url()).pathname.endsWith('/sync')) return;
    socket.on('framesent', ({ payload }) => {
      if (!payload.includes('"type":"save"')) return;
      const frame = JSON.parse(String(payload));
      saves.push({ id: frame.operationId, base: frame.baseSha256, state: 'pending' });
    });
    socket.on('framereceived', ({ payload }) => {
      if (!payload.includes('"type":"saveresult"')) return;
      const frame = JSON.parse(String(payload));
      const save = saves.find((request) => request.id === frame.operationId);
      if (save) {
        save.state = frame.state;
        save.revision = frame.revision;
      }
    });
  });
}

test.afterEach(disposeActiveWorlds);
test('native compaction keeps 260 CLI appends after browser edits readable everywhere', async () => {
  test.setTimeout(300_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const a = await pairBrowser(world, 'size-author');
    const other = createPage(world, 'Neighbour', '<p>unaffected</p>');
    const created = createPage(world, 'Big page', '<p>start</p>');
    const saves: ObservedSave[] = [];
    const page = await openPage(door, a, created, (tab) => watchSaves(tab, saves));
    const colab = world.binaries.colab;
    const read = () =>
      JSON.parse(run(world, colab, ['page', 'read', created.pageId, '--json'])) as {
        source: string;
        revision: string;
      };

    // Two browser whole-source saves, 60 KiB then 100 KiB.
    await (await pageAction(page, 'Source')).click();
    const box = page.getByRole('textbox', { name: 'Page source', exact: true });
    const save = page.getByRole('button', { name: 'Save source', exact: true });
    const draft = page.getByTestId('source-draft-status');
    let previous = read();
    for (const [kb, tag] of [
      [60, 'a'],
      [100, 'b'],
    ] as const) {
      const source = text(kb * 1024, tag);
      const index = saves.length;
      const base = hash(previous.source);
      await box.fill(source);
      await expect(draft).toHaveAttribute('data-changed', '');
      await save.click();
      // One five-second budget from the click, including the exact CLI readback (#7711).
      await expect
        .poll(
          async () => {
            const persisted = read();
            const request = saves[index];
            return {
              state: request?.state ?? 'unsent',
              baseMatches: request?.base === base,
              newRevision: persisted.revision !== previous.revision,
              acknowledgedRevision: request?.revision === persisted.revision,
              persistedSource: persisted.source === source,
              pending: (await save.getAttribute('aria-busy')) === 'true',
              dirty: (await draft.getAttribute('data-changed')) !== null,
              editorSource: (await box.inputValue()) === source,
            };
          },
          { message: `${kb} KiB browser save`, timeout: 5000 },
        )
        .toEqual({
          state: 'committed',
          baseMatches: true,
          newRevision: true,
          acknowledgedRevision: true,
          persistedSource: true,
          pending: false,
          dirty: false,
          editorSource: true,
        });
      await expect(page.getByRole('alert')).toHaveCount(0);
      expect(saves.length).toBe(index + 1);
      previous = read();
      expect(previous.source).toBe(source);
    }
    expect(read().source).toBe(text(100 * 1024, 'b'));

    // Native writes compact their own stream; a browser-owned edit is retained.
    let source = text(100 * 1024, 'b');
    for (let i = 0; i < 260; i++) {
      const next = source + `<i>${String(i).padStart(4, '0')}</i>`;
      run(world, colab, patchArgs(world, created.pageId, ['--file', '-', '--json']), next);
      source = next;
    }

    // page read, show, export and ls all return it (and the neighbour) byte-exact.
    expect(read().source === source).toBe(true);
    const shown = JSON.parse(run(world, colab, ['show', created.pageId, '--json'])) as {
      page: { title: string; error?: unknown };
    };
    expect(shown.page.title).toBe('Big page');
    expect(shown.page.error).toBeUndefined();
    const directory = mkdtempSync(path.join(tmpdir(), 'colab-size-'));
    try {
      const exported = JSON.parse(
        run(world, colab, ['export', created.pageId, '--dir', directory, '--json']),
      ) as { directory: string };
      expect(readFileSync(path.join(exported.directory, 'page.html'), 'utf8') === source).toBe(
        true,
      );
    } finally {
      rmSync(directory, { recursive: true, force: true });
    }
    const listed = JSON.parse(run(world, colab, ['ls', '--json'])) as {
      pages: { pageId: string; title: string | null; error?: unknown }[];
    };
    expect(listed.pages.map((p) => p.title).sort()).toEqual(['Big page', 'Neighbour']);
    expect(listed.pages.some((p) => p.error !== undefined)).toBe(false);
    expect(other.pageId).not.toBe(created.pageId);
    expect(JSON.parse(run(world, colab, ['page', 'read', other.pageId, '--json'])).source).toBe(
      '<p>unaffected</p>',
    );
    // The browser reopens the compacted page and shows the exact source.
    await page.reload();
    await (await pageAction(page, 'Source')).click();
    expect(await page.getByRole('textbox', { name: 'Page source', exact: true }).inputValue()).toBe(
      source,
    );
  });
});
