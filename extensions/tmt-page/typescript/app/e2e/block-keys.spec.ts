import { expect, test, type Page } from '@playwright/test';
import { fixturePage } from './ask-fixture.js';
import { reviewScreenshot } from './captures.js';
import { servePageRuntime } from './page-runtime.js';

/** Arrow keys over blocks (#9057), with real key presses on a page that has every kind of block. */

async function mount(page: Page, content = 'keys', options = {}) {
  await page.goto(fixturePage);
  await page.evaluate(
    async ([content, options]) => {
      const path = '/test/structured-page-browser.tsx';
      (await import(path)).mount(content, options);
    },
    [content, options] as const,
  );
}
const block = (page: Page, id: string) => page.locator(`[data-block-id="${id}"]`);

/** Where the caret is: the block (or `row.column`), its offset and x; or the selected blocks. */
const where = (page: Page) =>
  page.evaluate(() => {
    const active = document.activeElement;
    const selected = [...document.querySelectorAll<HTMLElement>('[data-block-id][data-selected]')];
    const editor = active?.closest('[contenteditable="true"]');
    // The editor that waits for typing over selected blocks is not a caret (#9186).
    if (!editor || editor.closest('[data-waiting]'))
      return { blocks: selected.map((one) => one.dataset.blockId) };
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
  await press(page, 'ArrowRight');
  expect(await where(page)).toMatchObject({ id: 'blank', at: 0 });
  await press(page, 'ArrowRight', 2);
  expect(await where(page)).toMatchObject({ id: 'item', at: 0 });
  await press(page, 'ArrowLeft', 3);
  expect(await where(page)).toMatchObject({ id: 'short', at: 2 });
});

test('the word keys go on at the end of a text, and stay in it with Shift', async ({ page }) => {
  const word = process.platform === 'darwin' ? 'Alt' : 'Control';
  await mount(page);
  await block(page, 'blank').click();
  await press(page, `${word}+ArrowRight`);
  expect(await at(page)).toBe('blank2');
  await press(page, `${word}+ArrowLeft`, 2);
  expect(await at(page)).toBe('short');
  await press(page, `${word}+ArrowLeft`);
  expect(await at(page), 'a word inside the text').toBe('short');
  await press(page, `${word}+Shift+ArrowLeft`, 3);
  expect(await at(page)).toBe('short');
});

test('a table is walked by row and column', async ({ page }) => {
  await mount(page);
  await page.getByText('two', { exact: true }).click();
  await press(page, 'ArrowDown');
  expect(await at(page)).toBe('row2.b');
  await press(page, 'ArrowDown');
  expect(await at(page)).toBe('code');
  await press(page, 'ArrowUp');
  expect(await at(page), 'the column under the caret').toBe('row2.b');
  for (let n = 0; n < 5 && (await at(page)) === 'row2.b'; n++) await press(page, 'ArrowLeft');
  expect(await where(page)).toMatchObject({ id: 'row2.a', at: 5 });
});

test('Up at the top of the page and Down at its end stay', async ({ page }) => {
  await mount(page, 'long');
  await block(page, 'p0').click();
  await press(page, 'ArrowUp', 2);
  expect(await where(page)).toMatchObject({ id: 'p0', at: 0 });
  await block(page, 'p199').click();
  await press(page, 'ArrowDown', 2);
  expect(await where(page)).toMatchObject({ id: 'p199', at: 28 });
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

test('a held key walks a page of 200 blocks and the caret stays in sight', async ({ page }) => {
  // Eighty keys on a development build of a long page: the whole walk, not one step, needs the time.
  test.slow();
  await mount(page, 'long');
  await block(page, 'p0').click();
  for (let n = 1; n <= 80; n++) {
    await page.keyboard.down('ArrowDown');
    if (n % 20 === 0) {
      expect(await at(page)).toBe(`p${n}`);
      await expect(block(page, `p${n}`)).toBeInViewport({ ratio: 1 });
    }
  }
  await page.keyboard.up('ArrowDown');
  expect(await at(page)).toBe('p80');
});

const drawn = (page: Page, selector = '') =>
  page
    .locator(`[data-block-id]${selector}`)
    .evaluateAll((all) => all.map((one) => (one as HTMLElement).dataset.blockId));

const committedOrder = (page: Page) => page.evaluate(() => window.serveOrder());

for (const width of [1440, 390])
  for (const colorScheme of ['light', 'dark'] as const)
    test(`move three selected blocks by one place at ${width} in ${colorScheme} (#9139)`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 844 });
      await page.emulateMedia({ colorScheme });
      await mount(page, 'lists');
      const selected = ['scope', 'links', 'notes'];
      await block(page, 'scope').click();
      const before = await committedOrder(page);
      expect(before.slice(0, 5)).toEqual(['bullets', ...selected, 'todos']);
      await press(page, 'Escape');
      await press(page, 'Shift+ArrowDown', 2);
      expect(await drawn(page, '[data-selected]')).toEqual(selected);
      await page.mouse.move(1, 1);
      for (const direction of ['Down', 'Up']) {
        const moved =
          direction === 'Down'
            ? ['bullets', 'todos', ...selected, ...before.slice(5)]
            : [...selected, 'bullets', ...before.slice(4)];
        await press(page, `Alt+Shift+Arrow${direction}`);
        await expect.poll(() => committedOrder(page)).toEqual(moved);
        expect(await drawn(page)).toEqual(moved);
        expect(await drawn(page, '[data-selected]')).toEqual(selected);
        await reviewScreenshot(page, `move-selection-${width}-${colorScheme}-${direction}.png`);
        await press(page, 'ControlOrMeta+z');
        await expect.poll(() => committedOrder(page)).toEqual(before);
        expect(await drawn(page)).toEqual(before);
        expect(await drawn(page, '[data-selected]')).toEqual(selected);
      }
      expect(await page.evaluate(() => window.attempts)).toHaveLength(4);
    });

test('opening a menu within a selection marks and moves only its own block (#9139)', async ({
  page,
}) => {
  await mount(page, 'lists');
  await block(page, 'scope').click();
  await press(page, 'Escape');
  await press(page, 'Shift+ArrowDown', 2);
  expect(await drawn(page, '[data-selected]')).toEqual(['scope', 'links', 'notes']);
  const before = await committedOrder(page);
  await block(page, 'links').hover();
  await block(page, 'links').getByRole('button', { name: 'Block actions' }).click();
  const up = page.getByRole('menuitem', { name: /Move up/ });
  await expect(up).toBeVisible();
  expect(await drawn(page, '[data-selected]')).toEqual(['links']);
  await up.click();
  await expect
    .poll(() => committedOrder(page))
    .toEqual(['bullets', 'links', 'scope', ...before.slice(3)]);
  expect(await drawn(page, '[data-selected]')).toEqual(['links']);
});

