import { existsSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { discussionThread } from '../test/comments-region.js';
import { annotationInput, freePort, run } from './harness/ask.js';
import { pairBrowser, restartColab, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

// #9479: a page's marked headings become topics and go back, while a person writes in the page.
test.afterEach(disposeActiveWorlds);

/** The blocks in the order they are read, without what holds them. */
const read = (page: Page) =>
  page.evaluate(() =>
    [...document.querySelectorAll<HTMLElement>('[data-block-id]')].map(
      (node) => node.dataset.blockId,
    ),
  );
const holder = (page: Page, id: string) =>
  page
    .locator(`[data-block-id="${id}"]`)
    .first()
    .evaluate(
      (node) => node.parentElement?.closest<HTMLElement>('[data-block-id]')?.dataset.blockId,
    );

for (const pageStore of [false, true])
  test(`a page's marked headings become topics and go back${
    pageStore ? ' on the page store' : ''
  }`, async () => {
    test.setTimeout(150_000);
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const cli = (...args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
        const made = cli('create', '--title', 'Plan', '--structured', '--no-open') as {
          pageId: string;
          path: string;
        };
        if (pageStore) {
          await restartColab(world, door, async () => {
            expect(cli('settings', 'page-store', 'on')).toMatchObject({ pageStore: { state: 'on' } });
          });
          expect(cli('settings').pageStore.state).toBe('on');
        }
        const { context } = await pairBrowser(world, 'topic-convert', { talk: true });
        const add = (type: string, ...more: string[]): string =>
          cli('block', 'insert', made.pageId, '--type', type, ...more).blockIds[0];
        const marked = ['--props', '{"level":2,"topic":true}'];
        const billing = add('heading', '--text', 'Billing', ...marked);
        const words = add('paragraph', '--text', 'Invoices go out');
        const card = add('card');
        const inCard = add('heading', '--text', 'In a card', '--parent', card, ...marked);
        const search = add('heading', '--text', 'Search', ...marked);
        const last = add('paragraph', '--text', 'It finds words.');
        const blocks = () => cli('block', 'ls', made.pageId, '--all').blocks;
        const topics = (...args: string[]) => cli('topic', args[0]!, made.pageId, ...args.slice(1));

        const page = await context.newPage();
        const errors: string[] = [];
        page.on('pageerror', (error) => errors.push(error.message));
        await page.goto(new URL(made.path, `${door.address}/`).href);
        const block = (id: string) => page.locator(`[data-block-id="${id}"]`).first();
        await expect(block(last)).toBeVisible();
        await block(last).hover();
        await block(last).getByRole('button', { name: 'Comment on block', exact: true }).click();
        const compose = page.getByRole('dialog', { name: 'Annotate selection' });
        await (await annotationInput(compose)).fill('Which words?');
        await compose.getByRole('button', { name: /^(Send|Comment)$/ }).click();
        await expect(discussionThread(page)).toContainText('Which words?');
        await expect.poll(() => topics('convert', '--check').threads).toBe(1);

        const width = (id: string) =>
          block(id).evaluate((node) => node.getBoundingClientRect().width);
        const order = await read(page);
        const wide = await width(words);
        const start = blocks();
        const would = topics('convert', '--check');
        expect(would).toMatchObject({ changed: true, topics: 2, checkOnly: true });
        expect(would.inCards).toEqual([`T-${inCard.slice(0, 4).toUpperCase()}`]);
        expect(blocks()).toEqual(start);

        // Words that are being typed as it happens stay.
        await block(words).getByText('Invoices go out').click();
        await page.keyboard.press(process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End');
        await page.keyboard.type(' every');
        const backup = path.join(world.root, 'before-topics');
        const done = topics('convert', '--backup', backup);
        await page.keyboard.type(' month');
        expect(done).toMatchObject({ changed: true, topics: 2, checkOnly: false });
        expect(existsSync(path.join(backup, 'colab', 'space.db'))).toBe(true);
        await expect.poll(() => holder(page, words)).toBe(billing);
        await expect.poll(() => holder(page, last)).toBe(search);
        expect(await holder(page, inCard)).toBe(card);
        // A topic's blocks are as wide as the page's own.
        expect(await width(words)).toBe(wide);
        await expect(block(words)).toContainText('Invoices go out every month');
        await expect
          .poll(() => cli('block', 'get', made.pageId, words).block.text.s)
          .toBe('Invoices go out every month');
        expect(await read(page)).toEqual(order);
        // The click in the text has shown the list of comments again.
        const comments = page.getByRole('list', { name: 'Comment threads' });
        await expect(comments).toContainText('Which words?');

        const between = topics('revert', '--check').list;
        const back = topics('revert');
        expect(back).toMatchObject({ changed: true, topics: 2, owned: 0, stay: 0, list: between });
        await expect.poll(() => holder(page, words)).toBeUndefined();
        expect(await read(page)).toEqual(order);
        // All is as it was, but for the words that were typed.
        type Row = { id: string };
        const others = (rows: Row[]) => rows.filter(({ id }) => id !== words);
        expect(others(blocks())).toEqual(others(start));
        await expect(comments).toContainText('Which words?');
        await page.reload();
        await expect(block(words)).toContainText('Invoices go out every month');
        expect(await read(page)).toEqual(order);
        expect(topics('revert').changed).toBe(false);
        expect(errors).toEqual([]);
      },
    );
  });
