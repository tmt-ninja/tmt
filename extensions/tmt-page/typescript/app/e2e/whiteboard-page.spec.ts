import { expect, test, type Page } from '@playwright/test';
import { fixturePage, runAsk } from './ask-fixture.js';
import { capturePath } from './captures.js';

/** The page of a kept whiteboard (#9466): the board stands where another page has its blocks. */
const board = (page: Page) => page.getByRole('region', { name: 'Whiteboard' });
const button = (page: Page, name: string) => page.getByRole('button', { name, exact: true });
const kinds = (page: Page) =>
  page.evaluate(async () => {
    const { tmtBoard } = window as unknown as {
      tmtBoard?: { give(): Promise<{ structure: { items: { kind: string }[] } }> };
    };
    return tmtBoard ? (await tmtBoard.give()).structure.items.map(({ kind }) => kind) : [];
  });
async function openPage(page: Page, width: number, height: number, boardTrial = {}) {
  await page.setViewportSize({ width, height });
  await page.goto(fixturePage);
  await runAsk(page, 'mount', {
    attachments: true,
    board: true,
    boardTrial,
    pageTitle: 'Checkout, first idea',
  });
  if (!('missing' in boardTrial)) await expect(button(page, 'Give to agent')).toBeEnabled();
}
async function box(page: Page, key: string, [x, y]: readonly [number, number]) {
  const at = (await page.locator('.board-surface').boundingBox())!;
  await page.keyboard.press(key);
  await page.mouse.move(at.x + x, at.y + y);
  await page.mouse.down();
  await page.mouse.move(at.x + x + 60, at.y + y + 40);
  await page.mouse.move(at.x + x + 130, at.y + y + 80);
  await page.mouse.up();
}

for (const [width, height] of [
  [1440, 900],
  [390, 844],
] as const)
  for (const scheme of ['light', 'dark'] as const)
    test(`a kept whiteboard is its page at ${width}, ${scheme}`, async ({ page }) => {
      await page.emulateMedia({ colorScheme: scheme });
      await openPage(page, width, height);
      // It stands in the page, below the title, and nothing of the page is wider than the window.
      const title = page.getByRole('heading', { name: 'Checkout, first idea' }).first();
      await expect(title).toBeVisible();
      const [head, place] = [(await title.boundingBox())!, (await board(page).boundingBox())!];
      expect(place.y).toBeGreaterThanOrEqual(head.y + head.height);
      expect(place.x).toBeGreaterThanOrEqual(0);
      expect(place.x + place.width).toBeLessThanOrEqual(width);
      expect(place.y + place.height).toBeLessThanOrEqual(height);
      expect(place.height).toBeGreaterThan(height * 0.6);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
      // On a phone the page's own tools stand at the foot, and the drawing tools above them.
      const tools = (await page.getByRole('toolbar', { name: 'Drawing tools' }).boundingBox())!;
      expect(tools.y + tools.height).toBeLessThanOrEqual(place.y + place.height);
      const chat = (await page.locator('.tmt-side-rail').first().boundingBox())!;
      const clear =
        width < 640
          ? chat.y - (place.y + place.height) // the board ends above it
          : chat.x - (place.x + place.width);
      expect(clear).toBeGreaterThanOrEqual(8);
      expect(clear).toBeLessThanOrEqual(56);
      expect(await page.evaluate(() => document.documentElement.scrollHeight)).toBe(height);
      // It is the page, so nothing closes it.
      await expect(button(page, 'Close the whiteboard')).toHaveCount(0);
      await expect(button(page, 'Fill the page')).toHaveCount(0);
      await expect(button(page, 'Close the board')).toHaveCount(0);

      await box(page, 'r', [60, 90]);
      await box(page, 'o', [60, 230]);
      await expect.poll(() => kinds(page)).toHaveLength(2);
      await page.keyboard.press('Escape');
      await page.keyboard.press('Escape');
      await page.keyboard.press('Escape');
      await expect(board(page)).toBeVisible();
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(`whiteboard-page-${width}-${scheme}.png`) });
    });