test('Alt+Shift+Up keeps a backward selection and the page edge takes no Undo step (#9139)', async ({
  page,
}) => {
  await mount(page, 'lists');
  await block(page, 'notes').click();
  await press(page, 'Escape');
  await press(page, 'Shift+ArrowUp', 2);
  const before = await committedOrder(page);
  const selected = ['scope', 'links', 'notes'];
  expect(await drawn(page, '[data-selected]')).toEqual(selected);
  await press(page, 'Alt+Shift+ArrowUp');
  await expect
    .poll(() => committedOrder(page))
    .toEqual([...selected, 'bullets', ...before.slice(4)]);
  expect(await drawn(page, '[data-selected]')).toEqual(selected);
  await press(page, 'Alt+Shift+ArrowUp');
  expect(await drawn(page, '[data-selected]')).toEqual(selected);
  await press(page, 'ControlOrMeta+z');
  await expect.poll(() => committedOrder(page)).toEqual(before);
  expect(await page.evaluate(() => window.attempts)).toHaveLength(2);
  await press(page, 'Shift+ArrowDown');
  expect(await drawn(page, '[data-selected]')).toEqual(['links', 'notes']);
});

test('a selection reaching out of a card moves the whole card with it (#9139)', async ({
  page,
}) => {
  await mount(page);
  await block(page, 'inside').click();
  await press(page, 'Escape');
  await press(page, 'Shift+ArrowDown');
  const before = await committedOrder(page);
  const first = before.indexOf('task');
  expect(before.slice(first, first + 3)).toEqual(['task', 'card', 'closed']);
  await press(page, 'Alt+Shift+ArrowUp');
  await expect
    .poll(() => committedOrder(page))
    .toEqual([...before.slice(0, first), 'card', 'closed', 'task', ...before.slice(first + 3)]);
  await expect(block(page, 'card').locator('[data-block-id="inside"]')).toBeVisible();
  expect(await drawn(page, '[data-selected]')).toEqual(['inside', 'closed']);
  await press(page, 'ControlOrMeta+z');
  await expect.poll(() => committedOrder(page)).toEqual(before);
});

test('a visitor can move a question with its neighbor and undo once (#9139)', async ({ page }) => {
  await mount(page, 'keys', { guest: true });
  await block(page, 'end').click();
  await press(page, 'Escape');
  await press(page, 'Shift+ArrowDown');
  const before = await committedOrder(page);
  expect(before.slice(-3)).toEqual(['line', 'end', 'ask']);
  await press(page, 'Alt+Shift+ArrowDown');
  expect(await page.evaluate(() => window.attempts)).toHaveLength(0);
  await press(page, 'Alt+Shift+ArrowUp');
  await expect
    .poll(() => committedOrder(page))
    .toEqual([...before.slice(0, -3), 'end', 'ask', 'line']);
  expect(await drawn(page, '[data-selected]')).toEqual(['end', 'ask']);
  await press(page, 'ControlOrMeta+z');
  await expect.poll(() => committedOrder(page)).toEqual(before);
  expect(await page.evaluate(() => window.attempts)).toHaveLength(2);
});

const center = async (page: Page, id: string, dx = 40) => {
  const box = (await block(page, id).boundingBox())!;
  return { x: box.x + dx, y: box.y + box.height / 2 };
};
const drag = async (page: Page, from: string, to: string) => {
  const start = await center(page, from);
  const end = await center(page, to);
  await page.mouse.move(start.x, start.y);
  await page.mouse.down();
  await page.mouse.move(end.x, end.y, { steps: 12 });
};

test('Shift and an arrow past the first text select whole blocks, and give them back', async ({
  page,
}) => {
  await mount(page);
  await block(page, 'short').click();
  await press(page, 'Shift+ArrowLeft');
  expect(await page.evaluate(() => getSelection()!.toString()), 'letters inside').toBe('i');
  await press(page, 'Shift+ArrowDown');
  expect(await at(page)).toEqual(['short', 'blank']);
  expect(await page.evaluate(() => getSelection()!.toString()), 'no letters any more').toBe('');
  await press(page, 'Shift+ArrowDown', 2);
  expect(await at(page)).toEqual(['short', 'blank', 'blank2', 'item']);
  await press(page, 'Shift+ArrowUp', 4);
  expect(await at(page)).toEqual(['han', 'short']);
  await press(page, 'Escape');
  await block(page, 'item').click();
  await press(page, 'Shift+ArrowRight');
  expect(await at(page)).toEqual(['item', 'task']);
  await page.getByText('one', { exact: true }).click();
  await press(page, 'Shift+ArrowUp');
  expect(await at(page), 'a cell goes to its table first').toEqual(['table']);
  await press(page, 'ControlOrMeta+a');
  expect(await at(page)).toEqual(await drawn(page));
});

test('Shift+click selects from the text the person is in', async ({ page }) => {
  await mount(page);
  await block(page, 'short').click();
  await block(page, 'task').click({ modifiers: ['Shift'], position: { x: 60, y: 10 } });
  expect(await at(page)).toEqual(['short', 'blank', 'blank2', 'item', 'task']);
  await block(page, 'title').click({ modifiers: ['Shift'], position: { x: 40, y: 10 } });
  expect(await at(page)).toEqual(['title', 'wrapped', 'han', 'short']);
});

for (const editing of [false, true])
  test(`a drag into another block selects both${editing ? ', from a text being edited' : ''}`, async ({
    page,
  }) => {
    await mount(page);
    if (editing) await block(page, 'short').click({ position: { x: 40, y: 10 } });
    await drag(page, 'short', 'task');
    const blocks = ['short', 'blank', 'blank2', 'item', 'task'];
    expect(await at(page), 'while the button is down').toEqual(blocks);
    expect(await page.evaluate(() => getSelection()!.toString())).toBe('');
    await page.mouse.up();
    expect(await at(page), 'after it').toEqual(blocks);
    await press(page, 'Shift+ArrowUp');
    expect(await at(page)).toEqual(blocks.slice(0, -1));
    // Inside one block the letters are the browser's.
    await drag(page, 'title', 'title');
    await page.mouse.move((await center(page, 'title', 90)).x, (await center(page, 'title')).y);
    await page.mouse.up();
    expect(await page.evaluate(() => getSelection()!.toString())).not.toBe('');
  });

test('marked letters and selected blocks take turns', async ({ page }) => {
  await mount(page);
  const before = await drawn(page);
  const letters = () => page.evaluate(() => getSelection()!.toString());
  await drag(page, 'short', 'item');
  await page.mouse.up();
  expect(await at(page)).toHaveLength(4);
  const title = await center(page, 'title');
  await page.mouse.move(title.x, title.y);
  await page.mouse.down();
  await page.mouse.move(title.x + 60, title.y, { steps: 6 });
  await page.mouse.up();
  expect(await letters()).not.toBe('');
  await expect.poll(() => at(page)).toEqual([]);
  for (const key of ['Delete', 'x']) await press(page, key);
  expect(await drawn(page)).toEqual(before);
  await drag(page, 'short', 'item');
  await page.mouse.up();
  expect(await at(page)).toHaveLength(4);
  expect(await letters()).toBe('');
});

