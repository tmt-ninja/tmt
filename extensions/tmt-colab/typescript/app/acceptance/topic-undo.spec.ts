import { expect, test, type Page } from '@playwright/test';
import { freePort, run } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { textEnd } from './harness/structured-page.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

// #9479: a heading becomes a topic and back from the block menu, and undo gives each block its place
// again, also one that was deleted meanwhile, which the page store keeps apart from the page.
test.afterEach(disposeActiveWorlds);

/** Each block on the page, behind the topic it is in. */
const drawn = (page: Page) =>
  page.evaluate(() =>
    [...document.querySelectorAll<HTMLElement>('[data-block-id]')].map((node) =>
      [
        node.parentElement?.closest<HTMLElement>('[data-block-id]')?.dataset.blockId,
        node.dataset.blockId,
      ]
        .filter(Boolean)
        .join('/'),
    ),
  );

for (const pageStore of [false, true])
  test(`a topic, a deletion in it and the way back are undone one by one${
    pageStore ? ' on the page store' : ''
  }`, async () => {
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const { context } = await pairBrowser(world, 'topic');
        const cli = (...args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
        const made = cli('page', 'create', '--title', 'Topic', '--structured', '--no-open') as {
          pageId: string;
          path: string;
        };
        const add = (type: string, words: string) =>
          (
            cli('block', 'insert', made.pageId, '--type', type, '--text', words) as {
              blockIds: string[];
            }
          ).blockIds[0]!;
        const billing = add('heading', 'Billing');
        const first = add('paragraph', '[First](https://example.com/first)');
        const gone = add('paragraph', 'Gone');
        const last = add('paragraph', 'Last');
        const other = add('heading', 'Other');

        const page = await context.newPage();
        const block = (id: string) => page.locator(`[data-block-id="${id}"]`);
        const url = new URL(made.path, `${door.address}/`).href;
        /** The page shows `want`, and so does a second browser tab, which has it from the serve. */
        const stands = async (want: string[]) => {
          await expect.poll(() => drawn(page)).toEqual(want);
          const fresh = await context.newPage();
          await fresh.goto(url);
          await expect.poll(() => drawn(fresh)).toEqual(want);
          await fresh.close();
          await page.bringToFront();
        };
        const select = async (id: string, words: string) => {
          await block(id).getByText(words, { exact: true }).first().click();
          await block(id).locator('[contenteditable="true"]').first().press(textEnd);
          await page.keyboard.press('Escape');
        };
        const menu = async (id: string, item: string) => {
          await block(id).hover({ position: { x: 20, y: 10 } });
          // Its own handle: a selected block in the topic has one too.
          await block(id)
            .locator('> [data-slot="block-handle"]')
            .getByRole('button', { name: 'Block actions' })
            .click();
          await page.getByRole('menuitem', { name: item }).click();
        };
        const inside = (...ids: string[]) => ids.map((id) => `${billing}/${id}`);

        await page.goto(url);
        const start = [billing, first, gone, last, other];
        await stands(start);
        const outline = page.getByRole('navigation', { name: 'Page outline' });
        const bars = outline.locator('.page-outline-strip .page-outline-bar');
        await expect(bars).toHaveCount(2);
        await menu(billing, 'Mark as topic');
        const topic = [billing, ...inside(first, gone, last), other];
        await stands(topic);
        // The outline still lists it, now as a topic, and goes to it.
        await expect(bars).toHaveCount(2);
        await outline.locator('.page-outline-strip').hover();
        const rows = outline.locator('.page-outline-list > li');
        await expect(rows.locator('.page-outline-title')).toHaveText(['Billing', 'Other']);
        await expect(rows.nth(0)).toHaveAttribute('data-topic', '');
        await expect(rows.nth(1)).not.toHaveAttribute('data-topic');
        await rows.nth(0).getByRole('button').click();
        await expect(block(billing)).toBeInViewport();
        await page.mouse.move(700, 700);
        await expect(outline.locator('.page-outline-float')).toBeHidden();
        await expect(outline.locator('.page-outline-strip')).toHaveAttribute(
          'aria-expanded',
          'false',
        );
        await select(gone, 'Gone');
        await page.keyboard.press('Delete');
        const without = [billing, ...inside(first, last), other];
        await stands(without);
        await menu(billing, 'Turn into a heading');
        const heading = [billing, first, last, other];
        await stands(heading);

        for (const want of [without, topic, start]) {
          await page.keyboard.press('ControlOrMeta+z');
          await stands(want);
        }
        for (const want of [topic, without, heading]) {
          await page.keyboard.press('ControlOrMeta+Shift+z');
          await stands(want);
        }

        // Copies, from the menu and over the clipboard: the serve takes each as a topic of its own.
        for (const want of [without, topic]) {
          await page.keyboard.press('ControlOrMeta+z');
          await stands(want);
        }
        const shape = async (on: Page) =>
          on.evaluate(() =>
            [...document.querySelectorAll<HTMLElement>('[data-block-id]')].map((node) => {
              const words = node.innerText.trim().split('\n')[0];
              return `${node.parentElement?.closest('[data-block-id]') ? '- ' : ''}${words}`;
            }),
          );
        const one = ['Billing', '- First', '- Gone', '- Last'];
        const copies = async (count: number) => {
          const want = [...Array.from({ length: count }, () => one).flat(), 'Other'];
          await expect.poll(() => shape(page)).toEqual(want);
          const fresh = await context.newPage();
          await fresh.goto(url);
          await expect.poll(() => shape(fresh)).toEqual(want);
          await expect(fresh.locator('a[href="https://example.com/first"]')).toHaveCount(count);
          await fresh.close();
          await page.bringToFront();
        };
        await copies(1);
        await menu(billing, 'Duplicate');
        await copies(2);
        await context.grantPermissions(['clipboard-read', 'clipboard-write']);
        await page.keyboard.press('ControlOrMeta+c');
        await page.keyboard.press('ControlOrMeta+v');
        await copies(3);
      },
      undefined,
      { pageStore },
    );
  });