test('its Chat gets the board, and its button leads to the one on the page', async ({ page }) => {
  await openPage(page, 1440, 900);
  await box(page, 'r', [80, 120]);
  await expect.poll(() => kinds(page)).toEqual(['box']);
  await button(page, 'Give to agent').click();
  // A thing that was just drawn is selected, so it asks which part is meant.
  await button(page, 'Whole board').click();
  const waiting = page.getByTestId('attachment-chip').filter({ visible: true });
  await expect(waiting).toHaveCount(1);
  await expect(page.getByRole('button', { name: /^Preview whiteboard-/ })).toHaveCount(0);
  const [place, chat] = await Promise.all([
    board(page).boundingBox(),
    page.getByRole('complementary', { name: 'Page panel' }).boundingBox(),
  ]);
  expect(place!.x + place!.width).toBeLessThanOrEqual(chat!.x);
  if (process.env.COLAB_CAPTURE_DIR)
    await page.screenshot({ path: capturePath('whiteboard-page-chat.png') });
  await button(page, 'Whiteboard').click();
  await expect(board(page)).toHaveCount(1);
  await expect.poll(() => kinds(page)).toEqual(['box']);
});

test('an export gets what is on it, and nothing for another page', async ({ page }) => {
  await openPage(page, 1440, 900);
  await box(page, 'r', [80, 120]);
  await expect.poll(() => kinds(page)).toEqual(['box']);
  const copy = await runAsk(page, 'exportedBoard');
  expect(copy).toEqual({
    middle: [255, 255, 255],
    kinds: ['box'],
    head: [0x50, 0x4e, 0x47],
    pictures: 0,
    elsewhere: 'The whiteboard is not open yet.',
  });
});

test('the picture in an export waits for what is on the board', async ({ page }) => {
  // The page opened a moment ago, and its picture is still being read.
  await openPage(page, 1440, 900, { red: true, hold: 'read' });
  expect(await runAsk(page, 'exportedWhileHeld')).toMatchObject({
    early: false,
    kinds: ['picture'],
    middle: [255, 0, 0],
    pictures: 1,
  });
  // A picture was added a moment ago, and it is still being stored.
  await openPage(page, 1440, 900, { hold: 'add' });
  await page.evaluate(async () => {
    const canvas = new OffscreenCanvas(200, 100);
    const context = canvas.getContext('2d')!;
    context.fillStyle = '#0000ff';
    context.fillRect(0, 0, 200, 100);
    const { tmtBoard } = window as unknown as {
      tmtBoard: { picture(file: Blob, name: string, size: [number, number]): Promise<void> };
    };
    await tmtBoard.picture(await canvas.convertToBlob(), 'blue.png', [200, 100]);
  });
  await expect.poll(() => kinds(page)).toEqual(['picture']);
  const copy = (await runAsk(page, 'exportedWhileHeld')) as { middle: number[] };
  expect(copy).toMatchObject({ early: false, kinds: ['picture'], pictures: 1 });
  expect(copy.middle[2]).toBeGreaterThan(200);
  expect(copy.middle[0]).toBeLessThan(60);
});

test('on a phone the button in Chat leads back to the board', async ({ page }) => {
  await openPage(page, 390, 844);
  const chat = page.locator('.discussion-region [contenteditable=true]').first();
  await button(page, 'Chat').first().click();
  await expect(chat).toBeVisible();
  const back = async () => {
    await button(page, 'Whiteboard').click();
    await expect(chat).toBeHidden();
    // The board has the keys: this one picks its box.
    await expect(page.locator('.excalidraw-container')).toBeFocused();
    await box(page, 'r', [60, 90]);
  };
  await back();
  await expect.poll(() => kinds(page)).toEqual(['box']);
  await button(page, 'Give to agent').click();
  await button(page, 'Whole board').click();
  await expect(page.getByTestId('attachment-chip').filter({ visible: true })).toHaveCount(1);
  await back();
  await expect.poll(() => kinds(page)).toEqual(['box', 'box']);
});