for (const width of [1440, 390])
  test(`a drag from beside the text or between two blocks selects blocks at ${width}`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 844 });
    await mount(page);
    const box = async (id: string) => (await block(page, id).boundingBox())!;
    const [short, task, wrapped, han] = await Promise.all(
      ['short', 'task', 'wrapped', 'han'].map(box),
    );
    const end = { x: task!.x + 40, y: task!.y + task!.height / 2 };
    const starts = {
      left: { x: 3, y: short!.y + short!.height / 2 },
      right: { x: width - 20, y: short!.y + short!.height / 2 },
    };
    for (const [name, start] of Object.entries(starts)) {
      await page.mouse.move(start.x, start.y);
      await page.mouse.down();
      await page.mouse.move(end.x, end.y, { steps: 12 });
      await page.mouse.up();
      expect(await at(page), name).toEqual(['short', 'blank', 'blank2', 'item', 'task']);
      expect(await page.evaluate(() => getSelection()!.toString()), name).toBe('');
      await press(page, 'Shift+ArrowUp');
      expect(await at(page), 'the keys go on').toHaveLength(4);
    }
    // In the space under one block, down into the next ones.
    await page.mouse.move(wrapped!.x + 80, (wrapped!.y + wrapped!.height + han!.y) / 2);
    await page.mouse.down();
    await page.mouse.move(end.x, end.y, { steps: 12 });
    await page.mouse.up();
    expect(await at(page)).toEqual(['han', 'short', 'blank', 'blank2', 'item', 'task']);
    // A click beside the text is no drag.
    await page.mouse.click(3, short!.y + 4);
    expect(await page.locator('[data-selecting]').count()).toBe(0);
  });

test('after Escape the arrows and Enter go on from where the keys were', async ({ page }) => {
  await mount(page);
  await block(page, 'short').click();
  await press(page, 'Shift+ArrowDown', 3);
  await press(page, 'Escape');
  expect(await at(page)).toEqual(['item']);
  await press(page, 'Escape');
  expect(await at(page)).toEqual([]);
  await press(page, 'Delete');
  await press(page, 'ArrowDown');
  expect(await at(page)).toEqual(['task']);
  await press(page, 'Escape');
  await press(page, 'Enter');
  expect(await at(page)).toBe('task');
});

test('a drag resting at the window edge scrolls on', async ({ page }) => {
  await mount(page, 'long');
  await drag(page, 'p2', 'p5');
  await page.mouse.move(400, page.viewportSize()!.height - 6);
  await expect(block(page, 'p60')).toHaveAttribute('data-selected');
  // Beside the text, and under the pointer's height all the same.
  await page.mouse.move(2, page.viewportSize()!.height - 6);
  await expect(block(page, 'p120')).toHaveAttribute('data-selected');
  await page.mouse.up();
  expect((await where(page)) as { blocks: string[] }).toMatchObject({
    blocks: expect.arrayContaining(['p2', 'p60']),
  });
});

