import { expect, test, type Locator } from '@playwright/test';
import { freePort, run } from '../acceptance/harness/ask.js';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { slowLine } from '../acceptance/harness/slow-line.js';
import { textEnd } from '../acceptance/harness/structured-page.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';

// #9445: ⌘Z takes words out of a block that the caret is not in. The person clicks into that block
// and types on before the undo is saved, which a slow line makes a matter of every try.
test.afterEach(disposeActiveWorlds);

/** Every text that the block shows from now on, until the returned function reads them. */
async function watch(block: Locator) {
  await block.evaluate((node) => {
    const texts = [(node as HTMLElement).innerText.trim()];
    new MutationObserver(() => texts.push((node as HTMLElement).innerText.trim())).observe(node, {
      childList: true,
      subtree: true,
      characterData: true,
    });
    Object.assign(window, { shownTexts: texts });
  });
  return () =>
    block.evaluate(() => (window as unknown as { shownTexts: string[] }).shownTexts.slice());
}

for (const redo of [false, true])
  for (const pageStore of [true])
    for (const roundTrip of [300, 800])
      test(`letters typed after ${redo ? 'a redo' : 'an undo'} stay whole and in order on a line of ${roundTrip} ms${
        pageStore ? ' on the page store' : ''
      }`, async () => {
        await withWorld(
          async (world) => {
            const door = await startDoor(world, await freePort());
            if (pageStore) await restartColab(world, door, async () => { run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']); });
            console.log(`     page store ${JSON.parse(run(world, world.binaries.colab, ['settings', '--json'])).pageStore?.state}`);
            const { context } = await pairBrowser(world, 'slow-line');
            const cli = (...args: string[]) =>
              JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
            const made = cli('page', 'create', '--title', 'Slow', '--structured', '--no-open') as {
              pageId: string;
              path: string;
            };
            const add = (words: string) =>
              (
                cli('block', 'insert', made.pageId, '--type', 'paragraph', '--text', words) as {
                  blockIds: string[];
                }
              ).blockIds[0]!;
            const plan = add('Plan');
            const review = add('Review');
            const stored = (id: string) =>
              (cli('block', 'get', made.pageId, id) as { block: { base: string } }).block.base;

            const page = await context.newPage();
            await slowLine(page, /\/sync/, roundTrip / 2);
            await page.goto(new URL(made.path, `${door.address}/`).href);
            const block = (id: string) => page.locator(`[data-block-id="${id}"]`);
            const enter = async (id: string) => {
              await block(id).click();
              await block(id).locator('[contenteditable="true"]').press(textEnd);
            };
            await expect(block(plan)).toHaveText('Plan');
            await enter(plan);
            await page.keyboard.type(' One');
            await page.waitForTimeout(1100); // a pause ends the step
            await page.keyboard.type(' Two');
            await expect.poll(() => stored(plan)).toBe('Plan One Two');
            await enter(review);
            await page.keyboard.type(' soon');
            await expect.poll(() => stored(review)).toBe('Review soon');

            await page.keyboard.press('ControlOrMeta+z');
            await page.keyboard.press('ControlOrMeta+z');
            await expect(block(plan)).toHaveText('Plan One');
            if (redo) {
              await page.keyboard.press('ControlOrMeta+Shift+z');
              await expect(block(plan)).toHaveText('Plan One Two');
            }
            const start = redo ? 'Plan One Two' : 'Plan One';
            const whole = `${start} Three trains go`;
            const seen = await watch(block(plan));
            await enter(plan);
            // As a person types: each letter is one more, at its own moment of the line.
            await page.keyboard.type(' Three trains go', { delay: 90 });
            await expect.poll(() => stored(plan)).toBe(whole);
            await expect(block(plan)).toHaveText(whole);
            const texts = await seen();
            expect(texts.filter((text) => !whole.startsWith(text))).toEqual([]);
            expect(texts.map((text) => text.length)).toEqual(
              texts.map((text) => text.length).toSorted((a, b) => a - b),
            );
            expect(stored(review)).toBe('Review');
            // What was typed without a pause is one step.
            await page.keyboard.press('ControlOrMeta+z');
            await expect(block(plan)).toHaveText(start);
            await expect.poll(() => stored(plan)).toBe(start);
          },
          undefined,
          {},
        );
      });
