import { copyFileSync, existsSync, readFileSync, statSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { sidePanelAtRest } from '../test/page-actions.js';
import { composeChat, freePort, openChat, run, sendChat } from './harness/ask.js';
import { boardPage, plainPicture } from './harness/board-page.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { textEnd } from './harness/structured-page.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

/** What stands on a board, and its picture for a command (#9466). */
test.afterEach(disposeActiveWorlds);

type Item = { id: string; kind: string; at?: number[]; text?: string };
type Board = { items(): { items: Item[] }; edit(change: object): void };
const items = (page: Page) =>
  page.evaluate(() =>
    ((window as unknown as { tmtBoard?: Board }).tmtBoard?.items().items ?? []).map((item) => ({
      ...item,
    })),
  );
const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true });
const openBoard = async (page: Page) => {
  await button(page, 'Whiteboard').click();
  await expect(page.getByRole('button', { name: /^(Give to agent|Add to comment)$/ })).toBeEnabled({
    timeout: 30_000,
  });
};
async function drawBox(page: Page, x: number, y: number) {
  const at = (await page.locator('.board-surface').boundingBox())!;
  await page.keyboard.press('2');
  await page.mouse.move(at.x + x, at.y + y);
  await page.mouse.down();
  await page.mouse.move(at.x + x + 120, at.y + y + 60, { steps: 6 });
  await page.mouse.up();
}

test('a comment’s board begins with its passage, and a new area is beside the old one', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = boardPage(world, door.address);
    const { context } = await pairBrowser(world, 'ann', { talk: true });
    const page = await context.newPage();
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(link);
    const passage = 'The two buttons stand close together. Where should "Forgot password" go?';
    await page.getByText(passage).click();
    await page.locator('[data-block-id] [contenteditable="true"]').first().selectText();
    await page.getByTestId('selection-ask').click();
    const compose = page.getByRole('dialog', { name: 'Annotate selection' });
    await compose.getByRole('combobox', { name: 'Message', exact: true }).fill('Which one?');
    await sidePanelAtRest(page);
    await compose.getByRole('button', { name: /^(?:Send(?: · to .+)?|Comment)$/ }).click();
    await openBoard(page);
    // The board breaks the lines of long words.
    await expect
      .poll(async () =>
        (await items(page)).map(({ kind, text }) => [kind, text?.replace(/\s+/g, ' ')]),
      )
      .toEqual([['words', passage]]);

    await drawBox(page, 200, 420);
    await expect.poll(async () => (await items(page)).length).toBe(2);
    const old = await items(page);
    const right = Math.max(...old.map(({ at }) => at![0]! + at![2]!));
    await button(page, 'New area').first().click();
    await expect
      .poll(async () => {
        // The view goes there, so a box that is drawn now stands apart from all there was.
        const now = await items(page);
        if (now.length === 2) await drawBox(page, 200, 200);
        return (await items(page)).length;
      })
      .toBe(3);
    const ids = new Set(old.map(({ id }) => id));
    const [added] = (await items(page)).filter(({ id }) => !ids.has(id));
    expect(added!.at![0]!).toBeGreaterThan(right);
    await expect(page.getByText('· 2 areas')).toBeVisible();
  });
});

test('the menu that / opens has the whiteboard of the page’s Chat', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = boardPage(world, door.address);
    const { context } = await pairBrowser(world, 'ann', { talk: true });
    const page = await context.newPage();
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(link);
    const blocks = page.locator('[data-block-id]');
    await expect(page.getByText('The two buttons stand')).toBeVisible();
    const before = await blocks.count();
    const row = page.getByRole('option', { name: /^Whiteboard/ });
    const captures = process.env.COLAB_9466_CAPTURE_DIR;
    const open = async (query: string) => {
      await page.getByText('The two buttons stand').click();
      const editor = page.locator('[contenteditable="true"]').first();
      await editor.press(textEnd);
      await editor.press('Enter');
      await page.keyboard.type('/');
      await expect(page.getByRole('option').first()).toBeVisible();
      await page.keyboard.type(query);
    };
    // A row that leaves the line as it is empties it, too.
    await open('text');
    await expect(page.getByRole('option', { name: /^Text/ })).toBeVisible();
    await page.keyboard.press('Enter');
    await expect(page.getByRole('option')).toHaveCount(0);
    await open('board');
    await expect(row).toBeVisible();
    if (captures)
      for (const width of [1440, 390])
        for (const colorScheme of ['light', 'dark'] as const) {
          await page.setViewportSize({ width, height: 900 });
          await page.emulateMedia({ colorScheme });
          await page.waitForTimeout(500);
          await page.screenshot({ path: path.join(captures, `menu-${width}-${colorScheme}.png`) });
        }
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.keyboard.press('Enter');
    await expect(page.locator('.board-surface')).toBeVisible({ timeout: 30_000 });
    // What was typed for the menu is gone, and the line is there, empty.
    await expect(blocks).toHaveCount(before + 2);
    await expect(page.getByText(/^\/(text|board)/)).toHaveCount(0);
    await drawBox(page, 200, 200);
    await expect.poll(async () => (await items(page)).length).toBe(1);
    // It is the board that the button in Chat opens.
    await page.reload();
    await expect(page.getByText('The two buttons stand')).toBeVisible();
    await openChat(page);
    await openBoard(page);
    await expect.poll(async () => (await items(page)).length).toBe(1);
    // Nor does a reload bring back what was typed for the menu.
    await expect(page.getByText(/unsaved text/)).toHaveCount(0);
    await expect(page.getByText(/^\/(text|board)/)).toHaveCount(0);
  });
});