test.describe('with the clipboard', () => {
  test.use({ permissions: ['clipboard-read', 'clipboard-write'] });

  test('a paragraph longer than a block takes the place of selected blocks in parts', async ({
    page,
  }) => {
    await mount(page);
    const before = await drawn(page);
    const text = 'One more sentence. '.repeat(4000).trim();
    await page.evaluate((text) => navigator.clipboard.writeText(text), text);
    await block(page, 'item').click();
    await press(page, 'Shift+ArrowRight');
    await press(page, 'ControlOrMeta+v');
    await expect.poll(() => at(page)).not.toEqual(['item', 'task']);
    const now = await drawn(page);
    const made = now.filter((id) => !before.includes(id));
    expect(made).toHaveLength(2);
    expect(now).toHaveLength(before.length);
    await expect
      .poll(() => page.evaluate((ids) => ids.map((id) => window.serveText(id!)).join(''), made))
      .toBe(text);
    await press(page, 'ControlOrMeta+z');
    await expect.poll(() => drawn(page)).toEqual(before);
  });

  test('copy and paste of selected blocks keeps their kinds; cut is one undo', async ({ page }) => {
    await mount(page);
    const before = await drawn(page);
    await block(page, 'item').click();
    await press(page, 'Shift+ArrowRight');
    await press(page, 'ControlOrMeta+c');
    expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(
      'An item of a list with some words\n\nA task with some more words in it',
    );
    await press(page, 'ControlOrMeta+v');
    await expect.poll(async () => (await drawn(page)).length).toBe(before.length);
    await expect.poll(() => at(page)).not.toEqual(['item', 'task']);
    const made = (await at(page)) as string[];
    expect(made, 'the next paste goes on after this one').toHaveLength(1);
    const now = await drawn(page);
    const put = now.slice(now.indexOf(made[0]!) - 1, now.indexOf(made[0]!) + 1) as string[];
    await expect
      .poll(() => page.evaluate((ids) => ids.map((id) => window.serveType(id)), put))
      .toEqual(['list', 'todo']);
    expect(
      now.filter((id) => id === 'item' || id === 'task'),
      'the paste took their place',
    ).toEqual([]);
    await press(page, 'ControlOrMeta+v');
    await expect.poll(async () => (await drawn(page)).length).toBe(before.length + 2);
    await press(page, 'ControlOrMeta+z', 2);
    await expect.poll(() => drawn(page)).toEqual(before);
    expect(await at(page), 'one undo brings back what a paste replaced').toEqual(['item', 'task']);
    await block(page, 'short').click();
    await press(page, 'Shift+ArrowDown', 3);
    await press(page, 'ControlOrMeta+x');
    await expect(block(page, 'item')).toHaveCount(0);
    expect(await page.evaluate(() => navigator.clipboard.readText())).toContain('Hi\n\n');
    await press(page, 'ControlOrMeta+v');
    await expect.poll(() => drawn(page)).toHaveLength(before.length);
    expect((await drawn(page)).slice(6, 7), 'back where it was cut').toEqual(await at(page));
    await press(page, 'ControlOrMeta+z', 2);
    await expect.poll(() => drawn(page)).toEqual(before);
  });

  for (const key of ['Delete', 'ControlOrMeta+x'])
    test(`the whole page comes back after ${key}`, async ({ page }) => {
      await mount(page, 'long');
      const before = await drawn(page);
      await block(page, 'p3').click();
      await press(page, 'ControlOrMeta+a');
      expect(await at(page), 'the text first').toBe('p3');
      await press(page, 'ControlOrMeta+a');
      expect(await at(page), 'then the page').toEqual(before);
      await press(page, key);
      await expect.poll(() => drawn(page)).toEqual([]);
      await press(page, 'ControlOrMeta+z');
      await expect.poll(() => drawn(page)).toEqual(before);
      if (key === 'Delete') return;
      await press(page, 'ControlOrMeta+x');
      await expect.poll(() => drawn(page)).toEqual([]);
      await press(page, 'ControlOrMeta+v');
      await expect.poll(async () => (await drawn(page)).length).toBe(before.length);
      await press(page, 'ControlOrMeta+z', 2);
      await expect.poll(() => drawn(page)).toEqual(before);
    });

  test('undo goes on beside a closed card', async ({ page }) => {
    await mount(page);
    const before = await drawn(page);
    await page.getByText('one', { exact: true }).click();
    await press(page, 'Escape');
    expect(await at(page)).toEqual(['table']);
    await press(page, 'ControlOrMeta+x');
    await expect(block(page, 'table')).toHaveCount(0);
    await press(page, 'ControlOrMeta+v');
    await expect.poll(async () => (await drawn(page)).length).toBeGreaterThan(before.length);
    await press(page, 'ControlOrMeta+z');
    await expect.poll(() => drawn(page)).toEqual(before.filter((id) => id !== 'table'));
    expect(await at(page), 'the closed card, not the text in it').toEqual(['closed']);
    await press(page, 'ControlOrMeta+z');
    await expect.poll(() => drawn(page)).toEqual(before);
  });

  test('typing goes on after undo took away the paragraph with the caret', async ({ page }) => {
    await mount(page);
    const before = await drawn(page);
    const text = await block(page, 'short').innerText();
    await block(page, 'short').click();
    await press(page, 'End');
    await press(page, 'Enter');
    await expect.poll(async () => (await drawn(page)).length).toBe(before.length + 1);
    await press(page, 'ControlOrMeta+z');
    await page.keyboard.type(' and on');
    await expect(block(page, 'short')).toHaveText(`${text} and on`);
    await expect.poll(() => page.evaluate(() => window.serveText('short'))).toContain('and on');
    expect(await drawn(page)).toEqual(before);
  });

  // The undo waits for the save of what is typed; the letters typed in that time stay.
  for (const sending of [false, true])
    test(`letters typed right after an undo stay, ${sending ? 'with a save on its way' : 'before any save'}`, async ({
      page,
    }) => {
      await mount(page);
      const text = await block(page, 'short').innerText();
      await block(page, 'short').click();
      await press(page, 'End');
      await page.keyboard.type(' away');
      if (sending) {
        await page.evaluate(() => window.holdServe(true));
        await expect.poll(() => page.evaluate(() => window.heldCommits())).toBe(1);
        await page.keyboard.type(' too');
      }
      await press(page, 'ControlOrMeta+z');
      await page.keyboard.type(' stays');
      if (sending) await page.evaluate(() => window.holdServe(false));
      await expect(block(page, 'short')).toHaveText(`${text} stays`);
      await expect.poll(() => page.evaluate(() => window.serveText('short'))).toBe(`${text} stays`);
      // It is a step of its own.
      await press(page, 'ControlOrMeta+z');
      await expect(block(page, 'short')).toHaveText(text);
    });

  for (const how of ['type', 'compose', 'paste a word'] as const)
    test(`an emptied page takes the keys at once: ${how}`, async ({ page }) => {
      await mount(page);
      const before = await drawn(page);
      await page.evaluate(() => navigator.clipboard.writeText('word'));
      await block(page, 'short').click();
      await press(page, 'ControlOrMeta+a', 2);
      await press(page, 'Delete');
      await expect.poll(() => drawn(page)).toEqual([]);
      await expect(page.getByRole('textbox', { name: 'Empty paragraph' })).toBeFocused();
      if (how === 'type') await page.keyboard.type('word');
      else if (how === 'compose') {
        const ime = await page.context().newCDPSession(page);
        for (const text of ['ㄋ', 'ㄋㄧ', '你'])
          await ime.send('Input.imeSetComposition', {
            text,
            selectionStart: text.length,
            selectionEnd: text.length,
          });
        expect(await drawn(page), 'nothing is made yet').toEqual([]);
        await ime.send('Input.insertText', { text: '你' });
      } else await press(page, 'ControlOrMeta+v');
      await expect.poll(async () => (await drawn(page)).length).toBe(1);
      await expect(page.locator('[data-block-id]')).toHaveText(how === 'compose' ? '你' : 'word');
      const [id] = await drawn(page);
      await expect
        .poll(() => page.evaluate((id) => window.serveText(id!), id))
        .toBe(how === 'compose' ? '你' : 'word');
      for (let n = 0; n < 5 && (await drawn(page)).length < before.length; n++)
        await press(page, 'ControlOrMeta+z');
      await expect.poll(() => drawn(page)).toEqual(before);
    });

  // Somebody deletes the line with the caret: an empty one takes its place for the keys (#9191).
  const lines = { text: 'short', 'first text': 'title', table: 'table' };
  const loseLine = async (page: Page, id: string) => {
    if (id === 'table') await block(page, id).locator('[data-cell-row]').first().click();
    else await block(page, id).click();
    await expect.poll(() => at(page)).toMatch(id === 'table' ? /^row/ : id);
    const order = await committedOrder(page);
    await page.evaluate((id) => window.agentBatch([{ op: 'delete', id }]), id);
    await expect(block(page, id)).toHaveCount(0);
    await expect(page.getByText('The block was deleted.')).toHaveCount(1);
    return { place: order.indexOf(id), rest: order.filter((one) => one !== id) };
  };
  for (const [name, id] of Object.entries(lines)) {
    test(`letters typed after somebody deleted the ${name} with the caret make a line there`, async ({
      page,
    }) => {
      await mount(page);
      const { place, rest } = await loseLine(page, id);
      await page.keyboard.type('Here');
      await expect.poll(async () => (await committedOrder(page)).length).toBe(rest.length + 1);
      const made = (await committedOrder(page))[place]!;
      expect((await committedOrder(page)).toSpliced(place, 1)).toEqual(rest);
      await expect.poll(() => page.evaluate((id) => window.serveText(id), made)).toBe('Here');
      await expect(block(page, made)).toHaveText('Here');
      expect(await at(page)).toBe(made);
      // The line and its letters are one step.
      await press(page, 'ControlOrMeta+z');
      await expect.poll(() => committedOrder(page)).toEqual(rest);
    });
    test(`without a letter nothing is left where somebody deleted the ${name} with the caret`, async ({
      page,
    }) => {
      await mount(page);
      const { rest } = await loseLine(page, id);
      const line = await at(page);
      expect(rest).not.toContain(line);
      await press(page, 'ArrowDown');
      expect(await at(page), 'the caret goes on').not.toEqual(line);
      await expect(block(page, line as string)).toHaveCount(0);
      expect(await committedOrder(page)).toEqual(rest);
    });
  }

  test('nothing else moves when somebody deletes the line with the caret', async ({ page }) => {
    await mount(page);
    const top = async (id: string) => (await block(page, id).boundingBox())!.y;
    const was = [await top('han'), await top('item')];
    await loseLine(page, 'short');
    expect([await top('han'), await top('item')]).toEqual(was);
    // It goes with a click elsewhere.
    await block(page, 'han').click();
    await expect.poll(() => top('item')).toBeLessThan(was[1]!);
    expect(await at(page)).toBe('han');
  });

  for (const key of ['Enter', 'Backspace', 'Escape', 'ControlOrMeta+v', 'compose'])
    test(`the line in place of a deleted one takes ${key}`, async ({ page }) => {
      await mount(page);
      await page.evaluate(() => navigator.clipboard.writeText('word'));
      const { place, rest } = await loseLine(page, 'short');
      if (key === 'compose') {
        const ime = await page.context().newCDPSession(page);
        for (const text of ['ㄋ', 'ㄋㄧ', '你'])
          await ime.send('Input.imeSetComposition', {
            text,
            selectionStart: text.length,
            selectionEnd: text.length,
          });
        await ime.send('Input.insertText', { text: '你' });
      } else await press(page, key);
      if (key === 'Backspace' || key === 'Escape') {
        // To the text before; Escape selects it.
        expect(await at(page)).toEqual(key === 'Escape' ? ['han'] : 'han');
        expect(await committedOrder(page)).toEqual(rest);
        return;
      }
      const made = key === 'Enter' ? 2 : 1;
      await expect.poll(async () => (await committedOrder(page)).length).toBe(rest.length + made);
      if (key === 'Enter') await page.keyboard.type('word');
      const id = (await committedOrder(page))[place + made - 1]!;
      await expect
        .poll(() => page.evaluate((id) => window.serveText(id), id))
        .toBe(key === 'compose' ? '你' : 'word');
    });

  test('the next block is selected when somebody deletes the selected ones', async ({ page }) => {
    await mount(page);
    await block(page, 'short').click();
    await press(page, 'Escape');
    expect(await at(page)).toEqual(['short']);
    await page.evaluate(() => window.agentBatch([{ op: 'delete', id: 'short' }]));
    await expect(block(page, 'short')).toHaveCount(0);
    await expect(page.getByText('The block was deleted.')).toHaveCount(1);
    expect(await at(page)).toEqual(['blank']);
    await press(page, 'ArrowUp');
    expect(await at(page)).toEqual(['han']);
  });

  for (const how of ['the menu', 'three dashes'])
    test(`the caret goes below a divider from ${how}`, async ({ page }) => {
      await mount(page);
      const before = await committedOrder(page);
      const divide = async (id: string) => {
        await block(page, id).click();
        await page.keyboard.type(how === 'the menu' ? '/divider' : '--- ');
        if (how === 'the menu') await press(page, 'Enter');
        await expect(block(page, id)).toHaveCount(0);
      };
      // An empty line is there already.
      await divide('blank');
      await expect.poll(() => at(page)).toBe('blank2');
      await expect.poll(() => committedOrder(page)).not.toContain('blank');
      const divided = await committedOrder(page);
      expect(divided).toHaveLength(before.length);
      // None is: the line is only stored with a letter.
      await divide('blank2');
      await expect.poll(async () => (await committedOrder(page)).includes('blank2')).toBe(false);
      const twice = await committedOrder(page);
      expect(twice).toHaveLength(before.length);
      await page.keyboard.type('Below');
      await expect.poll(async () => (await committedOrder(page)).length).toBe(before.length + 1);
      const order = await committedOrder(page);
      const made = order.findIndex((id) => !twice.includes(id));
      expect(await page.evaluate((id) => window.serveType(id), order[made - 1]!)).toBe('divider');
      expect(order[made + 1]).toBe('item');
      await expect
        .poll(() => page.evaluate((id) => window.serveText(id), order[made]!))
        .toBe('Below');
    });

  test('redo goes on after undo took away the paragraph with the caret', async ({ page }) => {
    await mount(page);
    const before = await drawn(page);
    const again = async () => {
      const made = await drawn(page);
      expect(made.length).toBeGreaterThan(before.length);
      await press(page, 'ControlOrMeta+z');
      await expect.poll(() => drawn(page)).toEqual(before);
      expect(await at(page), 'the caret, at the end of the text before').toBe('short');
      await press(page, 'ControlOrMeta+Shift+z');
      await expect.poll(() => drawn(page)).toEqual(made);
      await press(page, 'ControlOrMeta+z');
      await expect.poll(() => drawn(page)).toEqual(before);
    };
    await block(page, 'short').click();
    await press(page, 'End');
    await press(page, 'Enter');
    await expect.poll(async () => (await drawn(page)).length).toBe(before.length + 1);
    await again();
    // Two blocks on the clipboard, pasted at the caret.
    await block(page, 'short').click();
    await press(page, 'Shift+ArrowUp');
    await press(page, 'ControlOrMeta+c');
    await block(page, 'short').click();
    await press(page, 'End');
    await press(page, 'ControlOrMeta+v');
    await expect.poll(async () => (await drawn(page)).length).toBeGreaterThan(before.length);
    await again();
  });

  test('a callout comes back with its settings, and one that is made up does not', async ({
    page,
  }) => {
    await mount(page);
    await page.evaluate(() =>
      window.agentBatch([
        {
          op: 'insert',
          id: 'call',
          type: 'callout',
          parent: 'root',
          after: 'short',
          text: 'Words',
          props: { tone: 'blocked', heading: 'Stop' },
        },
      ]),
    );
    const before = await drawn(page);
    await block(page, 'call').getByText('Words').click();
    await press(page, 'Escape');
    await press(page, 'ControlOrMeta+c');
    await press(page, 'ControlOrMeta+v');
    await expect.poll(async () => (await drawn(page)).length).toBe(before.length + 1);
    const [made] = (await at(page)) as string[];
    await expect
      .poll(() => page.evaluate((id) => window.serveProps(id), made!))
      .toEqual({ tone: 'blocked', heading: 'Stop' });
    expect(await page.evaluate((id) => window.serveType(id), made!)).toBe('callout');
  });

  test('a cut leaves what the clipboard cannot hold, and says so', async ({ page }) => {
    await mount(page);
    const before = await drawn(page);
    await block(page, 'end').click();
    await press(page, 'Shift+ArrowUp', 2);
    expect(await at(page)).toEqual(['code', 'line', 'end']);
    await press(page, 'ControlOrMeta+x');
    await expect(block(page, 'end')).toHaveCount(0);
    expect(await drawn(page)).toEqual(before.filter((id) => id !== 'code' && id !== 'end'));
    await expect(page.getByText('Deleted 2 blocks. 1 block stays:')).toBeVisible();
    await press(page, 'ControlOrMeta+z');
    await expect.poll(() => drawn(page)).toEqual(before);
    // Nothing that can be cut: the page and the clipboard stay as they are.
    const held = await page.evaluate(() => navigator.clipboard.readText());
    expect(held).toBe('first line\n\nlast line\n\nThe last words');
    await block(page, 'line').click();
    await press(page, 'ControlOrMeta+x');
    await expect(page.getByText('1 block stays:')).toBeVisible();
    expect(await drawn(page)).toEqual(before);
    expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(held);
  });

  test('a paste right after a cut lands beside what the cut left (#9423)', async ({ page }) => {
    await mount(page);
    const before = await drawn(page);
    // Some blocks: what stays is in their middle, or at their end.
    await block(page, 'end').click();
    await press(page, 'Shift+ArrowUp', 2);
    await press(page, 'ControlOrMeta+x');
    expect(await at(page)).toEqual(['line']);
    await press(page, 'ControlOrMeta+v');
    await expect(page.getByText('The last words')).toBeVisible();
    const pasted = await drawn(page);
    const above = before.slice(0, before.indexOf('code'));
    expect(pasted.slice(0, above.length + 1)).toEqual([...above, 'line']);
    expect(pasted.length).toBeGreaterThan(above.length + 1);
    await press(page, 'ControlOrMeta+z', 2);
    await expect.poll(() => drawn(page)).toEqual(before);

    // The whole page: nothing is left but what the clipboard cannot hold.
    await block(page, 'han').click();
    await press(page, 'ControlOrMeta+a', 2);
    await press(page, 'ControlOrMeta+x');
    await expect(block(page, 'han')).toHaveCount(0);
    const left = await drawn(page);
    expect(left).toContain('line');
    const [selected, ...more] = (await at(page)) as string[];
    expect(more).toEqual([]);
    await press(page, 'ControlOrMeta+v');
    await expect(page.getByText('The last words')).toBeVisible();
    const upTo = left.slice(0, left.indexOf(selected!) + 1);
    expect(upTo).not.toEqual([]);
    expect((await drawn(page)).slice(0, upTo.length)).toEqual(upTo);
    await press(page, 'ControlOrMeta+z', 2);
    await expect.poll(() => drawn(page)).toEqual(before);
  });

  test('a paste right after everything was deleted has a place (#9423)', async ({ page }) => {
    await mount(page);
    const before = await drawn(page);
    await page.evaluate(() => navigator.clipboard.writeText('Pasted at once'));
    await block(page, 'han').click();
    await press(page, 'ControlOrMeta+a', 2);
    await press(page, 'Delete');
    await press(page, 'ControlOrMeta+v');
    await expect(page.getByText('Pasted at once')).toBeVisible();
    expect(await drawn(page)).toHaveLength(1);
    await press(page, 'ControlOrMeta+z', 2);
    await expect.poll(() => drawn(page)).toEqual(before);
  });

  test('the line of a delete goes with the next change of this person (#9430)', async ({
    page,
  }) => {
    await mount(page);
    const before = await drawn(page);
    const line = page.locator('[data-slot="block-toast"]').filter({ hasText: 'Deleted' });
    const undo = line.getByRole('button', { name: 'Undo' });
    const cut = async () => {
      await block(page, 'end').click();
      await press(page, 'Shift+ArrowUp', 2);
      await press(page, 'ControlOrMeta+x');
      await expect(line).toBeVisible();
    };
    const back = async (steps: number) => {
      await press(page, 'ControlOrMeta+z', steps);
      await expect.poll(() => drawn(page)).toEqual(before);
    };
    // Its Undo takes back the latest step, so it stands only while that is the delete.
    await cut();
    await press(page, 'ControlOrMeta+v');
    await expect(page.getByText('The last words')).toBeVisible();
    await expect(line).toHaveCount(0);
    await back(2);

    await cut();
    await block(page, 'han').click();
    await expect(line).toBeVisible();
    await page.keyboard.type('x');
    await expect(line).toHaveCount(0);
    await back(2);

    // A change by somebody else leaves it, and its Undo still brings the deleted blocks back.
    await cut();
    await page.evaluate(() => window.agentBatch([{ op: 'delete', id: 'short' }]));
    await expect(block(page, 'short')).toHaveCount(0);
    await undo.click();
    await expect(line).toHaveCount(0);
    await expect.poll(() => drawn(page)).toEqual(before.filter((id) => id !== 'short'));
  });

  test('a paste over blocks leaves what the clipboard cannot hold, and says so', async ({
    page,
  }) => {
    await mount(page);
    const before = await drawn(page);
    await block(page, 'end').click();
    await press(page, 'Shift+ArrowUp', 2);
    expect(await at(page)).toEqual(['code', 'line', 'end']);
    await press(page, 'ControlOrMeta+c');
    await press(page, 'ControlOrMeta+v');
    await expect(block(page, 'end')).toHaveCount(0);
    await expect(block(page, 'code')).toHaveCount(0);
    await expect(block(page, 'line')).toHaveCount(1);
    await expect(page.getByText('1 block stays:')).toContainText(
      'tables. To remove it, select it and press Delete.',
    );
    await press(page, 'ControlOrMeta+z');
    await expect.poll(() => drawn(page)).toEqual(before);
    // The same blocks over themselves: a table comes back as its text, and the page says it.
    await page.getByText('one', { exact: true }).click();
    await press(page, 'Escape');
    await press(page, 'Shift+ArrowDown');
    expect((await at(page))?.[0]).toBe('table');
    await press(page, 'ControlOrMeta+c');
    await press(page, 'ControlOrMeta+v');
    await expect(block(page, 'table')).toHaveCount(0);
    await expect(page.getByText('A paste does not bring back: tables')).toBeVisible();
  });
});

