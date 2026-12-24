import { expect, test, type Page } from '@playwright/test';
import { fixturePage } from './ask-fixture.js';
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

const drawn = (page: Page) =>
  page
    .locator('[data-block-id]')
    .evaluateAll((all) => all.map((one) => (one as HTMLElement).dataset.blockId));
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
    await expect.poll(async () => (await drawn(page)).length).toBe(before.length + 2);
    const made = (await at(page)) as string[];
    expect(made).toHaveLength(2);
    await expect
      .poll(() => page.evaluate((ids) => ids.map((id) => window.serveType(id)), made))
      .toEqual(['list', 'todo']);
    await press(page, 'ControlOrMeta+z');
    await expect.poll(() => drawn(page)).toEqual(before);
    expect(await at(page), 'the keys stay on the page').toEqual(['task']);
    await block(page, 'short').click();
    await press(page, 'Shift+ArrowDown', 3);
    await press(page, 'ControlOrMeta+x');
    await expect(block(page, 'item')).toHaveCount(0);
    expect(await page.evaluate(() => navigator.clipboard.readText())).toContain('Hi\n\n');
    await press(page, 'ControlOrMeta+v');
    await expect.poll(() => drawn(page)).toHaveLength(before.length - 2);
    expect((await drawn(page)).slice(3, 5), 'back where it was cut').toEqual(await at(page));
    await press(page, 'ControlOrMeta+z', 2);
    await expect.poll(() => drawn(page)).toEqual(before);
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