test('a board that is not there says so, and nobody waits for it', async ({ page }) => {
  await page.clock.install();
  await openPage(page, 1440, 900, { missing: true });
  const said = board(page).getByText('The whiteboard of this page is not there.');
  await expect(said).toBeVisible();
  await page.clock.runFor(5000);
  await expect(page.getByText('Waiting for the connection')).toHaveCount(0);
  await expect(said).toBeVisible();
  // It stays, as nothing else would say why the page is empty.
  await expect(button(page, 'Dismiss')).toHaveCount(0);
  if (process.env.COLAB_CAPTURE_DIR)
    await page.screenshot({ path: capturePath('whiteboard-page-missing.png') });
});

test('the page never shows itself as one of blocks first', async ({ page }) => {
  await page.addInitScript(() => {
    const seen: string[] = [];
    Object.assign(window, { seenLayouts: seen });
    new MutationObserver((records) => {
      // What came and went before this ran is only among the removed ones.
      for (const { addedNodes, removedNodes } of records)
        for (const node of [...addedNodes, ...removedNodes])
          if (node instanceof Element)
            for (const name of ['structured-layout', 'board-page'])
              if (node.matches(`.${name}`) || node.querySelector(`.${name}`)) seen.push(name);
    }).observe(document, { childList: true, subtree: true });
  });
  await openPage(page, 1440, 900);
  const seen = await page.evaluate(
    () => (window as unknown as { seenLayouts: string[] }).seenLayouts,
  );
  expect(seen).toContain('board-page');
  expect(seen).not.toContain('structured-layout');
});

test('what an agent draws on it is there at once, and one press takes it back', async ({
  page,
}) => {
  await openPage(page, 1440, 900);
  await box(page, 'r', [80, 120]);
  await expect.poll(() => kinds(page)).toEqual(['box']);
  await runAsk(page, 'agentDraws', {
    by: 'planner',
    items: [
      { id: 'a', kind: 'box', text: 'Log in', at: [520, 80, 150, 58], color: 'blue', order: 'aA' },
      { id: 'b', kind: 'note', text: 'Asks first', at: [520, 200, 150, 90], order: 'aB' },
    ],
  });
  const note = page.getByText('planner added 2 things');
  await expect(note).toBeVisible();
  // The board is in sight, so the button in Chat does not call for it.
  await page.getByRole('button', { name: /^Chat/ }).first().click();
  await expect(button(page, 'Whiteboard')).toBeVisible();
  await button(page, 'Undo what planner added').click();
  await expect.poll(() => kinds(page)).toEqual(['box']);
  await expect(note).toHaveCount(0);
});

test('a board whose code does not come says so in its page, with nothing to close', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await page.goto(fixturePage);
  await page.route(/\/dock-[^/]*\.js$/, (route) => route.abort());
  await runAsk(page, 'mount', { board: true, pageTitle: 'Checkout, first idea' });
  const said = page.getByRole('alert').filter({ hasText: 'The whiteboard could not be shown.' });
  await expect(said).toContainText('Reload the page.');
  await expect(said.getByRole('button')).toHaveText(['Reload']);
  // It stands where the board would, so the page's own tools are free.
  const title = page.getByRole('heading', { name: 'Checkout, first idea' }).first();
  const [head, notice] = [(await title.boundingBox())!, (await said.boundingBox())!];
  expect(notice.y).toBeGreaterThanOrEqual(head.y + head.height);
  expect(notice.y + notice.height).toBeLessThan(400);
  await page.getByRole('button', { name: /^Chat/ }).first().click();
  await expect(page.getByRole('complementary', { name: 'Page panel' })).toBeVisible();
});
