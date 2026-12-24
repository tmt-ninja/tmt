import { expect, test, type Page } from '@playwright/test';
import { fixturePage } from './ask-fixture.js';

/** Arrow keys over blocks (#9057), with real key presses on a page that has every kind of block. */

async function mount(page: Page, content = 'keys') {
  await page.goto(fixturePage);
  await page.evaluate(async (content) => {
    const path = '/test/structured-page-browser.tsx';
    (await import(path)).mount(content);
  }, content);
}
const block = (page: Page, id: string) => page.locator(`[data-block-id="${id}"]`);

/** Where the caret is: the block (or `row.column`), its offset and x; or the selected blocks. */
const where = (page: Page) =>
  page.evaluate(() => {
    const active = document.activeElement;
    const selected = [...document.querySelectorAll<HTMLElement>('[data-block-id][data-selected]')];
    const editor = active?.closest('[contenteditable="true"]');
    if (!editor) return { blocks: selected.map((one) => one.dataset.blockId) };
    const cell = editor.closest<HTMLElement>('[data-cell-row]')?.dataset;
    const selection = getSelection()!;
    const before = document.createRange();
    before.setStart(editor, 0);
    before.setEnd(selection.focusNode!, selection.focusOffset);
    const at = document.createRange();
    at.setStart(selection.focusNode!, selection.focusOffset);
    const box = [...at.getClientRects()].at(-1);
    return {
      id: cell
        ? `${cell.cellRow}.${cell.cellColumn}`
        : editor.closest<HTMLElement>('[data-block-id]')!.dataset.blockId,
      at: before.toString().length,
      ...(box && { x: box.left, y: box.top }),
    };
  });
const press = async (page: Page, key: string, times = 1) => {
  for (let n = 0; n < times; n++) await page.keyboard.press(key);
};
const at = (page: Page) => where(page).then((now) => ('blocks' in now ? now.blocks : now.id));

for (const width of [1440, 390])
  test.describe(`at ${width}`, () => {
    test.use({ viewport: { width, height: 844 } });

    test('Down visits every line and block, and Up the same way back', async ({ page }) => {
      await mount(page);
      await block(page, 'title').click({ position: { x: 60, y: 12 } });
      const way: unknown[] = [await at(page)];
      let last = '';
      for (let n = 0; n < 60 && way.at(-1) !== 'end'; n++) {
        await press(page, 'ArrowDown');
        const now = JSON.stringify(await where(page));
        expect(now, 'each press moves').not.toBe(last);
        last = now;
        const id = await at(page);
        if (JSON.stringify(id) !== JSON.stringify(way.at(-1))) way.push(id);
      }
      const stops = [
        'title',
        'wrapped',
        'han',
        'short',
        'blank',
        'blank2',
        'item',
        'task',
        'inside',
        'row1.a',
        'row2.a',
        'code',
        ['line'],
        'end',
      ];
      expect(way).toEqual(stops);
      const back: unknown[] = ['end'];
      for (let n = 0; n < 60 && back.at(-1) !== 'title'; n++) {
        await press(page, 'ArrowUp');
        const id = await at(page);
        if (JSON.stringify(id) !== JSON.stringify(back.at(-1))) back.push(id);
      }
      expect(back).toEqual([...stops].reverse());
    });

    test('the caret keeps its x over short and empty blocks', async ({ page }) => {
      await mount(page);
      const box = (await block(page, 'han').boundingBox())!;
      await page.mouse.click(box.x + 160, box.y + 14);
      const start = await where(page);
      if (!('x' in start) || start.x === undefined) throw new Error('no caret');
      for (let n = 0; n < 40 && (await at(page)) !== 'task'; n++) await press(page, 'ArrowDown');
      const there = await where(page);
      expect(Math.abs((there as { x: number }).x - start.x)).toBeLessThan(9);
      // A move to the side sets a new x.
      await press(page, 'ArrowLeft', 5);
      const left = (await where(page)) as { x: number };
      await press(page, 'ArrowUp');
      expect(Math.abs(((await where(page)) as { x: number }).x - left.x)).toBeLessThan(9);
    });
  });

test('Left and Right leave a text at its ends', async ({ page }) => {
  await mount(page);
  await block(page, 'short').click();
  await press(page, 'ArrowRight', 3);
  expect(await where(page)).toMatchObject({ id: 'blank', at: 0 });
  await press(page, 'ArrowRight', 2);
  expect(await where(page)).toMatchObject({ id: 'item', at: 0 });
  await press(page, 'ArrowLeft', 3);
  expect(await where(page)).toMatchObject({ id: 'short', at: 2 });
});

test('a table is walked by row and column', async ({ page }) => {
  await mount(page);
  await page.getByText('two', { exact: true }).click();
  await press(page, 'ArrowDown');
  expect(await at(page)).toBe('row2.b');
  await press(page, 'ArrowDown');
  expect(await at(page)).toBe('code');
  await press(page, 'ArrowUp');
  expect(await at(page)).toBe('row2.a');
  await press(page, 'ArrowRight', 6);
  expect(await at(page)).toBe('row2.b');
});

test('Up at the top of the page and Down at its end stay', async ({ page }) => {
  await mount(page);
  await block(page, 'title').click();
  await press(page, 'ArrowUp', 2);
  expect(await where(page)).toMatchObject({ id: 'title', at: 0 });
  await block(page, 'end').click();
  await press(page, 'ArrowDown', 2);
  expect(await where(page)).toMatchObject({ id: 'end', at: 14 });
});

test('a click on a block without text selects it, and the arrows go on', async ({ page }) => {
  await mount(page);
  await block(page, 'line').click();
  expect(await at(page)).toEqual(['line']);
  await press(page, 'ArrowDown');
  expect(await at(page)).toBe('end');
  await press(page, 'ArrowUp', 2);
  expect(await at(page)).toBe('code');
});

test('letters being composed keep the arrow keys', async ({ page }) => {
  await mount(page);
  await block(page, 'short').click();
  const ime = await page.context().newCDPSession(page);
  await ime.send('Input.imeSetComposition', { text: 'ㄓㄨ', selectionStart: 2, selectionEnd: 2 });
  for (const key of ['ArrowDown', 'ArrowUp', 'ArrowLeft', 'ArrowRight']) {
    const init = { key, code: key, windowsVirtualKeyCode: 229 };
    await ime.send('Input.dispatchKeyEvent', { type: 'rawKeyDown', ...init });
    await ime.send('Input.dispatchKeyEvent', { type: 'keyUp', ...init });
    expect(await at(page)).toBe('short');
  }
  await ime.send('Input.insertText', { text: '中' });
  await expect(block(page, 'short')).toHaveText('Hi中');
});

test('the caret walks 200 blocks and stays in sight', async ({ page }) => {
  await mount(page, 'long');
  await block(page, 'p0').click();
  for (let n = 1; n < 200; n++) {
    await page.keyboard.down('ArrowDown');
    if (n % 20 === 0) {
      expect(await at(page)).toBe(`p${n}`);
      await expect(block(page, `p${n}`)).toBeInViewport({ ratio: 1 });
    }
  }
  await page.keyboard.up('ArrowDown');
  expect(await at(page)).toBe('p199');
});
