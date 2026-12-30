import fs from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { freePort, run } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

// #9728: the numbers of Work come from the statuses and the times of the owner's list.
test.afterEach(disposeActiveWorlds);

/** The numbers over the page rows: in progress, waiting on you, blocked, done in 7 days. */
const numbers = (page: Page) =>
  page.getByRole('list', { name: 'Now', exact: true }).getByRole('listitem').allInnerTexts();
const counts = (working: number, needs: number, blocked: number, done: number) => [
  `${working}\nPages in progress`,
  `${needs}\nPages waiting on you`,
  `${blocked}\nBlocked pages`,
  `${done}\nPages done in 7 days`,
];

test('Work counts the pages in progress, blocked and done, and follows a page that opens again', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('codex-builder', { driver: 'codex', gated: true });
    const { page } = await pairBrowser(world, 'work-numbers');
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    cli('project', 'create', 'research');
    const create = (title: string, ...todos: boolean[]) => {
      const id = cli('create', '--title', title, '--project', 'research', '--no-open')
        .pageId as string;
      const blocks = todos.map((checked, i) => {
        const [block] = cli('block', 'insert', id, '--type', 'todo', '--text', `Step ${i + 1}`)
          .blockIds as string[];
        if (checked) cli('block', 'props', id, block, '--set', 'checked=true');
        return block;
      });
      return { id, blocks };
    };
    const blocked = create('Buy the sensor', false);
    cli('set', blocked.id, '--blocked', 'No budget yet');
    const done = create('Write the plan', true, true);
    const open = create('Name the samples', false);
    const working = create('Build the reader', false);
    cli('set', working.id, '--owner', agent.name);

    // The agent has a turn of its own and does not end it.
    const sent = await world.tmt(['talk', agent.name, 'Build the reader', '--detach', '--json']);
    expect(sent.code, sent.stderr).toBe(0);
    const status = JSON.stringify({
      version: 1,
      operation: 'identities.status',
      input: { identityIds: [agent.id] },
    });
    await expect
      .poll(async () => (await world.tmt(['api'], { stdin: status })).stdout, {
        message: 'Core knows that the agent works',
      })
      .toContain('"state":"working"');

    const work = new URL('/page/?view=pages&project=research', door.origin).href;
    await page.goto(work);
    const row = (title: string) =>
      page.locator('.work-home-page-row').filter({ has: page.getByRole('link', { name: title }) });
    const mark = (title: string) => row(title).locator('.tmt-ui-work-dot');
    await expect.poll(() => numbers(page)).toEqual(counts(1, 0, 1, 1));
    await expect(mark('Build the reader')).toHaveAttribute('data-state', 'working');
    await expect(mark('Buy the sensor')).toHaveAttribute('data-state', 'blocked');
    await expect(mark('Name the samples')).toHaveAttribute('data-state', 'discussing');
    await expect(row('Buy the sensor')).toContainText('Blocked: No budget yet');

    // What is in progress or blocked is under Now, and what is done is in no list of the order.
    await page.getByRole('button', { name: 'Project order', exact: true }).click();
    const keys = (name: string) =>
      page
        .getByRole('region', { name, exact: true })
        .locator('[data-order-key]')
        .evaluateAll((rows) => rows.map((entry) => entry.getAttribute('data-order-key')));
    const pagesOf = async (name: string) =>
      (await keys(name)).filter((key) => !key!.includes(':')).sort();
    await expect.poll(() => pagesOf('Now')).toEqual([blocked.id, working.id].sort());
    expect(await pagesOf('No preference')).toEqual([open.id]);

    // A page that opens again, and one that is free again, leave their numbers.
    cli('block', 'props', done.id, done.blocks[0]!, '--set', 'checked=false');
    await page.goto(work);
    await expect.poll(() => numbers(page)).toEqual(counts(1, 0, 1, 0));
    await expect(mark('Write the plan')).toHaveAttribute('data-state', 'discussing');
    cli('set', blocked.id, '--clear-blocked');
    cli('block', 'props', done.id, done.blocks[0]!, '--set', 'checked=true');
    await page.reload();
    await expect.poll(() => numbers(page)).toEqual(counts(1, 0, 0, 1));

    // Only GitHub knows the state of a page with a pull request. It is in none of the numbers, and
    // the line under them says so for as long as that is true.
    const line = page.locator('.work-home-view-bar');
    await expect(line).toHaveText('Sorted by attention');
    const pull = create('Check the parts', false);
    const address = 'https://github.com/example/project/pull/42';
    const [link] = cli('block', 'insert', pull.id, '--type', 'paragraph', '--text', address)
      .blockIds as string[];
    await page.reload();
    await expect(mark('Check the parts')).toHaveAttribute('data-state', 'unchecked');
    await expect(line).toHaveText('Sorted by attention1 page not checked yet');
    expect(await numbers(page)).toEqual(counts(1, 0, 0, 1));
    cli('block', 'delete', pull.id, link!);
    await page.reload();
    await expect(mark('Check the parts')).toHaveAttribute('data-state', 'discussing');
    await expect(line).toHaveText('Sorted by attention');

    // The agent ends its turn: its page is in progress no more.
    fs.writeFileSync(path.join(agent.gate, 'turn.release'), '');
    await expect
      .poll(
        async () => {
          await page.reload();
          await expect(mark('Build the reader')).toBeVisible();
          return mark('Build the reader').getAttribute('data-state');
        },
        { timeout: 30_000 },
      )
      .not.toBe('working');
  });
});

