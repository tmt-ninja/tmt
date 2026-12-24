import { execFile } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { reviewScreenshot } from '../e2e/captures.js';
import { freePort } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';

test.afterEach(disposeActiveWorlds);

/** Two pages of blocks and an HTML page in three tabs; Plan shows. */
async function threeTabs(world: AcceptanceWorld) {
  const door = await startDoor(world, await freePort());
  const owner = await pairBrowser(world, 'owner');
  const { TMT_AGENT: _, ...person } = world.env();
  const colab = async (...args: string[]) =>
    (await promisify(execFile)(world.binaries.colab, args, { env: person })).stdout;
  const make = async (title: string) => {
    const ids = [randomUUID(), randomUUID()];
    const file = join(world.root, `${title}.json`);
    writeFileSync(
      file,
      JSON.stringify(
        ids.map((id, n) => ({ op: 'insert', id, type: 'paragraph', text: `${title} ${n}.` })),
      ),
    );
    const args = ['page', 'create', '--title', title, '--no-open', '--structured', '--json'];
    const page = JSON.parse(await colab(...args)) as { pageId: string; path: string };
    await colab('block', 'batch', page.pageId, '--file', file);
    return { ...page, title, ids };
  };
  const plan = await make('Plan');
  const notes = await make('Notes');
  const file = join(world.root, 'article.html');
  writeFileSync(file, '<h1>Article</h1><p>A passage.</p>');
  const why = ['--html', '--reason', 'An HTML page', '--file', file];
  const article = {
    ...(JSON.parse(
      await colab('page', 'create', '--title', 'Article', '--no-open', ...why, '--json'),
    ) as { pageId: string }),
    title: 'Article',
  };

  // What a later serve's list says of a page of blocks; of the HTML page it says nothing.
  await owner.context.route(/\/api\/pages$/, async (route) => {
    const response = await route.fetch();
    const list = (await response.json()) as { pages: { pageId: string; pageType?: string }[] };
    for (const row of list.pages) if (row.pageId !== article.pageId) row.pageType = 'blocks';
    await route.fulfill({ response, json: list });
  });
  const page = await owner.context.newPage();
  page.setDefaultTimeout(20_000);
  const url = new URL(plan.path, door.origin);
  url.searchParams.set('tabs', `-,${notes.pageId},${article.pageId}`);
  await page.goto(url.href);
  /** Holds what an opening asks first, so that its page cannot come until `answer()`. */
  const hold = async () => {
    let answer = () => {};
    const answered = new Promise<void>((resolve) => (answer = resolve));
    const held = { count: 0, answer };
    await page.route(/\/api\/(pages|session)$/, async (route) => {
      held.count++;
      await answered;
      await route.fallback();
    });
    return held;
  };
  return { page, colab, plan, notes, article, hold };
}

/** #9038: the page on screen stays until the next one can take its place whole. What is typed in it
 * meanwhile is its own: it is stored there, and never reaches the page that comes. */
