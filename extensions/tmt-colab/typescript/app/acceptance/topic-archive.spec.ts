import { mkdirSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { freePort, run } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { textEnd } from './harness/structured-page.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

// #9479: a topic is archived from its menu, and comes back with the notice after it.
test.afterEach(disposeActiveWorlds);

const captures = process.env.COLAB_9479_CAPTURE_DIR;
/** Optional look capture: both widths and themes. */
async function capture(page: Page, name: string) {
  if (!captures) return;
  mkdirSync(captures, { recursive: true });
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark']) {
      await page.setViewportSize({ width, height: 900 });
      await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
      await page.waitForTimeout(400);
      await page.screenshot({ path: path.join(captures, `${name}-${width}-${theme}.png`) });
    }
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.evaluate(() => delete document.documentElement.dataset.theme);
}

for (const pageStore of [false, true])
  test(`a topic is archived from its menu and brought back${pageStore ? ' on the page store' : ''}`, async () => {
    test.setTimeout(120_000);
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const { context } = await pairBrowser(world, 'here', { talk: true });
        const cli = (...args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
        const { pageId, path: address } = cli(
          'page',
          'create',
          '--title',
          'The page',
          '--structured',
          '--no-open',
        ) as { pageId: string; path: string };
        const add = (type: string, words: string): string =>
          cli('block', 'insert', pageId, '--type', type, '--text', words).blockIds[0];
        add('paragraph', 'Outside');
        const topic = add('heading', 'Billing');
        const last = add('paragraph', 'Last words');
        cli('block', 'topic', pageId, topic);
        const onPage = () => JSON.stringify(cli('block', 'ls', pageId));

        const page = await context.newPage();
        const errors: string[] = [];
        page.on('pageerror', (error) => errors.push(error.message));
        await page.goto(new URL(address, `${door.address}/`).href);
        const block = page.locator(`[data-block-id="${last}"]`);
        await expect(block).toBeVisible();
        const menu = page.getByRole('menu', { name: 'Block actions' });
        const dialog = page.getByRole('dialog', { name: 'Archive “Billing”?' });
        const ask = async (look?: string) => {
          const title = page.locator(`[data-block-id="${topic}"]`);
          await title.getByText('Billing', { exact: true }).click();
          await title.getByRole('button', { name: 'Topic actions' }).click();
          const items = menu.getByRole('menuitem');
          await expect(items.last()).toContainText('Delete');
          if (look) await capture(page, look);
          await items.filter({ hasText: 'Archive…' }).click();
          await expect(dialog).toBeVisible();
        };

        await test.step('the question says what leaves the page, and Cancel changes nothing', async () => {
          await ask('menu');
          await expect(dialog).toContainText('1 block leaves this page.');
          await expect(dialog).toContainText('the topic is not in what you share');
          await capture(page, 'question');
          const before = onPage();
          await dialog.getByRole('button', { name: 'Cancel' }).click();
          await expect(dialog).toHaveCount(0);
          expect(onPage()).toBe(before);
        });

        await test.step('a refusal says the way on, and Try again looks again', async () => {
          await page.route('**/api/topics', (route) =>
            route.fulfill({
              status: 409,
              contentType: 'application/json',
              body: JSON.stringify({ code: 'COLAB_TOPIC_LOCKED' }),
            }),
          );
          await ask();
          await expect(dialog.getByRole('alert')).toContainText(
            'An agent is working in this topic.',
          );
          await capture(page, 'refused');
          await page.unroute('**/api/topics');
          await dialog.getByRole('button', { name: 'Try again' }).click();
          await expect(dialog).toContainText('1 block leaves this page.');
          await dialog.getByRole('button', { name: 'Cancel' }).click();
        });

        const notice = page.locator('.tmt-block-toast-place');
        await test.step('what was typed just before goes with it', async () => {
          await block.getByText('Last words').click();
          await block.locator('[contenteditable="true"]').press(textEnd);
          await page.keyboard.type(' and more');
          await ask();
          await dialog.getByRole('button', { name: 'Archive', exact: true }).click();
          await expect(notice).toContainText('“Billing” is archived.');
          await expect(dialog).toHaveCount(0);
          // The line says when it was archived, so it has no "Updated just now" too.
          const line = page.locator(`[data-block-id="${topic}"]`);
          await expect(line).toContainText('Archived ');
          expect(await line.getAttribute('data-recent-update')).toBeNull();
          await expect(block).toHaveCount(0);
          await expect(page.getByText('Outside')).toBeVisible();
          expect(onPage()).not.toContain('Last words');
          await capture(page, 'notice');
        });

        await test.step('Bring back puts it where it was, and a reload has it too', async () => {
          await notice.getByRole('button', { name: 'Bring back' }).click();
          await expect(notice).toContainText('“Billing” is back.');
          await expect(block).toContainText('Last words and more');
          await page.reload();
          await expect(block).toContainText('Last words and more');
          expect(onPage()).toContain('Last words and more');
        });
        expect(errors).toEqual([]);
      },
      undefined,
      { pageStore },
    );
  });
