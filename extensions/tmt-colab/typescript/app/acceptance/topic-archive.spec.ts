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

for (const pageStore of [false, true])
  test(`a topic is archived only with everything typed in it stored${pageStore ? ' on the page store' : ''}`, async () => {
    test.setTimeout(120_000);
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const { context } = await pairBrowser(world, 'here', { talk: true });
        const cli = (...args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
        const { pageId, path: address } = cli(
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

        // Every save of the page takes a moment, and is refused while `refusing`.
        const DELAY_MS = 700;
        let refusing = false;
        let refused = 0;
        const page = await context.newPage();
        await page.routeWebSocket(/\/sync/, (ws) => {
          const server = ws.connectToServer();
          // The page answers each frame with an ack, which the serve did not send here.
          let owed = 0;
          ws.onMessage((message) => {
            const frame = typeof message === 'string' ? JSON.parse(message) : undefined;
            if (frame?.type === 'ack' && owed) return void owed--;
            if (frame?.type !== 'blocks' && frame?.type !== 'page-change')
              return server.send(message);
            const refuse = refusing;
            setTimeout(() => {
              if (!refuse) return server.send(message);
              refused++;
              owed++;
              const { version, space, page: of, epoch, operationId, change } = frame;
              const answer = change
                ? { type: 'page-refused', number: String(change.number) }
                : { type: 'blocksresult', operationId, state: 'rejected' };
              const why = { code: 'COLAB_UNAVAILABLE', message: 'Not now.' };
              ws.send(JSON.stringify({ version, space, page: of, epoch, ...answer, ...why }));
            }, DELAY_MS);
          });
        });
        /** What the serve was asked about topics: a look, or the archiving itself. */
        const asked: string[] = [];
        page.on('request', (request) => {
          if (request.method() !== 'POST' || !request.url().endsWith('/api/topics')) return;
          const { operation, check } = request.postDataJSON() as Record<string, unknown>;
          asked.push(check ? 'check' : String(operation));
        });
        await page.goto(new URL(address, `${door.address}/`).href);
        const title = page.locator(`[data-block-id="${topic}"]`);
        const block = page.locator(`[data-block-id="${last}"]`);
        await expect(block).toBeVisible();
        const dialog = page.getByRole('dialog');
        const retry = page.getByRole('button', { name: 'Retry', exact: true });
        const ask = async () => {
          await title.getByRole('button', { name: 'Topic actions' }).click();
          await page
            .getByRole('menu', { name: 'Block actions' })
            .getByRole('menuitem', { name: 'Archive…' })
            .click();
          await expect(dialog).toBeVisible();
        };

        await test.step('a text that is refused holds the archiving back, and nothing is asked', async () => {
          refusing = true;
          await block.getByText('Last words').click();
          await block.locator('[contenteditable="true"]').press(textEnd);
          await page.keyboard.type(' and more');
          await title.getByText('Billing', { exact: true }).click();
          await ask();
          await expect(dialog.getByRole('alert')).toContainText('is not saved');
          // It went once more by itself before that.
          expect(refused).toBe(2);
          await dialog.getByRole('button', { name: 'Try again' }).click();
          await expect(dialog.getByRole('alert')).toContainText('is not saved');
          expect(asked).toEqual([]);
          await capture(page, 'unsaved');
          await dialog.getByRole('button', { name: 'Close', exact: true }).click();
          await expect(dialog).toHaveCount(0);
          // The page shows what is stored, and Retry has the words.
          await expect(retry).toBeVisible();
        });

        await test.step('a new title and a new block on their way are in the question', async () => {
          refusing = false;
          await retry.click();
          await block.getByText('Last words and more').click();
          await block.locator('[contenteditable="true"]').press(textEnd);
          await page.keyboard.press('Enter');
          await page.keyboard.type('One more');
          await title.getByText('Billing', { exact: true }).click();
          await title.locator('[contenteditable="true"]').press(textEnd);
          await page.keyboard.type(' 2027');
          await ask();
          await expect(dialog).toHaveAccessibleName('Archive “Billing 2027”?');
          await expect(dialog).toContainText('2 blocks leave this page.');
          await expect(dialog).toHaveAccessibleName('Archive “Billing 2027”?');
        });

        await test.step('archived and brought back, it has every word', async () => {
          await dialog.getByRole('button', { name: 'Archive', exact: true }).click();
          const notice = page.locator('.tmt-block-toast-place');
          await expect(notice).toContainText('“Billing 2027” is archived.');
          await notice.getByRole('button', { name: 'Bring back' }).click();
          await expect(notice).toContainText('“Billing 2027” is back.');
          expect(asked).toEqual(['check', 'archive', 'unarchive']);
          const stored = JSON.stringify(cli('block', 'ls', pageId));
          for (const words of ['Billing 2027', 'Last words and more', 'One more'])
            expect(stored).toContain(words);
        });
      },
      undefined,
      { pageStore },
    );
  });
