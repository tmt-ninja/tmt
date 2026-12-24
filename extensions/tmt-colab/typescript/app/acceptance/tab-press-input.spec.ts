import { execFile } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { freePort } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

/** #9038: the page on screen stays until the next one can take its place whole. What is typed in it
 * meanwhile is its own: it is stored there, and never reaches the page that comes. */
test('what is typed after a tab press stays in the page it was typed in', async () => {
  test.setTimeout(120_000);
  await withWorld(async (world) => {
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

    const page = await owner.context.newPage();
    page.setDefaultTimeout(20_000);
    const url = new URL(plan.path, door.origin);
    url.searchParams.set('tabs', `-,${notes.pageId}`);
    await page.goto(url.href);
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
    let answer = () => {};
    const answered = new Promise<void>((resolve) => (answer = resolve));
    let held = 0;
    await page.route(/\/api\/(pages|session)$/, async (route) => {
      held++;
      await answered;
      await route.continue();
    });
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
    expect(held).toBeGreaterThan(0);

    answer();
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
    await expect.poll(() => colab('page', 'read', plan.pageId)).toContain('A new line.');
    expect(await colab('page', 'read', plan.pageId)).toContain('Plan 0. Typed late.');
    const other = await colab('page', 'read', notes.pageId);
    expect(other).toContain('Notes 1.');
    for (const text of ['stray', 'Typed late.', 'A new line.']) expect(other).not.toContain(text);
  });
});