for (const colorScheme of ['light', 'dark'] as const)
  test(`selected blocks look like one selection in ${colorScheme}`, async ({ page }) => {
    await page.emulateMedia({ colorScheme });
    await mount(page);
    const fill = (id: string, pseudo?: string) =>
      block(page, id).evaluate(
        (node, pseudo) => getComputedStyle(node, pseudo).backgroundColor,
        pseudo,
      );
    await block(page, 'item').click();
    const typing = await fill('item');
    await press(page, 'Shift+ArrowDown', 2);
    expect(await at(page)).toEqual(['item', 'task', 'card']);
    const selected = await fill('item');
    expect(selected, 'apart from the block one types in').not.toBe(typing);
    expect(await fill('task')).toBe(selected);
    expect(await fill('task', '::before'), 'the space between them').toBe(selected);
    const over = (selector: string) =>
      page.locator(selector).evaluate((node) => {
        const { content, position, pointerEvents } = getComputedStyle(node, '::after');
        return { content, position, pointerEvents };
      });
    const tinted = { content: '""', position: 'absolute', pointerEvents: 'none' };
    expect(await over('[data-block-id="card"] .tmt-block-card'), 'over a card').toEqual(tinted);
    expect((await over('[data-block-id="task"]')).content).toBe('none');
    await block(page, 'blank2').click();
    await press(page, 'Shift+ArrowDown');
    expect(await at(page)).toEqual(['blank2', 'item']);
    expect(await fill('item', '::before'), 'the space above a list').toBe(selected);
    await block(page, 'line').click();
    await press(page, 'Shift+ArrowUp');
    expect(await over('[data-block-id="code"]'), 'over code').toEqual(tinted);
  });

