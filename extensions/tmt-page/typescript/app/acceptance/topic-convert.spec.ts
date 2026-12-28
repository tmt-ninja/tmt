import { existsSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { discussionThread } from '../test/comments-region.js';
import { annotationInput, freePort, run } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

// #9479: a page's marked headings become topics and go back, while a person writes in the page.
test.afterEach(disposeActiveWorlds);

/** The blocks in the order they are read, without what holds them. */
const read = (page: Page) =>
  page.evaluate(() =>
    [...document.querySelectorAll<HTMLElement>('[data-block-id]')].map(
      (node) => node.dataset.blockId,
    ),
  );
const holder = (page: Page, id: string) =>
  page
    .locator(`[data-block-id="${id}"]`)
    .first()
    .evaluate(
      (node) => node.parentElement?.closest<HTMLElement>('[data-block-id]')?.dataset.blockId,
    );

for (const pageStore of [false, true])
  test(`a page's marked headings become topics and go back${
    pageStore ? ' on the page store' : ''
  }`, async () => {
    test.setTimeout(150_000);
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const { context } = await pairBrowser(world, 'topic-convert', { talk: true });
        const cli = (...args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
        const made = cli('create', '--title', 'Plan', '--structured', '--no-open') as {
          pageId: string;
          path: string;
        };
        const add = (type: string, ...more: string[]): string =>
          cli('block', 'insert', made.pageId, '--type', type, ...more).blockIds[0];
        const marked = ['--props', '{"level":2,"topic":true}'];
        const billing = add('heading', '--text', 'Billing', ...marked);
        const words = add('paragraph', '--text', 'Invoices go out');
        const card = add('card');
        const inCard = add('heading', '--text', 'In a card', '--parent', card, ...marked);
        const search = add('heading', '--text', 'Search', ...marked);
        const last = add('paragraph', '--text', 'It finds words.');
        const blocks = () => cli('block', 'ls', made.pageId, '--all').blocks;
        const topics = (...args: string[]) => cli('topic', args[0]!, made.pageId, ...args.slice(1));

        const page = await context.newPage();
        const errors: string[] = [];
        page.on('pageerror', (error) => errors.push(error.message));
        await page.goto(new URL(made.path, `${door.address}/`).href);
        const block = (id: string) => page.locator(`[data-block-id="${id}"]`).first();
        await expect(block(last)).toBeVisible();
        await block(last).hover();
        await block(last).getByRole('button', { name: 'Comment on block', exact: true }).click();
        const compose = page.getByRole('dialog', { name: 'Annotate selection' });
        await (await annotationInput(compose)).fill('Which words?');
        await compose.getByRole('button', { name: /^(Send|Comment)$/ }).click();
        await expect(discussionThread(page)).toContainText('Which words?');
        await expect.poll(() => topics('convert', '--check').threads).toBe(1);

        const order = await read(page);
        const start = blocks();
        const would = topics('convert', '--check');
        expect(would).toMatchObject({ changed: true, topics: 2, checkOnly: true });
        expect(would.inCards).toEqual([`T-${inCard.slice(0, 4).toUpperCase()}`]);
        expect(blocks()).toEqual(start);

        // Words that are being typed as it happens stay.
        await block(words).getByText('Invoices go out').click();
        await page.keyboard.press(process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End');
        await page.keyboard.type(' every');
        const backup = path.join(world.root, 'before-topics');
        const done = topics('convert', '--backup', backup);
        await page.keyboard.type(' month');
        expect(done).toMatchObject({ changed: true, topics: 2, checkOnly: false });
        expect(existsSync(path.join(backup, 'colab', 'space.db'))).toBe(true);
        await expect.poll(() => holder(page, words)).toBe(billing);
        await expect.poll(() => holder(page, last)).toBe(search);
        expect(await holder(page, inCard)).toBe(card);
        await expect(block(words)).toContainText('Invoices go out every month');
        await expect
          .poll(() => cli('block', 'get', made.pageId, words).block.text.s)
          .toBe('Invoices go out every month');
        expect(await read(page)).toEqual(order);
        // The click in the text has shown the list of comments again.
        const comments = page.getByRole('list', { name: 'Comment threads' });
        await expect(comments).toContainText('Which words?');

        const between = topics('revert', '--check').list;
        const back = topics('revert');
        expect(back).toMatchObject({ changed: true, topics: 2, owned: 0, stay: 0, list: between });
        await expect.poll(() => holder(page, words)).toBeUndefined();
        expect(await read(page)).toEqual(order);
        // All is as it was, but for the words that were typed.
        type Row = { id: string };
        const others = (rows: Row[]) => rows.filter(({ id }) => id !== words);
        expect(others(blocks())).toEqual(others(start));
        await expect(comments).toContainText('Which words?');
        await page.reload();
        await expect(block(words)).toContainText('Invoices go out every month');
        expect(await read(page)).toEqual(order);
        expect(topics('revert').changed).toBe(false);
        expect(errors).toEqual([]);
      },
      undefined,
      { pageStore },
    );
  });

import { readFileSync, writeFileSync, mkdirSync } from 'node:fs';
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { restartColab } from './harness/browser.js';

for (const mode of ['bytes','crash']) test('QA9730 '+mode,async()=>{
 test.setTimeout(160000);
 await withWorld(async world=>{
  const door=await startDoor(world,await freePort());
  const agent=await world.startAgent('topic-owner');
  const {context}=await pairBrowser(world,'topic-reader',{talk:true});
  const bin=world.binaries.colab;
  const cli=(...a:string[])=>JSON.parse(run(world,bin,[...a,'--json']));
  const made=cli('create','--title','Roundtrip','--structured','--no-open');
  const id=made.pageId;
  run(world,bin,['set',id,'--owner',agent.name]);
  const add=(kind:string,...a:string[])=>cli('block','insert',id,'--type',kind,...a).blockIds[0];
  const mark=['--props','{"level":2,"topic":true}'];
  const intro=add('paragraph','--text','Before λ 🦉');
  const first=add('heading','--text','Billing',...mark);
  const q=add('question','--text','Send it?','--props','{"kind":"single","choices":["Yes","No"],"description":"Why."}');
  const second=add('heading','--text','Search',...mark);
  const words=add('paragraph','--text','Query terms');
  const end=add('heading','--text','After','--props','{"level":2}');
  const card=add('card');
  const nested=add('heading','--parent',card,'--text','Nested',...mark);
  const data=Buffer.from('λ Unicode   🦉\r\n');
  const file=path.join(world.root,'notes.txt');
  writeFileSync(file,data);
  const aid=cli('attachment','attach',id,file).attachment.attachmentId;
  const linked=add('image','--props',JSON.stringify({variant:'file',files:[{name:'notes.txt',href:'colab-attachment:'+aid}]}));
  const rows=()=>cli('block','ls',id,'--all').blocks;
  const outside=()=>JSON.stringify(rows().filter((r:any)=>![first,q,second,words].includes(r.id)));
  const topic=(op:string,...a:string[])=>cli('topic',op,id,...a);
  const page=await context.newPage();
  await page.goto(new URL(made.path,door.address+'/').href);
  const node=(key:string)=>page.locator('[data-block-id="'+key+'"]').first();
  await node(q).getByLabel('Yes',{exact:true}).check();
  await node(q).getByRole('button',{name:'Send',exact:true}).click();
  const answered=node(q).getByRole('button',{name:'Change answer'});
  await expect(answered).toBeVisible();
  await expect.poll(()=>topic('convert','--check').threads).toBe(1);
  await expect.poll(()=>rows().filter((r:any)=>r.type==='todo' && r.text.s.includes('Answer to')).length,{timeout:20000}).toBe(1);
  await node(words).hover();
  await node(words).getByRole('button',{name:'Comment on block',exact:true}).click();
  const compose=page.getByRole('dialog',{name:'Annotate selection'});
  await (await annotationInput(compose)).fill('A saved comment');
  await compose.getByRole('button',{name:/^(Send|Comment)$/}).click();
  await expect(discussionThread(page)).toContainText('A saved comment');
  await expect.poll(()=>topic('convert','--check').threads).toBe(2);
  await expect.poll(()=>read(page)).toEqual(rows().map((r:any)=>r.id));
  const saved=JSON.stringify(rows()), out=outside(), order=await read(page);
  expect(JSON.parse(out)).toHaveLength(6);
  const pre=topic('convert','--check');
  expect(pre).toMatchObject({topics:2,questions:1,threads:2,files:1});
  expect(pre.inCards).toHaveLength(1);
  expect(JSON.stringify(rows())).toBe(saved);
  const check=async(stage:string)=>{
    expect(outside()).toBe(out);
    expect(topic('convert','--check').list).toBe(pre.list);
    const dest=path.join(world.root,stage);
    mkdirSync(dest);
    expect(readFileSync(cli('attachment','read',id,aid,'--output',dest).path)).toEqual(data);
    const compact=node(q).locator('.tmt-block-question-answered[aria-expanded="false"]');
    await expect(compact.or(answered)).toBeVisible();
    if(await compact.isVisible()){
      await expect(compact).toHaveText('✓Send it?Yes');
    }else{
      await expect(node(q).getByLabel('Yes',{exact:true})).toBeChecked();
      await expect(node(q).getByLabel('Yes',{exact:true})).toBeDisabled();
    }
    await expect(discussionThread(page)).toContainText('A saved comment');
    expect(await read(page)).toEqual(order);
    await page.screenshot({path:path.join(process.env.COLAB_CAPTURE_DIR!,stage+'.png')});
  };
  await check('initial');
  if(mode==='crash'){
    writeFileSync(bin+'.armed','QA');
    const result=promisify(execFile)(bin,['topic','convert',id,'--backup',path.join(world.root,'interrupted'),'--json'],{env:world.env(),timeout:30000}).then(()=>true,()=>false);
    await expect.poll(()=>existsSync(bin+'.held'),{timeout:18000}).toBe(true);
    await door.colab.kill();
    expect(await result).toBe(false);
    await restartColab(world,door);
    await world.recordColabServe();
    expect(JSON.stringify(rows())).toBe(saved);
    expect(topic('convert','--check')).toEqual(pre);
    await check('recovered');
  }
  const fresh=path.join(world.root,'fresh-conversion-copy');
  expect(existsSync(fresh)).toBe(false);
  expect(topic('convert','--backup',fresh).list).toBe(pre.list);
  expect(existsSync(path.join(fresh,'colab','space.db'))).toBe(true);
  await expect.poll(()=>holder(page,q)).toBe(first);
  await expect.poll(()=>holder(page,words)).toBe(second);
  await check('converted');
  expect(topic('revert').list).toBe(pre.list);
  await expect.poll(()=>holder(page,words)).toBeUndefined();
  await check('reverted');
  expect(JSON.stringify(rows())).toBe(saved);
 });
});
