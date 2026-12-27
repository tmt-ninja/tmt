import { sidePanelAtRest } from '../test/page-actions.js';
import { execFile } from 'node:child_process';
import { join } from 'node:path';
import { writeFileSync } from 'node:fs';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort } from './harness/ask.js';
import { text } from '../src/strings.js';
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
    const { pageId, path } = await colab('create', '--title', 'Buttons', '--no-open');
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
    const draft = page.getByRole('dialog', { name: 'Annotate selection' });
    await expect(draft).toBeVisible();
    // Escape gives the focus back to the block, and Tab goes on to its button.
    await page.keyboard.press('Escape');
    await expect(draft).toHaveCount(0);
    await expect(block(inside)).toBeFocused();
    await page.keyboard.press('Tab');
    await expect(button(inside)).toBeFocused();

    // The end of the page is the end: the button stays.
    await page.keyboard.press('ArrowUp');
    await expect(button(card)).toBeFocused();
    await page.keyboard.press('ArrowUp');
    await expect(button(first)).toBeFocused();
    await page.keyboard.press('ArrowUp');
    await expect(button(first)).toBeFocused();
  });
});

/** A page of 60 lines in a paired browser. */
async function longPage(world: Parameters<Parameters<typeof withWorld>[0]>[0]) {
  const door = await startDoor(world, await freePort());
  const owner = await pairBrowser(world, 'owner', { talk: true });
  const { TMT_AGENT: _, ...person } = world.env();
  const colab = async (...args: string[]) =>
    JSON.parse(
      (await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env: person }))
        .stdout,
    );
  const { pageId, path } = await colab('create', '--title', 'Lines', '--no-open');
  const ids = Array.from({ length: 60 }, () => crypto.randomUUID());
  const ops = join(world.root, 'lines.json');
  writeFileSync(
    ops,
    JSON.stringify({
      ops: ids.map((id, n) => ({ op: 'insert', id, type: 'paragraph', text: `Line ${n}` })),
    }),
  );
  await colab('block', 'batch', pageId, '--file', ops);
  const page = await owner.context.newPage();
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto(new URL(path, door.origin).href);
  await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
  await expect(page.locator('[data-block-id]')).toHaveCount(60);
  return { page, ids, block: (n: number) => page.locator(`[data-block-id="${ids[n]}"]`) };
}

test('a finger, and a click without a pointer, reach the comment of any block', async () => {
  test.setTimeout(120_000);
  await withWorld(async (world) => {
    const { page, block } = await longPage(world);
    const touch = await page.context().newCDPSession(page);
    await touch.send('Emulation.setTouchEmulationEnabled', { enabled: true, maxTouchPoints: 1 });
    const tap = async (at: ReturnType<typeof block>) => {
      // A new window size moves the page for a moment: a tap waits until its target stands still.
      const box = await at.evaluate(async (node) => {
        const place = () => {
          const { x, y, width, height } = node.getBoundingClientRect();
          return { x, y, width, height };
        };
        const frame = () => new Promise((done) => requestAnimationFrame(done));
        let last = place();
        for (let still = 0; still < 5;) {
          await frame();
          const now = place();
          still = JSON.stringify(now) === JSON.stringify(last) ? still + 1 : 0;
          last = now;
        }
        return last;
      });
      const point = { x: box.x + Math.min(30, box.width / 2), y: box.y + box.height / 2 };
      await touch.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [point] });
      await touch.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
    };
    const draft = page.getByRole('dialog', { name: 'Annotate selection' });
    const discard = async () => {
      await expect(draft).toBeVisible();
      await sidePanelAtRest(page);
      await draft.getByRole('button', { name: text.commentCancel, exact: true }).click();
      await expect(draft).toHaveCount(0);
      await page.keyboard.press('Escape');
    };
    // A wide touch screen: a tap on a block shows its button, a tap on that opens the comment.
    await tap(block(7));
    const button = block(7).getByRole('button', { name: 'Comment on block', exact: true });
    await expect(block(7).locator('.structured-comment-action')).toHaveCSS('opacity', '1');
    await tap(button);
    await discard();

    // A screen reader's click has no pointer: the button is in the block it clicked, and named.
    await page.mouse.move(2, 2);
    await block(12).evaluate((node) => (node as HTMLElement).click());
    const named = page
      .getByRole('group', { name: 'paragraph: Line 12' })
      .getByRole('button', { name: 'Comment on block', exact: true });
    await expect(named).toHaveAttribute('aria-keyshortcuts', 'ArrowUp ArrowDown');

    // A phone: the button has no room, the block's menu has Comment.
    await page.setViewportSize({ width: 390, height: 844 });
    await expect(page.locator('[data-comment-lane]')).toHaveAttribute('data-narrow', '');
    await tap(block(4));
    await tap(block(4).getByRole('button', { name: 'Block actions', exact: true }));
    const comment = page
      .getByRole('menu', { name: 'Block actions' })
      .getByRole('menuitem', { name: 'Comment', exact: true });
    await expect(comment).toBeVisible();
    await tap(comment);
    await expect(draft).toBeVisible();
  });
});

