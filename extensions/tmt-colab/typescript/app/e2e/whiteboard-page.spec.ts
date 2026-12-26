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
async function openPage(page: Page, width: number, height: number) {
  await page.setViewportSize({ width, height });
  await page.goto(fixturePage);
  await runAsk(page, 'mount', {
    attachments: true,
    board: true,
    pageTitle: 'Checkout, first idea',
  });
  await expect(button(page, 'Give to agent')).toBeEnabled();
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
      if (width < 640) {
        const chat = (await button(page, 'Chat').first().boundingBox())!;
        expect(tools.y + tools.height).toBeLessThanOrEqual(chat.y);
      }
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
    kinds: ['box'],
    head: [0x50, 0x4e, 0x47],
    pictures: 0,
    elsewhere: 'The whiteboard is not open yet.',
  });
});
