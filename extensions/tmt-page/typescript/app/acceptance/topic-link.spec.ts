import { mkdirSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { freePort, run } from './harness/ask.js';
import { pairBrowser, restartColab, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

// #9479: a topic put into another one leaves a link there and loses nothing, its menu gives it another
// agent, and its address stays the same when it is archived.
test.afterEach(disposeActiveWorlds);

const captures = process.env.COLAB_9479_CAPTURE_DIR;
/** Optional look capture: both widths and themes. */
async function capture(page: Page, name: string) {
  if (!captures) return;
  mkdirSync(captures, { recursive: true });
  for (const width of [1440, 390])
    for (const colorScheme of ['light', 'dark'] as const) {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme });
      await page.waitForTimeout(600);
      await page.screenshot({ path: path.join(captures, `${name}-${width}-${colorScheme}.png`) });
    }
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.emulateMedia({ colorScheme: 'light' });
}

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

test('a topic put into another one leaves a link there, and gets another agent', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const pageAgent = await world.startAgent('page-agent');
    const topicAgent = await world.startAgent('topic-agent');
    const { context } = await pairBrowser(world, 'topic-link', { talk: true });
    await context.grantPermissions(['clipboard-read', 'clipboard-write']);
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const made = cli('create', '--title', 'Plan', '--structured', '--no-open') as {
      pageId: string;
      path: string;
    };
    run(world, world.binaries.colab, ['set', made.pageId, '--owner', pageAgent.name]);
    const add = (type: string, words: string): string =>
      cli('block', 'insert', made.pageId, '--type', type, '--text', words).blockIds[0];
    const billing = add('heading', 'Billing');
    const inBilling = ['Invoices go out monthly.', 'Each has a number.', 'Late ones wait.'].map(
      (words) => `${billing}/${add('paragraph', words)}`,
    );
    const search = add('heading', 'Search');
    const words = add('paragraph', 'It finds words.');
    for (const topic of [billing, search]) cli('block', 'topic', made.pageId, topic);
    const start = [billing, ...inBilling, search, `${search}/${words}`];

    const page = await context.newPage();
    const errors: string[] = [];
    page.on('pageerror', (error) => errors.push(error.message));
    await page.goto(new URL(made.path, `${door.address}/`).href);
    await expect.poll(() => drawn(page)).toEqual(start);
    const block = (id: string) => page.locator(`[data-block-id="${id}"]`).first();
    const saved = (id: string) => cli('block', 'get', made.pageId, id).block;
    const place = (order: string[]) => order.filter((id) => !start.includes(id));
    /** The one new block: a line in Billing that leads to Search, and nothing else has changed. */
    const linked = async () => {
      await expect.poll(async () => (await drawn(page)).length).toBe(start.length + 1);
      const order = await drawn(page);
      const [link, ...more] = place(order);
      expect(more).toEqual([]);
      expect(order.filter((id) => id !== link)).toEqual(start);
      const [topic, id] = link!.split('/');
      expect(topic).toBe(billing);
      await expect(block(id!)).toHaveText('Search');
      await expect
        .poll(() => saved(id!).text)
        .toMatchObject({ s: 'Search', marks: [{ mark: 'block', value: search }] });
      return id!;
    };

    // Dragged by its handle over the middle of the other topic.
    await block(search).getByText('Search', { exact: true }).hover();
    const grip = (await block(search).locator('[data-grip]').first().boundingBox())!;
    const over = (await block(inBilling[1]!.split('/')[1]!).boundingBox())!;
    const x = grip.x + grip.width / 2;
    await page.mouse.move(x, grip.y + grip.height / 2);
    await page.mouse.down();
    await page.mouse.move(x, over.y + over.height / 2, { steps: 12 });
    await expect(page.locator('.tmt-block-ghost-line')).toHaveText('Link to Search');
    if (captures) await page.screenshot({ path: path.join(captures, 'link-drag.png') });
    await page.mouse.up();
    const link = await linked();
    await expect(page.getByText('this is a link to it')).toBeVisible();
    await capture(page, 'link');
    await block(link).getByRole('link', { name: 'Search' }).click();
    await expect(block(search)).toBeInViewport();
    await block(words).click();
    await page.keyboard.press('Escape');
    await page.keyboard.press('ControlOrMeta+z');
    await expect.poll(() => drawn(page)).toEqual(start);

    // Cut, and pasted after a block of the other topic.
    await block(search).getByText('Search', { exact: true }).click();
    await page.keyboard.press('Escape');
    await page.keyboard.press('ControlOrMeta+x');
    await expect.poll(() => drawn(page)).toEqual(start.slice(0, 4));
    await block(inBilling[0]!.split('/')[1]!).click();
    await page.keyboard.press('Escape');
    await page.keyboard.press('ControlOrMeta+v');
    await linked();
    expect(saved(search)).toMatchObject({ type: 'topic', parent: 'root' });
    await page.keyboard.press('ControlOrMeta+z');
    await expect.poll(() => drawn(page)).toEqual(start.slice(0, 4));
    await page.keyboard.press('ControlOrMeta+z');
    await expect.poll(() => drawn(page)).toEqual(start);

    // Another agent, and back to that of the page.
    const choose = async (name: string) => {
      await block(billing).getByText('Billing', { exact: true }).hover();
      await block(billing).getByRole('button', { name: 'Topic actions' }).click();
      await page.getByRole('menuitem', { name: 'Change agent…' }).click();
      const dialog = page.getByRole('dialog', { name: 'Agent of Billing' });
      await expect(dialog.getByRole('button', { name: topicAgent.name })).toBeVisible();
      await expect(dialog.getByRole('button', { name: pageAgent.name, exact: true })).toBeVisible();
      if (name === topicAgent.name) await capture(page, 'agent');
      await dialog.getByRole('button', { name }).click();
      await expect(dialog).toHaveCount(0);
    };
    await choose(topicAgent.name);
    await expect
      .poll(() => saved(billing).props.owner)
      .toEqual({ id: topicAgent.id, name: topicAgent.name });
    await expect(page.getByText('Agent changed')).toBeVisible();
    await choose('As the page');
    await expect.poll(() => saved(billing).props.owner).toBeUndefined();
    await block(words).click();
    await page.keyboard.press('Escape');
    await page.keyboard.press('ControlOrMeta+z');
    await expect.poll(() => saved(billing).props.owner?.id).toBe(topicAgent.id);

    // The address stays that of the topic, also when it is archived and after a restart.
    const address = `/page/T-${search.replaceAll('-', '').slice(0, 6).toUpperCase()}`;
    cli('topic', 'archive', made.pageId, search);
    const opens = async (target: string) => {
      await page.goto(new URL(target, `${door.address}/`).href);
      await expect(page.getByText('It finds words.')).toBeVisible();
      await expect.poll(() => new URL(page.url()).pathname).toBe(address);
    };
    await opens(address);
    await page.reload();
    await opens(address);
    await restartColab(world, door);
    await opens(address);
    await opens(`/page/${search}`);
    expect(errors).toEqual([]);
  });
});
