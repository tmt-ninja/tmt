import { expect, test, type Page } from '@playwright/test';
import { text } from '../src/strings.js';
import { pairBrowser, restartColab, startDoor } from './harness/browser.js';
import { expectLive, freePort, revokeMachine, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';

test.afterEach(disposeActiveWorlds);

/** Two structured pages, and one window with both as tabs, the first one open. */
async function twoTabs(world: AcceptanceWorld, name: string) {
  const door = await startDoor(world, await freePort());
  const browser = await pairBrowser(world, name);
  const colab = (args: string[]) =>
    JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
  const add = (id: string, words: string): string =>
    colab(['block', 'insert', id, '--type', 'paragraph', '--text', words]).blockIds[0];
  const make = (title: string) => {
    const { pageId, path } = colab(['page', 'create', '--title', title, '--no-open']);
    return { id: pageId as string, path: path as string, block: add(pageId, `${title} text`) };
  };
  const [plan, notes] = [make('Plan'), make('Notes')];
  const page = await browser.context.newPage();
  await page.setViewportSize({ width: 1440, height: 900 });
  const url = new URL(plan.path, door.origin);
  url.searchParams.set('tabs', `-,${notes.id}`);
  await page.goto(url.href);
  const block = (id: string) => page.locator(`[data-block-id="${id}"]`);
  const press = (id: string) => page.locator(`[data-document-tab="${id}"]`).click();
  const show = async (to: typeof plan) => {
    await press(to.id);
    await expect(block(to.block)).toBeVisible();
    await expectLive(page);
  };
  await expect(block(plan.block)).toBeVisible();
  await expectLive(page);
  return { door, browser, colab, add, plan, notes, page, block, show };
}
const type = async (page: Page, block: string, words: string) => {
  await page.locator(`[data-block-id="${block}"]`).click();
  await page.keyboard.press(process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End');
  await page.keyboard.type(words);
};

// #9038: the serve restarts while one page is open and the other is kept.
test('a kept page goes on after the serve was restarted', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const { door, colab, add, plan, notes, page, block, show } = await twoTabs(world, 'restarted');
    await show(notes);
    await show(plan);
    await show(notes);
    await restartColab(world, door);
    await expectLive(page, 30_000);
    const late = add(plan.id, 'Added after the restart');
    await show(plan);
    await expect(block(late)).toHaveText('Added after the restart');
    for (const { id, block: words } of [plan, notes]) {
      if (id === notes.id) await show(notes);
      await type(page, words, ' and more');
      await expect
        .poll(() => colab(['block', 'get', id, words]).block.base, { timeout: 30_000 })
        .toMatch(/ text and more$/);
    }
  });
});

// #9038: what a window kept grants nothing. The device lost its access while the page was hidden.
test('a kept page is not shown to a device that was removed meanwhile', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const { browser, plan, notes, page, block, show } = await twoTabs(world, 'removed');
    const address = () => new URL(page.url()).pathname;
    const planAddress = address();
    await show(notes);
    expect(address()).not.toBe(planAddress);
    revokeMachine(world, browser);
    await expect(page.locator('.tmt-ui-notice')).toContainText(text.failurePairingRemoved, {
      timeout: 90_000,
    });
    // No tab leads there any more, and the browser's Back opens nothing of it either (#8762).
    await expect(page.locator('[data-document-tab]')).toHaveCount(0);
    await expect(block(notes.block)).toHaveCount(0);
    await page.goBack();
    await expect.poll(address).toBe(planAddress);
    await expect(page.locator('.tmt-ui-notice')).toContainText(text.failurePairingRemoved);
    await expect(block(plan.block)).toHaveCount(0);
  });
});

// #9038: a rename names the page's revision, so it fails when a return is not where the serve is.
test('ten returns with changes in between are each at the page of the serve', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const { colab, add, plan, notes, page, block, show } = await twoTabs(world, 'ten-returns');
    for (let turn = 1; turn <= 10; turn++) {
      await show(notes);
      // On two of the ways the serve combines the page's changes as well.
      let last = '';
      for (let n = 0; n < (turn % 4 === 0 ? 55 : 1); n++) last = add(plan.id, `Way ${turn}, ${n}`);
      await show(plan);
      await expect(block(last)).toBeVisible();
      const title = `Plan ${turn}`;
      const row = page.locator('.page-mobile-title:visible');
      await row.getByRole('button', { name: /^Plan( \d+)?$/ }).click();
      const field = row.getByRole('textbox', { name: 'Page title' });
      await field.fill(title);
      await field.press('Enter');
      await expect.poll(() => colab(['show', plan.id]).page.title, { timeout: 15_000 }).toBe(title);
    }
  });
});