test('the space between two selected blocks of a topic has the tint too', async ({ page }) => {
  await mount(page, 'topics');
  await expect(page.locator('.structured-topic-surface')).toBeVisible();
  await block(page, 'invoice').getByText('Send the invoices').click();
  await press(page, 'Shift+ArrowDown');
  expect(await at(page)).toEqual(['invoice', 'audit']);
  await page.mouse.move(1, 1);
  const [first, second] = await Promise.all(
    ['invoice', 'audit'].map(async (id) => (await block(page, id).boundingBox())!),
  );
  const color = async (y: number) =>
    page.screenshot({
      clip: { x: Math.round(first!.x) + 300, y: Math.round(y), width: 1, height: 1 },
    });
  const inside = await color(first!.y + first!.height / 2);
  const between = await color((first!.y + first!.height + second!.y) / 2);
  expect(between.equals(inside), 'one color').toBe(true);
});

test('typing over selected blocks makes one paragraph; one undo brings all back', async ({
  page,
}) => {
  await mount(page);
  const before = await drawn(page);
  await block(page, 'short').click();
  await press(page, 'Shift+ArrowDown', 3);
  await page.keyboard.type('new words');
  const id = (await at(page)) as string;
  await expect(block(page, id)).toHaveText('new words');
  await expect.poll(() => page.evaluate((id) => window.serveText(id), id)).toBe('new words');
  await expect
    .poll(() => drawn(page))
    .toEqual(
      before.flatMap((one) =>
        one === 'short' ? [id] : ['blank', 'blank2', 'item'].includes(one!) ? [] : [one],
      ),
    );
  await press(page, 'ControlOrMeta+z');
  await expect.poll(() => drawn(page)).toEqual(before);
  expect(await at(page)).toEqual(['short', 'blank', 'blank2', 'item']);
  await expect.poll(() => page.evaluate(() => window.serveText('item'))).toContain('An item');
  await expect(page.getByText('The block was deleted.')).toHaveCount(0);
  await press(page, 'ControlOrMeta+Shift+z');
  await expect(block(page, id)).toHaveText('new words');
  await expect(block(page, 'item')).toHaveCount(0);
});