test('the comment button keeps up with a pointer that runs down the page', async () => {
  test.setTimeout(120_000);
  await withWorld(async (world) => {
    const { page, ids, block } = await longPage(world);
    await block(0).hover();
    const top = (await block(0).boundingBox())!;
    const bottom = (await block(15).boundingBox())!;
    expect(bottom.y + bottom.height, 'the way stays in the window').toBeLessThan(900);
    // Every frame: where the pointer is, and each button that shows with its place on its block.
    await page.evaluate(() => {
      const frames: { at?: string; shown: { id: string; x: number; y: number }[] }[] = [];
      let at: string | undefined;
      addEventListener(
        'pointerover',
        (event) => {
          at = (event.target as Element).closest<HTMLElement>('[data-block-id]')?.dataset.blockId;
        },
        true,
      );
      const look = () => {
        // After this frame's own work: what it paints.
        const channel = new MessageChannel();
        channel.port1.onmessage = () => {
          const shown = [
            ...document.querySelectorAll<HTMLElement>('.structured-comment-action[data-shown]'),
          ].map((slot) => {
            const own = slot.closest<HTMLElement>('[data-block-id]')!;
            const box = slot.getBoundingClientRect();
            return {
              id: own.dataset.blockId!,
              x: Math.round(box.x),
              y: Math.round(box.y - own.getBoundingClientRect().y),
            };
          });
          frames.push({ at, shown });
        };
        channel.port2.postMessage(0);
        requestAnimationFrame(look);
      };
      requestAnimationFrame(look);
      Object.assign(window, { buttonFrames: frames });
    });
    // 15 blocks down and back, a step of 10 px for each move.
    for (const y of [bottom.y + 5, top.y + 5]) await page.mouse.move(top.x + 40, y, { steps: 60 });
    await page.waitForTimeout(200);
    const frames = await page.evaluate(
      () =>
        (
          window as unknown as {
            buttonFrames: { at?: string; shown: { id: string; x: number; y: number }[] }[];
          }
        ).buttonFrames,
    );
    const seen = frames.filter((frame) => frame.at);
    expect(new Set(seen.map((frame) => frame.at)).size, 'blocks crossed').toBeGreaterThan(10);
    expect(ids).toEqual(expect.arrayContaining(seen.map((frame) => frame.at!)));
    // Never two, never none, never on a block the pointer left, never out of its place.
    const wrong = seen.filter(
      ({ at, shown }) => shown.length !== 1 || shown[0]!.id !== at || shown[0]!.y !== 0,
    );
    expect(wrong, `${seen.length} frames`).toEqual([]);
    expect(new Set(seen.map(({ shown }) => shown[0]!.x)).size, 'one lane').toBe(1);
  });
});