test('a command gets the board’s picture from an open tab, whatever that tab shows', async () => {
  test.setTimeout(150_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const link = boardPage(world, door.address);
    const sol = await world.startAgent('sol');
    const colab = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], undefined, sol.pane));
    const { pageId } = colab('ls').pages[0] as { pageId: string };
    const { context } = await pairBrowser(world, 'ann', { talk: true });
    const page = await context.newPage();
    const errors: string[] = [];
    page.on('pageerror', (error) => errors.push(error.message));
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(link);
    await sendChat(page, await composeChat(page, sol, 'What do you think?'));
    await expect.poll(() => sol.received().length).toBe(1);
    await openBoard(page);
    await page.evaluate(() => {
      (window as unknown as { tmtBoard: Board }).tmtBoard.edit({
        put: [
          { id: 'login', kind: 'box', text: 'Log in', at: [100, 100, 160, 60], color: 'blue' },
          { id: 'forgot', kind: 'box', text: '忘記密碼', at: [100, 260, 160, 60] },
          { id: 'to', kind: 'arrow', from: 'login', to: 'forgot' },
        ],
      });
    });
    // A picture on the board is in it, too.
    await page.evaluate(
      async (bytes) => {
        const data = new DataTransfer();
        data.items.add(new File([new Uint8Array(bytes)], 'start.png', { type: 'image/png' }));
        document
          .querySelector('.board-surface')!
          .dispatchEvent(
            new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }),
          );
      },
      [...plainPicture(300, 200)],
    );
    const show = (...more: string[]) => colab('board', 'show', pageId, ...more);
    await expect.poll(() => show().items.length).toBe(4);

    const captures = process.env.COLAB_9466_CAPTURE_DIR;
    const ask = async (name: string) => {
      const file = path.join(world.root, `${name}.png`);
      const shown = show('--picture', file);
      expect(shown).toMatchObject({ picture: file });
      expect(shown.noPicture).toBeUndefined();
      expect(statSync(file).mode & 0o777).toBe(0o600);
      if (captures) copyFileSync(file, path.join(captures, `${name}.png`));
      // It has more than one color, so it is not an empty ground.
      const colors = await page.evaluate(
        async (bytes) => {
          const image = await createImageBitmap(new Blob([new Uint8Array(bytes)]));
          const canvas = new OffscreenCanvas(image.width, image.height);
          const context = canvas.getContext('2d')!;
          context.drawImage(image, 0, 0);
          const { data } = context.getImageData(0, 0, image.width, image.height);
          const seen = new Map<string, number>();
          for (let at = 0; at < data.length; at += 4) {
            const color = `${data[at]},${data[at + 1]},${data[at + 2]}`;
            seen.set(color, (seen.get(color) ?? 0) + 1);
          }
          return { all: seen.size, picture: seen.get('208,208,208') ?? 0, width: image.width };
        },
        [...readFileSync(file)],
      );
      expect(colors.all).toBeGreaterThan(20);
      expect(colors.width).toBeGreaterThan(200);
      return colors.picture;
    };
    // With the board open: what it shows and what is chosen there stay.
    expect(await ask('open')).toBeGreaterThan(1000);
    expect((await items(page)).length).toBe(4);
    // Closed, and in a tab that has loaded nothing of it.
    await page.reload();
    await expect(page.getByText('The two buttons stand')).toBeVisible();
    expect(await ask('closed')).toBeGreaterThan(1000);
    await expect(page.locator('.board-surface')).toHaveCount(0);
    await page.emulateMedia({ colorScheme: 'dark' });
    await ask('dark');

    // A file that is there is not replaced.
    expect(() => show('--picture', path.join(world.root, 'open.png'))).toThrow(/is there already/);
    // Without a tab there are the words, and why there is no picture.
    await page.close();
    const none = path.join(world.root, 'none.png');
    await expect
      .poll(() => show('--picture', none))
      .toMatchObject({ noPicture: expect.stringContaining('No browser has the page open') });
    expect(show('--picture', none).items.length).toBe(4);
    expect(existsSync(none)).toBe(false);
    expect(errors).toEqual([]);
  });
});
