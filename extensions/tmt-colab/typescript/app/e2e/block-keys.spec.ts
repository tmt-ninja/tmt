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

test.use({video:'on',permissions:['clipboard-read','clipboard-write']})
for (const width of [390,1440]) test('9057 final '+width,async({page:p},info)=>{
 test.setTimeout(105000)
 p.setDefaultTimeout(4000)
 await p.setViewportSize({width,height:844})
 const fs=await import('node:fs'),bad:string[]=[]
 const log=(data:any)=>fs.appendFileSync(info.outputPath('records.jsonl'),JSON.stringify(data)+'\n')
 p.on('pageerror',e=>log({pageError:e.message}))
 const b=(id:string)=>block(p,id).first(), key=(k:string)=>p.keyboard.press(k)
 const snap=async(label:string)=>{
   const state=await p.evaluate(()=>{
     const a=document.activeElement!,s=getSelection()!,e=a.closest('[contenteditable=true]')
     return {focus:a.closest('[data-block-id]')?.getAttribute('data-block-id'),text:e?.textContent,offset:s.focusOffset,selected:[...document.querySelectorAll('[data-block-id][data-selected]')].map(n=>n.getAttribute('data-block-id')),dialog:!!document.querySelector('[role=dialog]'),sent:window.sent?.map((o:any)=>o.op),count:document.querySelectorAll('[data-block-id]').length}
   })
   log({label,...state})
   await p.screenshot({path:info.outputPath(label+'.png')})
 }
 const scene=async(name:string,fn:()=>Promise<void>)=>{
   try{await fn();log({pass:name})}catch(e){bad.push(name);log({fail:name,error:String(e).slice(0,650)});await snap(name+'-error').catch(()=>{})}
 }
 const select=async()=>{
   await mount(p,'spec')
   await b('l1').click({position:{x:48,y:12}})
   await b('l3').click({position:{x:48,y:12},modifiers:['Shift']})
   expect(await at(p)).toEqual(['l1','l2','l3'])
 }
 await scene('viewer',async()=>{
   await mount(p,'spec')
   await b('order').click({position:{x:60,y:12}})
   await key('Escape');await press(p,'ArrowUp',3);await key('ArrowDown')
   await p.getByRole('button',{name:'Image 1: open viewer',exact:true}).first().click()
   const dialog=p.getByRole('dialog');await expect(dialog).toBeVisible()
   const before=await where(p),ids=await drawn(p)
   await p.evaluate(()=>navigator.clipboard.writeText('sentinel9057'))
   await snap('viewer-open')
   for(const k of ['ArrowDown','ArrowUp','Shift+ArrowUp','Control+c','Control+x','Delete','x','Control+a','ArrowRight']){
     await key(k);log({k,state:await where(p),dialog:await dialog.isVisible(),clip:await p.evaluate(()=>navigator.clipboard.readText())})
   }
   await snap('viewer-after')
   expect(await where(p)).toEqual(before);expect(await drawn(p)).toEqual(ids)
   expect(await p.evaluate(()=>window.sent.length)).toBe(0)
   await expect(dialog).toBeVisible();await key('Escape');await snap('viewer-closed')
 })
 await scene('card',async()=>{
   await mount(p)
   const ids=await drawn(p)
   await b('inside').click({position:{x:50,y:12}})
   await key('Control+End');await key('ArrowDown');await snap('card-skip')
   expect(await at(p)).toMatch(/^row1\./)
   await key('ArrowUp');expect(await at(p)).toBe('inside')
   await b('inside').evaluate(e=>e.scrollIntoView({block:'center'}))
   const a=await center(p,'inside'),z=(await p.locator('[data-cell-row=row2][data-cell-column=b]').first().boundingBox())!
   await p.mouse.move(a.x,a.y);await p.mouse.down();await p.mouse.move(z.x+15,z.y+12,{steps:18});await p.mouse.up()
   await key('Control+c');await snap('card-copy')
   const clip=await p.evaluate(()=>navigator.clipboard.readText());log({clip})
   expect(clip).toContain('Not drawn');await key('Control+x');await snap('card-cut')
   await key('Control+z');await expect.poll(()=>drawn(p)).toEqual(ids)
   await expect.poll(()=>p.evaluate(()=>window.serveText('hidden'))).toBe('Not drawn')
   await snap('card-restored')
   await expect(b('hidden')).not.toBeVisible()
 })
 for(const [name,text] of [['hebrew','שלום עולם'],['arabic','مرحبا بالعالم']])await scene(name!,async()=>{
   await mount(p);await b('blank').click();await p.keyboard.insertText(text!)
   await key('Home');await snap(name+'-home');await key('ArrowRight');await snap(name+'-right')
   const right=await at(p)
   await b('blank').click();await key('End');await key('ArrowLeft');await snap(name+'-left')
   expect([right,await at(p)]).toEqual(['short','blank2'])
 })
 for(const mode of ['immediate','settled','chinese'])await scene(mode,async()=>{
   await select();const ids=await drawn(p)
   const original=await p.evaluate(()=>['l1','l2','l3'].map(id=>window.serveText(id)))
   const start=Date.now()
   if(mode==='chinese'){
     await key('z')
     const c=await p.context().newCDPSession(p)
     await c.send('Input.imeSetComposition',{text:'ㄓㄨ',selectionStart:2,selectionEnd:2})
     await snap('composing')
     for(const k of ['ArrowUp','ArrowDown','ArrowLeft','ArrowRight']){
       for(const type of ['rawKeyDown','keyUp'] as const)await c.send('Input.dispatchKeyEvent',{type,key:k,code:k,windowsVirtualKeyCode:229})
       log({ime:k,state:await where(p)})
     }
     await c.send('Input.insertText',{text:'中'});await c.detach()
   }else await p.keyboard.type(mode==='immediate'?'xyz':'new words')
   if(mode!=='immediate'){
     await snap(mode+'-typed')
     const id=await at(p) as string
     await expect.poll(()=>p.evaluate(id=>window.serveText(id),id)).toBe(mode==='chinese'?'z中':'new words')
   }
   await key('Control+z');const undo=Date.now()
   log({mode,first:await where(p),count:(await drawn(p)).length})
   await expect.poll(()=>drawn(p)).toEqual(ids)
   await expect.poll(()=>p.evaluate(()=>['l1','l2','l3'].map(id=>window.serveText(id)))).toEqual(original)
   log({mode,toUndo:undo-start,restoredAfter:Date.now()-undo})
   await snap(mode+'-undo')
 })
 await scene('directComposition',async()=>{
   await select()
   const c=await p.context().newCDPSession(p)
   await c.send('Input.imeSetComposition',{text:'zhong',selectionStart:5,selectionEnd:5})
   await c.send('Input.insertText',{text:'中'});await c.detach()
   await snap('direct-commit')
 })
 await scene('doubleUndo',async()=>{
   await select();const ids=await drawn(p)
   for(const k of ['Control+x','Control+v','Control+z','Control+z'])await key(k)
   await expect.poll(()=>drawn(p)).toEqual(ids);await snap('double-undo')
 })
 expect(bad).toEqual([])
})
