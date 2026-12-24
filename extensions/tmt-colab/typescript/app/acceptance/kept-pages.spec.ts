import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { PAGE_STORE_PROTOCOL } from '../src/page-channel.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

// #8815: the tabs keep the state of the pages left last. A return reads only what changed, shows
// a change made meanwhile, and starts over when the page has a new key.
test('a return to a tab goes on from what the window had, and shows what changed', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'owner');
    const { TMT_AGENT: _, ...person } = world.env();
    const colab = async (...args: string[]) =>
      JSON.parse(
        (await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env: person }))
          .stdout,
      );
    const add = (id: string, text: string) =>
      colab('block', 'insert', id, '--type', 'paragraph', '--text', text);
    const plan = await colab('page', 'create', '--title', 'Plan', '--no-open');
    const notes = await colab('page', 'create', '--title', 'Notes', '--no-open');
    await add(plan.pageId, 'The first plan');
    await add(notes.pageId, 'The first note');

    const page = await owner.context.newPage();
    /** How many stream positions each new connection of the open plan said it already had. The page
     * list's title reads connect too, with no positions; only an open page offers the page store. */
    const known: number[] = [];
    await page.exposeFunction('openedWith', (id: string, positions: number) => {
      if (id === plan.pageId) known.push(positions);
    });
    await page.addInitScript((pageStore) => {
      const test = window as unknown as { openedWith(id: string, positions: number): void };
      window.WebSocket = class extends WebSocket {
        constructor(url: string | URL, protocols: string | string[] = []) {
          super(url, protocols);
          if (!protocols.includes(pageStore)) return;
          this.send = (data) => {
            const frame = typeof data === 'string' && data.startsWith('{') && JSON.parse(data);
            if (frame && frame.type === 'hello') test.openedWith(frame.page, frame.cursors.length);
            super.send(data);
          };
        }
      };
    }, PAGE_STORE_PROTOCOL);
    const url = new URL(plan.path, door.origin);
    url.searchParams.set('tabs', `-,${notes.pageId}`);
    await page.goto(url.href);
    const blocks = page.locator('[data-block-id]');
    const go = (id: string) => page.locator(`[data-document-tab="${id}"]`).click();
    const leave = async () => {
      await go(notes.pageId);
      await expect(blocks.filter({ hasText: 'The first note' })).toBeVisible();
    };
    await expect(blocks.filter({ hasText: 'The first plan' })).toBeVisible();
    expect(known).toEqual([0]);

    await leave();
    await go(plan.pageId);
    await expect(blocks.filter({ hasText: 'The first plan' })).toBeVisible();
    expect(known).toHaveLength(2);
    expect(known[1]).toBeGreaterThan(0);

    await leave();
    await add(plan.pageId, 'Added while away');
    await go(plan.pageId);
    await expect(blocks.filter({ hasText: 'Added while away' })).toBeVisible();
    await expect(blocks.filter({ hasText: 'The first plan' })).toBeVisible();
    expect(known).toHaveLength(3);
    expect(known[2]).toBeGreaterThan(0);

    // Removing a share link gives the page a new key: nothing of the old state is used.
    await leave();
    await colab('share', 'mode', plan.pageId, 'link', '--yes');
    const link = await colab('share', 'link', 'add', plan.pageId, '--yes');
    await colab('share', 'link', 'remove', plan.pageId, link.linkId, '--yes');
    await add(plan.pageId, 'Added under the new key');
    await go(plan.pageId);
    await expect(blocks.filter({ hasText: 'Added under the new key' })).toBeVisible();
    await expect(blocks.filter({ hasText: 'Added while away' })).toBeVisible();
    expect(known.at(-1)).toBe(0);
  });
});

// #9038: a page is left at its worst moments: right after a key, again before its return is
// ready, and while an agent changes it so often that the serve combines the changes.
test('text typed right before a tab change is stored once, and quick or late returns are whole', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'owner');
    const { TMT_AGENT: _, ...person } = world.env();
    const colab = async (...args: string[]) =>
      JSON.parse(
        (await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env: person }))
          .stdout,
      );
    const add = async (id: string, text: string): Promise<string> =>
      (await colab('block', 'insert', id, '--type', 'paragraph', '--text', text)).blockIds[0];
    const plan = await colab('page', 'create', '--title', 'Plan', '--no-open');
    const notes = await colab('page', 'create', '--title', 'Notes', '--no-open');
    const typed = await add(plan.pageId, 'start');
    const other = await add(notes.pageId, 'The first note');

    const page = await owner.context.newPage();
    const url = new URL(plan.path, door.origin);
    url.searchParams.set('tabs', `-,${notes.pageId}`);
    await page.goto(url.href);
    const block = (id: string) => page.locator(`[data-block-id="${id}"]`);
    const tab = (id: string) => page.locator(`[data-document-tab="${id}"]`);
    const live = async (id: string) => {
      await expect(block(id)).toBeVisible();
      await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
    };
    const stored = async () => (await colab('block', 'get', plan.pageId, typed)).block.base;
    const type = async (text: string) => {
      await block(typed).click();
      await page.keyboard.press(process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End');
      await page.keyboard.type(text);
    };
    await live(typed);

    // Left right after the last key. The page is not opened again before the text is stored.
    await type(' one');
    await tab(notes.pageId).click();
    await expect.poll(stored, { timeout: 30_000 }).toBe('start one');
    await live(other);

    // Left and opened again without waiting for either page.
    await tab(plan.pageId).click();
    await live(typed);
    await type(' two');
    for (const id of [notes, plan, notes, plan, notes]) await tab(id.pageId).click();
    await live(other);
    await add(plan.pageId, 'Added while away');
    await tab(plan.pageId).click();
    await live(typed);
    await expect(page.getByText('Added while away', { exact: true })).toBeVisible();
    await expect(block(typed)).toHaveText('start one two');
    await expect.poll(stored, { timeout: 30_000 }).toBe('start one two');

    // Sixty changes while the page is hidden; the serve combines them.
    await tab(notes.pageId).click();
    await live(other);
    for (let n = 0; n < 60; n++) await add(plan.pageId, `Change ${n}`);
    const { usage } = await colab('page', 'read', plan.pageId);
    expect(usage.checkpointBytes, 'the serve combined the changes').toBeGreaterThan(0);
    await tab(plan.pageId).click();
    await live(typed);
    await expect(page.getByText('Change 59', { exact: true })).toBeVisible();
    await type(' three');
    await expect.poll(stored, { timeout: 30_000 }).toBe('start one two three');
    await expect(block(typed)).toHaveText('start one two three');
  });
});