test('QA427 rapid Work counts the pages in progress, blocked and done, after two reloads', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const agent = await world.startAgent('codex-builder', { driver: 'codex', gated: true });
    const { page } = await pairBrowser(world, 'work-numbers');
    const cli = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    cli('project', 'create', 'research');
    const create = (title: string, ...todos: boolean[]) => {
      const id = cli('create', '--title', title, '--project', 'research', '--no-open')
        .pageId as string;
      const blocks = todos.map((checked, i) => {
        const [block] = cli('block', 'insert', id, '--type', 'todo', '--text', `Step ${i + 1}`)
          .blockIds as string[];
        if (checked) cli('block', 'props', id, block, '--set', 'checked=true');
        return block;
      });
      return { id, blocks };
    };
    const blocked = create('Buy the sensor', false);
    cli('set', blocked.id, '--blocked', 'No budget yet');
    const done = create('Write the plan', true, true);
    const open = create('Name the samples', false);
    const working = create('Build the reader', false);
    cli('set', working.id, '--owner', agent.name);

    const work = new URL('/page/?view=pages&project=research', door.origin).href;
    const log:number[]=[];
    page.on('request',r=>{if(r.url().endsWith('/api/work-activity'))log.push(Date.now())});
    const idle=page.waitForResponse(r=>r.url().endsWith('/api/work-activity')&&r.ok());
    await page.goto(work);
    const initial=(await (await idle).json()).owners[agent.id];
    console.log('QA427 initial',initial);
    await expect.poll(()=>numbers(page)).toEqual(counts(0,0,1,1));
    world.onFailure(async()=>{await page.screenshot({path:process.env.CAP_DIR+'/failure-'+test.info().repeatEachIndex+'.png'})});
    // The agent has a turn of its own and does not end it.
    const sent = await world.tmt(['talk', agent.name, 'Build the reader', '--detach', '--json']);
    expect(sent.code, sent.stderr).toBe(0);
    const status = JSON.stringify({
      version: 1,
      operation: 'identities.status',
      input: { identityIds: [agent.id] },
    });
    await expect
      .poll(async () => (await world.tmt(['api'], { stdin: status })).stdout, {
        message: 'Core knows that the agent works',
      })
      .toContain('"state":"working"');

    const started=page.waitForRequest(r=>r.url().endsWith('/api/work-activity'));
    await page.reload({waitUntil:'domcontentloaded'});
    await started;
    await page.reload({waitUntil:'domcontentloaded'});
    const row = (title: string) =>
      page.locator('.work-home-page-row').filter({ has: page.getByRole('link', { name: title }) });
    const mark = (title: string) => row(title).locator('.tmt-ui-work-dot');
    await expect.poll(() => numbers(page)).toEqual(counts(1, 0, 1, 1));
    await expect(mark('Build the reader')).toHaveAttribute('data-state', 'working');
    console.log('QA427 recovered',await numbers(page),log.map(t=>t-log[0]));
    await page.screenshot({path:process.env.CAP_DIR+'/work-'+test.info().repeatEachIndex+'.png'});
    await expect(mark('Buy the sensor')).toHaveAttribute('data-state', 'blocked');
    await expect(mark('Name the samples')).toHaveAttribute('data-state', 'discussing');
    await expect(row('Buy the sensor')).toContainText('Blocked: No budget yet');

    fs.writeFileSync(path.join(agent.gate, 'turn.release'), '');
  });
});
