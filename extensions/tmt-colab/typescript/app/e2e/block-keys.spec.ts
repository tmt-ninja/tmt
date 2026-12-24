import { expect, test, type Page } from '@playwright/test';
import { fixturePage } from './ask-fixture.js';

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

test.use({video:'on', permissions:['clipboard-read','clipboard-write'],hasTouch:true})
for(const width of [1440,390]) test('9057 attack '+width,async({page:p},info)=>{
 test.setTimeout(150000)
 const fs=await import('node:fs'), errors:string[]=[]
 const log=(x:any)=>fs.appendFileSync(info.outputPath('events.jsonl'),JSON.stringify(x)+'\n')
 await p.setViewportSize({width,height:844})
 p.setDefaultTimeout(3000)
 p.on('pageerror',e=>log({pageError:e.message}))
 const b=(id:string)=>id.startsWith('row')?p.locator('[data-cell-row="'+id.slice(0,4)+'"][data-cell-column="'+id.slice(4)+'"]').first():block(p,id).first()
 const start=async(content='keys',options={})=>{await mount(p,content,options);await p.locator('[data-block-id]').first().waitFor({state:'attached'})}
 const frame=()=>p.evaluate(()=>new Promise<void>(r=>requestAnimationFrame(()=>requestAnimationFrame(()=>r()))))
 const pos=async(id:string,x=54)=>{const r=(await b(id).boundingBox())!;return {x:r.x+Math.min(x,r.width/2),y:r.y+Math.min(13,r.height/2)}}
 let seq=0
 async function read(action:string){
   await frame()
   const state=await p.evaluate(()=>{
     const a=document.activeElement!,s=getSelection()!, f=s.focusNode
     const e=a.closest('[contenteditable=true]'),r=document.createRange()
     if(f)r.setStart(f,s.focusOffset)
     const rect=r.getClientRects()[0],cell=e?.closest<HTMLElement>('[data-cell-row]')?.dataset
     const id=(n:Element|null)=>n?.closest('[data-block-id]')?.getAttribute('data-block-id')
     return {focus:id(a),editor:!!e,cell:cell&&[cell.cellRow,cell.cellColumn],offset:s.focusOffset,xy:rect&&[rect.x,rect.y],text:s.toString().slice(0,100),selected:[...document.querySelectorAll('[data-block-id][data-selected]')].map(id),scroll:scrollY,menu:document.querySelector('[role=option][aria-selected=true]')?.textContent,notice:document.querySelector('[role=status]')?.textContent?.slice(0,120),count:document.querySelectorAll('[data-block-id]').length,sent:window.sent?.length}
   })
   log({seq:++seq,action,...state})
 }
 async function visit(name:string,id:string,steps:string,x=54){
  try{
   await b(id).evaluate(e=>e.scrollIntoView({block:'center',behavior:'instant'}))
   await frame()
   const a=await pos(id,x)
   if(!steps.startsWith('static:'))await p.mouse.click(a.x,a.y)
   await read(name+' '+id)
   for(const key of steps.split(' ')){
     const [op,to]=key.split(':')
     if(op==='shot'){await p.screenshot({path:info.outputPath(seq+'-'+name+'.png')});continue}
     if(op==='drag'||op==='static'||op==='shift'){
       const z=await pos(to!)
       log({gesture:key,a,z})
       if(op==='shift'){await p.keyboard.down('Shift');try{await p.mouse.click(z.x,z.y)}finally{await p.keyboard.up('Shift')}}
       else{await p.mouse.move(a.x,a.y);await p.mouse.down();try{await p.mouse.move(z.x,z.y,{steps:18})}finally{await p.mouse.up()}}
     }else if(op==='copy'){await p.keyboard.press('Control+c');log({name,clipboard:await p.evaluate(()=>navigator.clipboard.readText())})}
     else if(op==='edit'){await p.evaluate(()=>window.agentReplace('l2','滑過','Remote change '))}
     else if(op==='del'){await p.evaluate(id=>window.agentBatch([{op:'delete',id}]),to!)}
     else if(op==='mention'){await p.keyboard.type(' @');await p.getByRole('listbox',{name:'@ mention'}).waitFor()}
     else if(op==='query'){await p.keyboard.insertText('先做')}
     else if(op==='tap'){const t=await pos(to!);await p.touchscreen.tap(t.x,t.y)}
     else if(op==='ime'){
       const c=await p.context().newCDPSession(p)
       await c.send('Input.imeSetComposition',{text:'ㄓㄨ',selectionStart:2,selectionEnd:2})
       for(const k of ['ArrowUp','ArrowDown','ArrowLeft','ArrowRight']){
         for(const type of ['rawKeyDown','keyUp'] as const)await c.send('Input.dispatchKeyEvent',{type,key:k,code:k,windowsVirtualKeyCode:229})
         await read(name+' '+k)
       }
       await c.send('Input.insertText',{text:'中'});await c.detach()
     }else if(op==='saved'){await p.waitForFunction(()=>window.heldCommits()===0 && !window.blockDrafts().length,undefined,{timeout:1800})}
     else await p.keyboard.press(key)
     await read(name+' '+key)
   }
   await p.screenshot({path:info.outputPath(seq+'-'+name+'-end.png')})
  }catch(e){errors.push(name+' '+String(e));log({error:errors.at(-1)})}
 }
 await start()
 await visit('column','han','Control+End ArrowUp ArrowDown ArrowDown ArrowDown ArrowDown ArrowDown shot ArrowDown ArrowDown ArrowDown ArrowDown ArrowDown ArrowUp ArrowUp ArrowUp',210)
 await visit('card','inside','Control+End ArrowDown ArrowUp Escape ArrowUp shot ArrowDown')
 await visit('cells','row1b','End ArrowRight Home ArrowLeft ArrowDown ArrowDown ArrowUp Shift+ArrowDown Shift+ArrowDown')
 await visit('code','code','Control+Home ArrowDown ArrowDown ArrowDown shot ArrowDown ArrowDown ArrowUp')
 await visit('line','line','ArrowDown ArrowUp')
 await visit('blank','blank','ArrowLeft ArrowRight ArrowRight ArrowRight ArrowLeft')
 await visit('dragCard','inside','drag:row2b shot copy Shift+ArrowUp')
 await visit('reverseCard','row2b','drag:inside shot copy')
 await visit('shiftWrap','wrapped','Control+Home ArrowDown Shift+ArrowUp Shift+ArrowUp shot Shift+ArrowDown Shift+ArrowDown')
 await visit('menu','blank','/ ArrowDown shot Escape Backspace')
 await visit('composition','short','End ime')
 await start('spec')
 await visit('object','order','Escape ArrowUp shot ArrowUp shot ArrowUp shot ArrowDown')
 await visit('picture','pics','ArrowDown ArrowUp')
 await visit('fromtext','order','Control+Home ArrowLeft ArrowLeft ArrowLeft ArrowRight')
 await visit('question','7a1c2e3f-4b5d-4e6f-8a9b-0c1d2e3f4a5b','ArrowDown')
 await visit('mock','mock','ArrowDown')
 await visit('links','first','Control+End ArrowLeft ArrowLeft ArrowDown ArrowUp Home ArrowUp')
 await visit('active','l1','drag:l3 shot copy Shift+ArrowUp')
 await visit('plain','l3','static:l1 shot copy')
 await visit('click','l1','shift:l3 shot Shift+ArrowUp Shift+ArrowUp Shift+ArrowUp')
 await visit('escape','l3','Escape shift:l1 shot Control+a shot Escape')
 await visit('touch','l1','tap:l3 shot ArrowUp')
 await visit('mention','l2','End mention ArrowDown shot query Enter shot End ArrowRight ArrowLeft ArrowUp ArrowDown')
 await start('spec')
 await visit('remote','l1','shift:l3 edit shot copy del:l2 shot copy del:l3 shot Shift+ArrowDown copy')
 await start('spec')
 await visit('anchor','l3','shift:l1 del:l3 shot Shift+ArrowDown copy')
 await start('spec')
 await visit('paste','l3','shift:l1 copy Control+v shot Control+z shot ArrowDown')
 await start('spec')
 await visit('cut','l1','shift:l2 Control+x shot Control+z shot ArrowDown')
 await start('spec')
 await visit('indent','n2','shift:n3 Tab shot Control+z')
 await visit('replacement','l1','shift:l3 x y z shot Control+z')
 await start('spec')
 await visit('delete','l1','Escape Shift+ArrowDown Delete shot Control+z')
 await visit('back','n1','Escape Shift+ArrowDown Backspace shot Control+z')
 await start('keys',{guest:true})
 await visit('guest','end','Control+End Shift+ArrowDown x Control+x Delete')
 await start('spec',{readerTrial:true})
 await visit('reader','l1','drag:l3 shot copy')
 await start('keys',{unicodeTrial:true})
 await visit('rtl','short','Home ArrowRight ArrowRight End ArrowLeft ArrowLeft Home ArrowDown ArrowUp')
 await visit('emoji','item','Control+Home ArrowRight ArrowRight ArrowRight ArrowRight ArrowLeft ArrowDown ArrowUp End ArrowRight')
 await start('long')
 await visit('held','p0','Home')
 await p.evaluate(()=>{const w=window as any;w.samples=[];const tick=(t:number)=>{if(w.samples) {w.samples.push([t,document.activeElement?.closest('[data-block-id]')?.getAttribute('data-block-id'),scrollY]);requestAnimationFrame(tick)}};requestAnimationFrame(tick)})
 try{for(let i=0;i<199;i++)await p.keyboard.down('ArrowDown')}finally{await p.keyboard.up('ArrowDown')}
 await read('held down end')
 log({frames:await p.evaluate(()=>{const w=window as any;const a=w.samples;delete w.samples;return a})})
 await p.screenshot({path:info.outputPath('end.png')})
 expect(errors).toEqual([])
})
