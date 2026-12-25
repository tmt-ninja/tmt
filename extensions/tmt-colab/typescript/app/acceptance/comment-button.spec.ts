import { execFile } from 'node:child_process';
import { join } from 'node:path';
import { writeFileSync } from 'node:fs';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

// #9243: each block had a comment button of its own that nobody saw, so 200 blocks arriving on a
// page of 1,840 stopped it for a quarter of a second. The page has one, where it is of use.
test('the page has one comment button: at the pointer, and where Tab and the arrows take it', async () => {
  test.setTimeout(120_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'owner', { talk: true });
    const { TMT_AGENT: _, ...person } = world.env();
    const colab = async (...args: string[]) =>
      JSON.parse(
        (await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env: person }))
          .stdout,
      );
    const { pageId, path } = await colab('page', 'create', '--title', 'Buttons', '--no-open');
    const add = async (type: string, ...more: string[]) =>
      (await colab('block', 'insert', pageId, '--type', type, ...more)).blockIds[0] as string;
    const first = await add('paragraph', '--text', 'The first line');
    const card = await add('card', '--props', '{"title":"A card"}');
    const inside = await add('paragraph', '--parent', card, '--text', 'Inside the card');
    const last = await add('paragraph', '--text', 'The last line');
    const page = await owner.context.newPage();
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(new URL(path, door.origin).href);
    await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
    const block = (id: string) => page.locator(`[data-block-id="${id}"]`);
    const slots = page.locator('.structured-comment-action');
    const slot = (id: string) =>
      page.locator(`[data-block-id="${id}"] > .structured-comment-action`);
    const button = (id: string) =>
      slot(id).getByRole('button', { name: 'Comment on block', exact: true });

    // Nobody is on a block: one button, out of sight, for the Tab key.
    await page.mouse.move(2, 2);
    await expect(slots).toHaveCount(1);
    await expect(slot(first)).toHaveCSS('opacity', '0');

    // The pointer brings the button to its block, in place from the first frame it is seen in.
    await block(last).hover();
    await expect(slot(last)).toHaveCSS('opacity', '1');
    await expect(slots).toHaveCount(2);
    const lane = async (id: string) => (await button(id).boundingBox())!.x;
    const right = await lane(last);
    await block(inside).hover();
    await expect(slot(inside)).toHaveCSS('opacity', '1');
    expect(await lane(inside)).toBeCloseTo(right, 0);
    await expect(slot(last)).toHaveCount(0);

    // Many blocks from an agent bring no button.
    const ops = join(world.root, 'ops.json');
    writeFileSync(
      ops,
      JSON.stringify({
        ops: Array.from({ length: 50 }, (_, n) => ({
          op: 'insert',
          id: crypto.randomUUID(),
          type: 'paragraph',
          text: `Written ${n}`,
        })),
      }),
    );
    await page.mouse.move(2, 2);
    await colab('block', 'batch', pageId, '--file', ops);
    await expect(page.getByText('Written 49', { exact: true })).toBeAttached();
    await expect(slots).toHaveCount(1);

    // The keyboard: the arrows take the button from block to block, also into a card.
    await button(first).focus();
    await expect(slot(first)).toHaveCSS('opacity', '1');
    for (const [key, id] of [
      ['ArrowDown', card],
      ['ArrowDown', inside],
      ['ArrowDown', last],
      ['ArrowUp', inside],
    ] as const) {
      await page.keyboard.press(key);
      await expect(button(id)).toBeFocused();
      await expect(slot(id)).toHaveCSS('opacity', '1');
      expect(await lane(id)).toBeCloseTo(right, 0);
      await expect(slots).toHaveCount(1);
    }
    await page.keyboard.press('Enter');
    await expect(page.getByRole('dialog', { name: 'Annotate selection' })).toBeVisible();

    // The end of the page is the end: the button stays.
    await page.keyboard.press('Escape');
    await button(inside).focus();
    await page.keyboard.press('ArrowUp');
    await page.keyboard.press('ArrowUp');
    await expect(button(first)).toBeFocused();
    await page.keyboard.press('ArrowUp');
    await expect(button(first)).toBeFocused();
  });
});