test('undo right after typing over selected blocks brings them back', async ({ page }) => {
  await mount(page);
  const before = await drawn(page);
  await block(page, 'short').click();
  await press(page, 'Shift+ArrowDown', 3);
  await page.keyboard.type('xyz');
  await press(page, 'ControlOrMeta+z');
  await expect.poll(() => drawn(page)).toEqual(before);
});

test.describe('an input method over selected blocks', () => {
  const chosen = ['short', 'blank', 'blank2', 'item'];
  /** Selects `chosen`, and gives what an input method does to the field with the focus. */
  const select = async (page: Page) => {
    await mount(page);
    const before = await drawn(page);
    await block(page, 'short').click();
    await press(page, 'Shift+ArrowDown', 3);
    expect(await at(page)).toEqual(chosen);
    const ime = await page.context().newCDPSession(page);
    const compose = (text: string) =>
      ime.send('Input.imeSetComposition', {
        text,
        selectionStart: text.length,
        selectionEnd: text.length,
      });
    return { before, compose, commit: (text: string) => ime.send('Input.insertText', { text }) };
  };

  test('composes from the first key, and one undo brings the blocks back', async ({ page }) => {
    const { before, compose, commit } = await select(page);
    for (const text of ['ㄋ', 'ㄋㄧ', '你']) await compose(text);
    const made = page.locator('[data-waiting="shown"]');
    await expect(made).toHaveText('你');
    await expect(made).toBeInViewport({ ratio: 1 });
    for (const id of chosen) await expect(block(page, id)).toBeHidden();
    expect(await page.evaluate(() => window.serveText('item')), 'nothing is written yet').toContain(
      'An item',
    );
    await commit('你');
    const id = (await at(page)) as string;
    await compose('好');
    await commit('好');
    await expect(block(page, id)).toHaveText('你好');
    await expect.poll(() => page.evaluate((id) => window.serveText(id), id)).toBe('你好');
    await expect
      .poll(() => drawn(page))
      .toEqual(
        before.flatMap((one) => (one === 'short' ? [id] : chosen.includes(one!) ? [] : [one])),
      );
    await press(page, 'ControlOrMeta+z');
    await expect.poll(() => drawn(page)).toEqual(before);
    expect(await at(page)).toEqual(chosen);
  });

  test('a composition given up leaves the blocks and the keys as they were', async ({ page }) => {
    const { before, compose } = await select(page);
    await compose('ㄋ');
    await expect(block(page, 'item')).toBeHidden();
    await compose('');
    await expect(page.locator('[data-composing]')).toHaveCount(0);
    expect(await drawn(page)).toEqual(before);
    await expect(block(page, 'item')).toBeVisible();
    expect(await at(page)).toEqual(chosen);
    await press(page, 'Shift+ArrowUp');
    expect(await at(page)).toEqual(chosen.slice(0, 3));
    await press(page, 'Delete');
    await expect
      .poll(() => drawn(page))
      .toEqual(before.filter((id) => !chosen.slice(0, 3).includes(id!)));
  });

  test('Escape gives a composition up where the input method ends it with its letters', async ({
    page,
  }) => {
    const { before, compose, commit } = await select(page);
    await compose('ㄋ');
    // What Chrome tells the page for one press of Escape with the Zhuyin of macOS.
    const escape = (keyCode: number) =>
      page.evaluate((keyCode) => {
        document.activeElement!.dispatchEvent(
          new KeyboardEvent('keydown', { key: 'Escape', keyCode, bubbles: true, cancelable: true }),
        );
      }, keyCode);
    await escape(229);
    await commit('ㄋ');
    await escape(27);
    await expect(page.locator('[data-composing]')).toHaveCount(0);
    expect(await drawn(page)).toEqual(before);
    expect(await at(page)).toEqual(chosen);
    await compose('你');
    await commit('你');
    await expect(block(page, (await at(page)) as string)).toHaveText('你');
    await expect(block(page, 'item')).toHaveCount(0);
  });

  test('a click elsewhere keeps the letters of a composition, as in any text', async ({ page }) => {
    const { before, compose } = await select(page);
    await compose('ㄋ');
    await expect(block(page, 'item')).toBeHidden();
    await block(page, 'han').click();
    expect(await at(page)).toBe('han');
    for (const id of chosen) await expect(block(page, id)).toHaveCount(0);
    await expect.poll(async () => (await drawn(page)).length).toBe(before.length - 3);
    const made = (await drawn(page)).find((id) => !before.includes(id))!;
    await expect(block(page, made)).toHaveText('ㄋ');
    await press(page, 'ControlOrMeta+z');
    await expect.poll(() => drawn(page)).toEqual(before);
    for (const id of chosen) await expect(block(page, id)).toBeVisible();
  });

  test('the editor that waits moves nothing, and says what is selected', async ({ page }) => {
    await mount(page);
    const tops = () =>
      page.evaluate(() => [
        scrollY,
        ...[...document.querySelectorAll('[data-block-id]')].map(
          (one) => one.getBoundingClientRect().top,
        ),
      ]);
    await block(page, 'short').click();
    await press(page, 'Escape');
    const before = await tops();
    await press(page, 'Shift+ArrowDown', 2);
    expect(await tops()).toEqual(before);
    const waiting = page.locator('[data-waiting] [contenteditable="true"]');
    await expect(waiting).toBeFocused();
    await expect(waiting).toHaveAccessibleName('3 blocks selected. Type to replace them');
    expect(
      await waiting.evaluate((one) => getComputedStyle(one.closest('[data-waiting]')!).opacity),
    ).toBe('0');
    // The list of an input method opens beside the first selected block.
    const [box, first] = await Promise.all([
      page.locator('[data-waiting]').boundingBox(),
      block(page, 'short').boundingBox(),
    ]);
    expect(Math.abs(box!.y - first!.y)).toBeLessThan(2);
    expect(Math.abs(box!.x - first!.x)).toBeLessThan(2);
    // Space scrolls the page, as it does with one block selected.
    await page.setViewportSize({ width: 1000, height: 300 });
    const from = await page.evaluate(() => scrollY);
    await press(page, 'Space');
    await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(from);
    expect(await at(page)).toEqual(['short', 'blank', 'blank2']);
    await expect(waiting).toBeFocused();
  });

  test.describe('under a finger', () => {
    test.use({ isMobile: true, hasTouch: true, viewport: { width: 390, height: 844 } });
    test('no field has the focus before a key', async ({ page }) => {
      await mount(page);
      await block(page, 'short').click();
      await press(page, 'Shift+ArrowDown', 2);
      expect(await at(page)).toEqual(['short', 'blank', 'blank2']);
      await expect(page.locator('[data-waiting]')).toHaveCount(0);
      await page.keyboard.type('new');
      await expect(block(page, (await at(page)) as string)).toHaveText('new');
      await expect(block(page, 'short')).toHaveCount(0);
    });
  });
});