test('what is typed after a tab press stays in the page it was typed in', async () => {
  test.setTimeout(120_000);
  await withWorld(async (world) => {
    const { page, colab, plan, notes, hold } = await threeTabs(world);
    const live = () =>
      expect(page.locator('.page-connection .status-label')).toHaveText('Live', {
        timeout: 20_000,
      });
    const block = (id: string) => page.locator(`[data-block-id="${id}"]`);
    const tab = ({ pageId }: { pageId: string }) => page.locator(`[data-document-tab="${pageId}"]`);
    await live();
    // Both have been open, so no loading frame may take Plan away while Notes is on its way.
    await tab(notes).click();
    await expect(block(notes.ids[0]!)).toBeVisible();
    await live();
    await tab(plan).click();
    await expect(block(plan.ids[0]!)).toBeVisible();
    await live();

    // Notes cannot come yet: what an opening asks first is not answered.
    const held = await hold();
    await tab(notes).click();
    await expect(tab(notes)).toHaveAttribute('aria-selected', 'true');
    await block(plan.ids[0]!).click();
    await page.keyboard.press('End');
    await page.keyboard.type(' Typed late.');
    await expect(block(plan.ids[0]!)).toHaveText('Plan 0. Typed late.');
    await page.keyboard.press('Enter');
    await page.keyboard.type('A new line.');
    await expect(page.getByText('A new line.')).toBeVisible();
    // The router's own wait is long over.
    await page.waitForFunction(
      (from) => performance.now() - from > 600,
      await page.evaluate(() => performance.now()),
    );
    await expect(page.locator('[data-page-frame]')).toHaveCount(0);
    await expect(block(plan.ids[0]!)).toBeVisible();
    expect(held.count).toBeGreaterThan(0);

    held.answer();
    await expect(block(notes.ids[0]!)).toBeVisible();
    await expect(block(plan.ids[0]!)).toHaveCount(0);
    // The caret was in a block of Plan: these keys belong to no block.
    await page.keyboard.type('stray');
    await live();
    await expect(page.locator('[data-block-id]')).toHaveText(['Notes 0.', 'Notes 1.']);

    await tab(plan).click();
    const typed = ['Plan 0. Typed late.', 'A new line.', 'Plan 1.'];
    await expect(page.locator('[data-block-id]')).toHaveText(typed);
    // Stored, not only shown.
    await expect.poll(() => colab('page', 'read', plan.pageId, '--json')).toContain('A new line.');
    expect(await colab('page', 'read', plan.pageId, '--json')).toContain('Plan 0. Typed late.');
    const other = await colab('page', 'read', notes.pageId, '--json');
    expect(other).toContain('Notes 1.');
    for (const text of ['stray', 'Typed late.', 'A new line.']) expect(other).not.toContain(text);
  });
});

/** A first visit whose content is slow shows a ring, and the head of a page of blocks where it stays:
 * the text comes under it. Of another page the place is not known, so its head comes with it. */
for (const width of [1440, 390])
  test(`a slow first visit moves nothing when its text comes, ${width}px wide`, async () => {
    test.setTimeout(120_000);
    await withWorld(async (world) => {
      const { page, notes, article, hold } = await threeTabs(world);
      await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
      await page.setViewportSize({ width, height: 900 });
      for (const { pageId, title } of [notes, article]) {
        const held = await hold();
        const tab = page.locator(`[data-document-tab="${pageId}"]`);
        if (await tab.isVisible()) await tab.click();
        else {
          await page.getByRole('button', { name: '3 tabs', exact: true }).click();
          await page
            .getByRole('dialog', { name: '3 tabs' })
            .getByRole('button', { name: title, exact: true })
            .click();
        }
        const waiting = page.locator('[data-page-frame]');
        await expect(waiting.getByRole('status', { name: 'Opening page' })).toBeVisible();
        // The words themselves: the owner's title is a button, with room around its words.
        const place = () =>
          page.locator('.page-mobile-title h1').evaluateAll((all, title) => {
            const head = all.find((node) => node.getClientRects().length > 0)!;
            const words = document.createTreeWalker(head, NodeFilter.SHOW_TEXT);
            while (words.nextNode() && words.currentNode.textContent !== title);
            const range = document.createRange();
            range.selectNodeContents(words.currentNode);
            const { left, top } = range.getBoundingClientRect();
            return { left: Math.round(left), top: Math.round(top) };
          }, title);
        const head = waiting.locator('.page-mobile-title');
        await expect(head).toHaveCount(title === 'Notes' ? 1 : 0);
        const before = title === 'Notes' ? await place() : undefined;
        await reviewScreenshot(page, `9038-opening-${title}-${width}.png`);
        held.answer();
        await expect(waiting).toHaveCount(0);
        await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
        await reviewScreenshot(page, `9038-opened-${title}-${width}.png`);
        if (before) expect(await place(), title).toEqual(before);
        await page.unrouteAll({ behavior: 'wait' });
      }
    });
  });
