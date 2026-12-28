import {commentsClose} from '../test/comments-region.js';
import { mkdirSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { annotationInput, composerText, freePort, run } from './harness/ask.js';
import { pairBrowser, restartColab, startDoor } from './harness/browser.js';
import { until } from './harness/process.js';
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

for(const size of [390,1440]) test(size+' a topic put into another one leaves a link there, and gets another agent', async () => {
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
    await page.setViewportSize({width:size,height:900});
    const errors: string[] = [];
    page.on('pageerror', (error) => errors.push(error.message));
    await page.goto(new URL(made.path, `${door.address}/`).href);
    await expect.poll(() => drawn(page)).toEqual(start);
    const block = (id: string) => page.locator(`[data-block-id="${id}"]`).first();
    // From the list: a block that the page has drawn and not saved yet is only missing there, where
    // `block get` ends with an error, and that ends a poll (#9741).
    const saved = (id: string) =>
      cli('block', 'ls', made.pageId).blocks.find((block: { id: string }) => block.id === id);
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
        .poll(() => saved(id!)?.text)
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
    if (captures) await page.screenshot({ path: path.join(captures, size+'-link-drag.png') });
    await page.mouse.up();
    const link = await linked();
    await expect(page.getByText('so a link was added')).toBeVisible();
    await capture(page, 'link'); await page.setViewportSize({width:size,height:900});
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
      if (name === topicAgent.name) {
        await dialog.locator('input').fill('topic-ag');
        await expect(dialog.getByRole('button',{name:pageAgent.name,exact:true})).toHaveCount(0);
        await capture(page, 'agent');
        await page.setViewportSize({width:size,height:900});
      }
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
    await page.screenshot({path:path.join(captures!,size+'-archived.png')});
    await page.reload();
    await opens(address);
    await restartColab(world, door);
    await opens(address);
    await opens(`/page/${search}`);
    expect(errors).toEqual([]);
  });
});

for (const pageStore of [false, true])
  test(`what is asked in a topic goes to its agent, and a cut topic is not pasted into another one's own page, page store ${pageStore}`, async () => {
    test.setTimeout(180_000);
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort());
        const pageAgent = await world.startAgent('page-agent');
        const topicAgent = await world.startAgent('topic-agent');
        const { context } = await pairBrowser(world, 'topic-asks', { talk: true });
        await context.grantPermissions(['clipboard-read', 'clipboard-write']);
        const cli = (...args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
        const made = cli('create', '--title', 'Plan', '--structured', '--no-open') as {
          pageId: string;
          path: string;
        };
        run(world, world.binaries.colab, ['set', made.pageId, '--owner', pageAgent.name]);
        const add = (type: string, words: string, ...more: string[]): string =>
          cli('block', 'insert', made.pageId, '--type', type, '--text', words, ...more).blockIds[0];
        const ask = (title: string) =>
          add(
            'question',
            title,
            '--props',
            JSON.stringify({ kind: 'single', choices: ['Yes', 'No'], description: 'Why.' }),
          );
        const billing = add('heading', 'Billing');
        const invoices = add('paragraph', 'Invoices go out monthly.');
        const first = ask('Send them by mail?');
        const second = ask('Number them?');
        const search = add('heading', 'Search');
        const words = add('paragraph', 'It finds words.');
        for (const topic of [billing, search]) cli('block', 'topic', made.pageId, topic);
        const props = (change: object) =>
          run(
            world,
            world.binaries.colab,
            ['block', 'batch', made.pageId, '--file', '-', '--json'],
            JSON.stringify([{ op: 'props', id: billing, ...change }]),
          );
        props({ set: { owner: { id: topicAgent.id, name: topicAgent.name } } });

        const comment = async (page: Page, id: string, to: string, body: string) => {
          const block = page.locator(`[data-block-id="${id}"]`).first();
          if(page.viewportSize()?.width===390){
            await block.click();
            await block.getByRole('button',{name:'Block actions',exact:true}).click({timeout:6000});
            await page.getByRole('menu',{name:'Block actions'}).getByRole('menuitem',{name:'Comment',exact:true}).click();
          } else {
          await block.hover();
          await block
            .getByRole('button', { name: 'Comment on block', exact: true })
            .first()
            .click();
          }
          const window = page.getByRole('dialog', { name: 'Annotate selection' });
          const input = await annotationInput(window, to);
          await expect.poll(() => composerText(input)).toBe(`@${to} `);
          await input.pressSequentially(body);
          await window.getByRole('button', { name: 'Comment', exact: true }).click();
        };
        const answer = async (page: Page, id: string) => {
          const card = page.locator(`[data-block-id="${id}"]`);
          await card.getByLabel('Yes', { exact: true }).check();
          await card.getByRole('button', { name: 'Send', exact: true }).click();
          await expect(card.getByRole('button', { name: 'Change answer' })).toBeVisible();
        };
        const got = async (agent: typeof topicAgent, count: number, words: string) => {
          await until(() => agent.received().length >= count, `${agent.name} got: ${words}`);
          expect(agent.received()).toHaveLength(count);
          expect(agent.received().at(-1)!.message).toContain(words);
        };

        // On the page: the topic's agent in the topic, the page's outside it.
        const page = await context.newPage();
        await page.goto(new URL(made.path, `${door.address}/`).href);
        if(!pageStore) await page.setViewportSize({width:390,height:900});
        await comment(page, invoices, topicAgent.name, 'On the page');
        await got(topicAgent, 1, 'On the page');
        if(!pageStore) {
          await commentsClose(page,'discussion').click();
          await page.setViewportSize({width:1440,height:900});
        }
        await answer(page, first);
        await got(topicAgent, 2, 'Send them by mail?');
        await comment(page, words, pageAgent.name, 'Outside');
        await got(pageAgent, 1, 'Outside');

        // On its own.
        const alone = await context.newPage();
        const code = (id: string) => `/page/T-${id.replaceAll('-', '').slice(0, 6).toUpperCase()}`;
        await alone.goto(new URL(code(billing), `${door.address}/`).href);
        await comment(alone, invoices, topicAgent.name, 'On its own');
        await got(topicAgent, 3, 'On its own');
        await answer(alone, second);
        await got(topicAgent, 4, 'Number them?');

        // Both answers are there again in each view after a reload.
        for (const [name, view] of Object.entries({ page, alone })) {
          await view.bringToFront();
          await view.reload();
          await expect.soft(view.locator('.tmt-block-question-answered'), name).toHaveCount(2);
        }

        // Cut on the page, and pasted into the other topic where that is alone: it says why not.
        const title = page.locator(`[data-block-id="${search}"]`).first();
        await title.getByText('Search', { exact: true }).click();
        await page.keyboard.press('Escape');
        await page.keyboard.press('ControlOrMeta+x');
        await expect(page.locator(`[data-block-id="${words}"]`)).toHaveCount(0);
        const before = await drawn(alone);
        await expect
          .poll(() => cli('block', 'ls', made.pageId).blocks.map(({ id }: { id: string }) => id))
          .not.toContain(search);
        await alone.bringToFront();
        for (const editing of [true, false]) {
          await alone.locator(`[data-block-id="${invoices}"]`).click();
          if (!editing) await alone.keyboard.press('Escape');
          await alone.keyboard.press('ControlOrMeta+v');
          await expect(alone.getByText('“Search” was cut from this topic’s page')).toBeVisible();
          expect(await drawn(alone)).toEqual(before);
          await capture(alone, 'cut-here');
          await alone.reload();
          await expect.poll(() => drawn(alone)).toEqual(before);
        }
        await page.bringToFront();
        await page.keyboard.press('ControlOrMeta+z');
        await expect(page.locator(`[data-block-id="${words}"]`)).toBeVisible();
        await expect(page.locator(`[data-block-id="${words}"]`)).toContainText('It finds words.');

        // Without an agent of its own it is the page's again.
        props({ unset: ['owner'] });
        await comment(page, invoices, pageAgent.name, 'As the page');
        await got(pageAgent, 2, 'As the page');
        expect(topicAgent.received()).toHaveLength(4);
      },
      undefined,
      { pageStore },
    );
  });