for (const over of ['picture', 'mock'])
  test(`the keys of a full-size ${over} leave the selected blocks alone`, async ({ page }) => {
    if (over === 'mock') await servePageRuntime(page);
    await mount(page, 'spec');
    const selected = () =>
      page
        .locator('[data-block-id][data-selected]')
        .evaluateAll((all) => all.map((one) => (one as HTMLElement).dataset.blockId));
    const open = over === 'mock' ? 'Full screen' : 'Image 1: open viewer';
    await page.locator('.tmt-block > p').first().click();
    await press(page, 'Escape');
    await page.getByRole('button', { name: open, exact: true }).first().click();
    const view = page.getByRole('dialog');
    await expect(view).toBeVisible();
    const all = await drawn(page);
    const before = await selected();
    expect(before.length, 'a block is selected behind it').toBeGreaterThan(0);
    for (const key of ['ArrowUp', 'Shift+ArrowUp', 'ControlOrMeta+a', 'Delete', 'ControlOrMeta+x'])
      await press(page, key);
    expect(await selected()).toEqual(before);
    expect(await drawn(page)).toEqual(all);
    await expect(view).toBeVisible();
  });

test('Left and Right leave a Hebrew text on the side where it ends', async ({ page }) => {
  await mount(page);
  await block(page, 'blank').click();
  await page.keyboard.type('שלום');
  await press(page, 'ArrowRight');
  expect(await at(page), 'into the text').toBe('blank');
  await press(page, 'ArrowLeft', 2);
  expect(await at(page), 'the end is on the left').toBe('blank2');
  await press(page, 'ArrowLeft');
  expect(await at(page)).toBe('blank');
  await press(page, 'Home');
  await press(page, 'ArrowRight');
  expect(await at(page), 'the start is on the right').toBe('short');
});

test('Tab indents the selected items', async ({ page }) => {
  await mount(page);
  await block(page, 'item').click();
  await press(page, 'Shift+ArrowDown');
  await press(page, 'Tab');
  for (const id of ['item', 'task'])
    await expect.poll(() => page.evaluate((id) => window.serveProps(id)?.indent, id)).toBe(1);
  expect(await at(page)).toEqual(['item', 'task']);
});

test('a guest cannot type over, cut or delete a question with the blocks around it', async ({
  page,
}) => {
  await mount(page, 'keys', { guest: true });
  const before = await drawn(page);
  await block(page, 'end').click();
  await press(page, 'Shift+ArrowDown');
  for (const key of ['x', 'ControlOrMeta+x', 'Delete']) {
    await press(page, key);
    await expect(
      page.getByText('You can move this block, but not copy or delete it.'),
    ).toBeVisible();
    expect(await drawn(page)).toEqual(before);
    expect(await at(page)).toEqual(['end', 'ask']);
  }
  expect(await page.evaluate(() => window.sent)).toHaveLength(0);
});

test('the caret keeps its x through a to-do, a card and a table, and stays in sight', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 420 });
  await mount(page);
  await block(page, 'item').click({ position: { x: 100, y: 12 } });
  const start = ((await where(page)) as { x: number }).x;
  await press(page, 'ArrowDown');
  expect(Math.abs(((await where(page)) as { x: number }).x - start)).toBeLessThan(9);
  for (const key of ['ArrowDown', 'ArrowUp'])
    for (let n = 0; n < 9; n++) {
      await press(page, key);
      const now = await where(page);
      if ('blocks' in now || now.y === undefined) continue;
      expect(now.y, `${key} to ${now.id}`).toBeGreaterThan(60);
      expect(now.y, `${key} to ${now.id}`).toBeLessThan(420 - 88);
    }
  // As many up as down: the to-do again, and the item above it.
  expect(await at(page)).toBe('task');
  await press(page, 'ArrowUp');
  expect(await at(page)).toBe('item');
  expect(Math.abs(((await where(page)) as { x: number }).x - start)).toBeLessThan(9);
});

test('selecting everything leaves the page where it is', async ({ page }) => {
  await mount(page, 'long');
  await block(page, 'p3').click();
  await press(page, 'Escape');
  await press(page, 'ControlOrMeta+a');
  expect(await at(page)).toHaveLength(200);
  expect(await page.evaluate(() => scrollY)).toBe(0);
});

test('an empty line inside a text is a line like any other', async ({ page }) => {
  await mount(page);
  await block(page, 'closed').scrollIntoViewIfNeeded();
  await page.getByText('three', { exact: true }).click();
  await press(page, 'ArrowDown');
  const first = await where(page);
  expect(first).toMatchObject({ id: 'code' });
  await press(page, 'ArrowDown', 2);
  const last = await where(page);
  expect(last, 'two lines on').toMatchObject({ id: 'code' });
  expect((last as { y: number }).y).toBeGreaterThan((first as { y: number }).y + 20);
  await press(page, 'ArrowDown');
  expect(await at(page)).toEqual(['line']);
  await press(page, 'ArrowUp', 3);
  expect(await at(page)).toBe('code');
  await press(page, 'ArrowUp');
  expect(await at(page)).toBe('row2.a');
});

test('the text of a numbered to-do does not move when the caret enters it', async ({ page }) => {
  await mount(page);
  const place = () =>
    block(page, 'task').evaluate((host) => {
      const walk = document.createTreeWalker(host, NodeFilter.SHOW_TEXT);
      while (walk.nextNode())
        if (walk.currentNode.textContent!.startsWith('A task')) {
          const range = document.createRange();
          range.selectNodeContents(walk.currentNode);
          const { left, top } = range.getBoundingClientRect();
          return { left, top };
        }
      throw new Error('no text');
    });
  const rest = await place();
  await block(page, 'item').click();
  await press(page, 'ArrowDown');
  expect(await at(page)).toBe('task');
  const typing = await place();
  expect(Math.abs(typing.left - rest.left)).toBeLessThan(1.5);
  expect(Math.abs(typing.top - rest.top)).toBeLessThan(1);
});

// The page's next view and the step to the next block in one moment: the block's new editor is
// drawn a second time before its caret is in the page.
test('an arrow key keeps the caret when the page changes in the same moment (#9228)', async ({
  page,
}) => {
  await mount(page);
  const way = ['short', 'blank', 'blank2', 'item', 'task', 'inside'];
  const steps = [...way.slice(1), ...way.slice(0, -1).reverse()];
  await block(page, 'short').getByText('Hi').click();
  for (const [n, next] of [...steps, ...steps].entries()) {
    const letter = String.fromCodePoint(0x4e00 + n);
    await page.keyboard.type(letter);
    await page.evaluate(
      ([n, key]) => {
        const after = window.serveOrder().at(-1)!;
        window.agentBatch([
          {
            op: 'insert',
            id: crypto.randomUUID(),
            type: 'paragraph',
            parent: 'root',
            after,
            text: `Agent ${n}`,
          },
        ]);
        document.activeElement!.dispatchEvent(
          new KeyboardEvent('keydown', { key, bubbles: true, cancelable: true }),
        );
      },
      [n, n % 10 < 5 ? 'ArrowDown' : 'ArrowUp'] as const,
    );
    await page.evaluate(() => new Promise(requestAnimationFrame));
    expect(await at(page), `the caret after step ${n}`).toBe(next);
    expect(await page.evaluate(() => document.body.textContent)).toContain(letter);
  }
});
