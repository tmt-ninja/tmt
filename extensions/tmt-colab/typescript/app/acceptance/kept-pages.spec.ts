import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

// #8815: the tabs keep the state of the pages left last. A return reads only what changed, shows
// a change made meanwhile, and starts over when the page has a new key.
test('a return to a tab goes on from what the window had, and shows what changed and what was typed', async () => {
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
    /** How many stream positions each new connection to the plan said it already had. */
    const known: number[] = [];
    page.on('websocket', (socket) =>
      socket.on('framesent', ({ payload }) => {
        const frame = typeof payload === 'string' && payload.startsWith('{') && JSON.parse(payload);
        if (frame && frame.type === 'hello' && frame.page === plan.pageId)
          known.push(frame.cursors.length);
      }),
    );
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

    // Typed, and left in the same moment: the words are stored, and the return shows them.
    const typed = blocks.filter({ hasText: 'The first plan' });
    await typed.click();
    await page.keyboard.press('End');
    await page.keyboard.type(', and more');
    await leave();
    await go(plan.pageId);
    await expect(blocks.filter({ hasText: 'The first plan, and more' })).toBeVisible();
    await expect
      .poll(async () => JSON.stringify(await colab('page', 'read', plan.pageId)))
      .toContain('The first plan, and more');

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