test.use({permissions:['clipboard-read','clipboard-write'],video:'on'})
const q9057='7a1c2e3f-4b5d-4e6f-8a9b-0c1d2e3f4a5b'
for(const width of [390,1440])test('9057 clipboard '+width,async({page:p},info)=>{
 test.setTimeout(120000)
 await p.setViewportSize({width,height:844})
 p.setDefaultTimeout(4000)
 const fs=await import('node:fs'),errors:string[]=[]
 const log=(value:any)=>fs.appendFileSync(info.outputPath('events.jsonl'),JSON.stringify(value)+'\n')
 const key=(k:string)=>p.keyboard.press(k),b=(id:string)=>block(p,id).first()
 const click=(id:string,shift=false)=>b(id).click({position:{x:35,y:13},modifiers:shift?['Shift']:[]})
 const load=async()=>{await mount(p,'spec');await b('first').waitFor({state:'attached'})}
 const state=async(label:string)=>{
   const data=await p.evaluate(async()=>{
     const clip=await navigator.clipboard.read(),html=clip[0]?.types.includes('text/html')?await (await clip[0].getType('text/html')).text():''
     return {ids:[...document.querySelectorAll('[data-block-id]')].map(e=>e.getAttribute('data-block-id')),chosen:[...document.querySelectorAll('[data-block-id][data-chosen]')].map(e=>e.getAttribute('data-block-id')),notice:[...document.querySelectorAll('[role=status],[role=alert]')].map(e=>e.textContent),ops:window.sent.map((o:any)=>[o.op,o.id]),clip:await navigator.clipboard.readText(),html}
   })
   log({label,...data})
   await p.screenshot({path:info.outputPath(label+'.png')})
   return data
 }
 const check=async(name:string,fn:()=>Promise<void>)=>{
   try{await load();await fn();log({pass:name})}catch(e){errors.push(name);log({fail:name,error:String(e).slice(0,900)});await p.screenshot({path:info.outputPath(name+'-error.png')}).catch(()=>{})}
 }
 const media=[q9057,'mock','pics']
 for(const shape of ['outside','inside','closed','only','reverse'])await check(shape,async()=>{
   const nested=shape==='inside'||shape==='closed'
   await p.evaluate(({nested,shape,media})=>{
     const ops:any[]=[]
     if(nested){
       ops.push({op:'insert',id:'edge',type:'paragraph',text:'Start here',parent:'root',after:null})
       ops.push({op:'props',id:'card',set:{title:'Keep this container',meta:'Side note',...(shape==='closed'?{collapsible:true,collapsed:true}:{})},unset:[]})
       for(const [i,id] of media.entries())ops.push({op:'move',id,parent:'card',after:i?media[i-1]:'card-p'})
       ops.push({op:'insert',id:'tail',type:'paragraph',text:'Inside after',parent:'card',after:'pics'})
     }else ops.push({op:'insert',id:'edge',type:'paragraph',text:'Start here',parent:'root',after:'live'})
     window.agentBatch(ops)
   },{nested,shape,media})
   await b('edge').waitFor({state:'visible'})
   const ids=await drawn(p)
   const from=shape==='reverse'?'order':'edge',to=nested?'kinds':shape==='reverse'?'edge':'order'
   await click(from)
   if(shape==='only'){
     await key('Escape');await key('ArrowDown');await key('Shift+ArrowDown');await key('Shift+ArrowDown')
   }else await click(to,true)
   await p.evaluate(()=>navigator.clipboard.writeText('sentinel'))
   const before=await state(shape+'-before')
   await key('Control+x')
   const cut=await state(shape+'-cut')
   if(shape==='only'){
     expect(before.chosen).toEqual(media);expect(cut.ids).toEqual(ids);expect(cut.clip).toBe('sentinel');expect(cut.ops).toHaveLength(0);return
   }
   const removed=nested?['edge','card-p','tail','kinds']:['edge','order']
   await key('Control+z')
   await expect.poll(()=>drawn(p)).toEqual(ids)
   await expect.poll(()=>p.evaluate(()=>window.sent.filter(o=>o.op==='restore').length)).toBe(removed.length)
   const undo=await state(shape+'-undo')
   expect(cut.ids).toEqual(ids.filter(id=>!removed.includes(id!)))
   expect(cut.clip).toContain('Start here')
   if(nested)expect(cut.clip).toContain('Inside after')
   expect(cut.clip).not.toContain('先做哪個')
   expect(undo.ids).toEqual(ids)
   for(const id of media)expect(await b(id).evaluate(e=>e.parentElement?.closest('[data-block-id]')?.getAttribute('data-block-id')??null)).toBe(nested?'card':null)
   if(shape==='closed')await expect(b('tail')).not.toBeVisible()
 })
 for(const scenario of ['roundtrip','changed','invalid','limits'])await check(scenario,async()=>{
   const ids=await drawn(p)
   await click('order');await key('Escape');await key('Control+c')
   const src=await state(scenario+'-source')
   const expected=await p.evaluate(async scenario=>{
     const item=(await navigator.clipboard.read())[0]!
     const doc=new DOMParser().parseFromString(await(await item.getType('text/html')).text(),'text/html')
     const box=doc.querySelector('[data-tmt-block="callout"]') as HTMLElement
     if(!box)throw Error('no callout on clipboard')
     const attrs=scenario==='changed'?{tone:'blocked',heading:'Review & "revise" <draft>',label:'Stop here'}:scenario==='limits'?{tone:'review',heading:'h'.repeat(256),label:'l'.repeat(64)}:scenario==='invalid'?{tone:'loud',heading:'h'.repeat(257),label:'valid'}:null
     if(!attrs)return window.serveProps('order')
     Object.assign(box.dataset,attrs,{extra:'ignore'})
     await navigator.clipboard.write([new ClipboardItem({'text/html':new Blob([box.outerHTML],{type:'text/html'}),'text/plain':new Blob([box.textContent??''],{type:'text/plain'})})])
     return scenario==='invalid'?{label:'valid'}:attrs
   },scenario)
   await key('Control+v')
   await expect.poll(async()=>(await drawn(p)).length).toBe(ids.length+1)
   const made=(await drawn(p)).find(id=>!ids.includes(id))!
   await expect.poll(()=>p.evaluate(id=>window.serveType(id),made)).toBeTruthy()
   const result=await p.evaluate(id=>({props:window.serveProps(id),type:window.serveType(id),text:window.serveText(id)}),made)
   log({scenario,expected,result})
   await state(scenario+'-pasted')
   await key('Control+z');await expect.poll(()=>drawn(p)).toEqual(ids)
   expect(result).toEqual({type:'callout',props:expected,text:src.clip})
 })
 expect(errors).toEqual([])
})
for(const width of [390,1440])for(const colorScheme of ['light','dark'] as const)test('9057 clipboard tint '+width+' '+colorScheme,async({page:p},info)=>{
 test.setTimeout(105000)
 const fs=await import('node:fs'),log=(x:any)=>fs.appendFileSync(info.outputPath('tints.jsonl'),JSON.stringify(x)+'\n')
 await p.setViewportSize({width,height:844});await p.emulateMedia({colorScheme})
 await servePageRuntime(p)
 const seen=new Set<string>()
 const errors:string[]=[]
 for(const content of ['spec','keys','charts','diagrams']){
  try{
   await mount(p,content)
   await p.locator('[data-block-id]').first().waitFor({state:'attached'})
   const start=content==='spec'?'kinds':content==='keys'?'title':'intro'
   if(content==='keys'||content==='diagrams')await p.evaluate(({content})=>window.agentBatch([{op:'insert',type:content==='keys'?'quote':'paragraph',id:content==='keys'?'quote':'intro',text:'Another line',parent:'root',after:null}]),{content})
   if(content==='charts')await block(p,'stacked').locator('rect.tmt-ui-chart-bar').first().waitFor({state:'visible'})
   if(content==='diagrams')await block(p,'flow').locator('.structured-diagram-drawing svg').first().waitFor({state:'visible',timeout:20000})
   if(content==='spec'){
     await block(p,'mock').scrollIntoViewIfNeeded()
     await block(p,'pics').scrollIntoViewIfNeeded()
     await p.evaluate(()=>Promise.all([...document.images].map(i=>i.decode().catch(()=>{}))))
   }
   await p.mouse.move(1,1)
   const capture=async(label:string)=>{
     await p.evaluate(()=>document.fonts.ready.then(()=>true))
     const blocks=await p.evaluate(()=>[...document.querySelectorAll<HTMLElement>('[data-block-id]')].map(e=>{
       const id=e.dataset.blockId!,box=e.getBoundingClientRect(),layer=e.querySelector('.tmt-block-card,.tmt-block-images figure')??e
       return {id,type:window.serveType(id),chosen:e.hasAttribute('data-chosen'),x:box.x,y:box.y+scrollY,w:box.width,h:box.height,fill:getComputedStyle(e).backgroundColor,tint:getComputedStyle(layer,'::after').backgroundColor,overlay:getComputedStyle(layer,'::after').content}
     }))
     log({content,label,blocks})
     await p.screenshot({path:info.outputPath(content+'-'+label+'.png'),fullPage:true,animations:'disabled'})
     return blocks
   }
   await capture('before')
   await block(p,start).first().click({position:{x:48,y:12}})
   await p.keyboard.press('Escape');await p.keyboard.press('Control+a');await p.mouse.move(1,1)
   const chosen=await capture('after')
   for(const row of chosen)if(row.chosen&&row.h&&row.type)seen.add(row.type)
  }catch(e){errors.push(content);log({content,error:String(e).slice(0,600)})}
 }
 log({seen:[...seen]});expect(errors).toEqual([]);expect(seen.size).toBe(17)
})