test('QA425 move topic at root and paste it back',async()=>{
 await withWorld(async world=>{
   const door=await startDoor(world,await freePort());
   const {context}=await pairBrowser(world,'move-topic',{talk:true});
   await context.grantPermissions(['clipboard-read','clipboard-write']);
   const cli=(...args:string[])=>JSON.parse(run(world,world.binaries.colab,[...args,'--json']));
   const made=cli('create','--title','Move plan','--structured','--no-open');
   const add=(type:string,text:string)=>cli('block','insert',made.pageId,'--type',type,'--text',text).blockIds[0];
   const a=add('paragraph','Alpha'), b=add('paragraph','Bravo'), t=add('heading','Search'), w=add('paragraph','Inside');
   cli('block','topic',made.pageId,t);
   const p=await context.newPage();
   await p.goto(new URL(made.path,door.address).href);
   const block=(id:string)=>p.locator('[data-block-id="'+id+'"]').first();
   await expect.poll(()=>drawn(p)).toEqual([a,b,t,t+'/'+w]);
   await block(t).getByText('Search',{exact:true}).hover();
   const grip=(await block(t).locator('[data-grip]').first().boundingBox())!;
   const target=(await block(b).boundingBox())!;
   const x=grip.x+grip.width/2;
   await p.mouse.move(x,grip.y+grip.height/2);
   await p.mouse.down();
   await p.mouse.move(x,target.y+2,{steps:14});
   await p.mouse.up();
   await expect.poll(()=>drawn(p)).toEqual([a,t,t+'/'+w,b]);
   await block(t).getByText('Search',{exact:true}).click();
   await p.keyboard.press('Escape');
   await p.keyboard.press('ControlOrMeta+x');
   await expect.poll(()=>drawn(p)).toEqual([a,b]);
   await block(b).click();
   await p.keyboard.press('Escape');
   await p.keyboard.press('ControlOrMeta+v');
   await expect.poll(()=>drawn(p)).toEqual([a,b,t,t+'/'+w]);
   await expect.poll(()=>cli('block','get',made.pageId,t).block.parent).toBe('root');
 });
});
