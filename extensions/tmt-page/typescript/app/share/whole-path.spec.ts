import { expect, test, type Page } from '@playwright/test';
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { freePort, run } from '../acceptance/harness/ask.js';
import { pairBrowser, startDoor } from '../acceptance/harness/browser.js';
import type { AcceptanceWorld } from '../acceptance/harness/world.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
import {
  addFiles,
  block,
  draws,
  paragraphs,
  pasteAfter,
  Service,
  shareBuild,
  shown,
  typeAtEnd,
  visitor,
  Way,
  whole,
} from './service.js';

let service: Service;
test.beforeEach(() => {
  service = new Service();
});
test.afterEach(async () => {
  try {
    await disposeActiveWorlds();
  } finally {
    await service.stop();
  }
});

/** What an MCP client does that has only the address. */
async function agent(address: string, name: string, given: object) {
  const answer = await fetch(address, {
    method: 'POST',
    headers: {
      'content-type': 'application/json',
      accept: 'application/json, text/event-stream',
      'mcp-protocol-version': '2025-11-25',
    },
    body: JSON.stringify({
      jsonrpc: '2.0',
      id: 1,
      method: 'tools/call',
      params: { name, arguments: given },
    }),
  });
  const said = await answer.text();
  if (!answer.ok || said.includes('"isError":true')) throw new Error(`${answer.status} ${said}`);
  return said;
}

/** A clipboard of this page alone: the real one is the computer's. */
const ownClipboard = (page: Page) =>
  page.addInitScript(() =>
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: async (text: string) => Object.assign(window, { copied: text }) },
    }),
  );

/** Only a person at the computer adds a workspace, and a test is none: this is the file that their
 * command leaves (`tmt page share workspace add`). */
const addWorkspace = (world: AcceptanceWorld, address: string) =>
  writeFileSync(
    join(world.dataRoot, 'colab', 'shares.json'),
    JSON.stringify({
      workspaces: [{ name: 'home', address, key: readFileSync(service.keyFile, 'utf8').trim() }],
      default: 'home',
    }),
    { mode: 0o600 },
  );

/** The Share dialog of the owner's page. */
function sharing(home: Page) {
  const dialog = home.getByRole('region', { name: 'Share with a link' });
  return {
    dialog,
    manage: async () => {
      const actions = home.getByRole('navigation', { name: 'Page actions' });
      await actions.getByRole('button', { name: 'Share', exact: true }).click();
    },
    copy: async (kind: string) => {
      await dialog.getByRole('button', { name: `Copy: ${kind}` }).click({ timeout: 10_000 });
      await expect(dialog.getByText('The address is on the clipboard.')).toBeVisible();
      return home.evaluate(() => (window as unknown as { copied: string }).copied);
    },
  };
}

test('a page is shared, edited by two people and an agent through a kill, and comes home', async ({
  browser,
}) => {
  test.setTimeout(180_000);
  await withWorld(
    async (world) => {
      const { colab } = world.binaries;
      const json = (...args: string[]) => JSON.parse(run(world, colab, [...args, '--json']));
      const door = await startDoor(world, await freePort(), [], ['--app-dir', shareBuild.app]);
      await service.start();
      addWorkspace(world, service.base);
      const { pageId, path } = json('create', '--title', 'Plan', '--no-open');
      const insert = (text: string): string =>
        json('block', 'insert', pageId, '--type', 'paragraph', '--text', text).blockIds[0];
      const [intro, second] = [insert('Start.'), insert('More.')];

      const owner = await pairBrowser(world, 'owner');
      const home = await owner.context.newPage();
      await ownClipboard(home);
      await home.goto(new URL(path, `${door.address}/`).href);
      await expect(block(home, intro)).toContainText('Start.');
      const { dialog, manage, copy } = sharing(home);

      await manage();
      await expect(dialog).toContainText('Goes out: 1 page, 0 B.');
      await dialog.getByRole('button', { name: 'Share page' }).click();
      await expect(dialog).toContainText('Shared in home.');
      const link = await copy('Link to edit');
      await dialog.getByRole('button', { name: 'New link' }).click();
      await home.getByRole('menuitemradio', { name: 'Agent (MCP), can edit' }).click();
      await dialog.getByLabel('Name of the agent').fill('Robin');
      await dialog.getByRole('button', { name: 'Make link' }).click();
      const address = await copy('Agent (MCP), can edit Robin');

      // The page here only shows that it is shared, and takes no change.
      await home.keyboard.press('Escape');
      await expect(home.getByText(/^This page is shared\./)).toBeVisible();
      await expect(block(home, intro).locator('[contenteditable="true"]')).toHaveCount(0);
      expect(() => insert('Not now.')).toThrow(/COLAB_SHARED/);

      const [sam, kim] = await Promise.all([visitor(browser, link), visitor(browser, link)]);
      await typeAtEnd(sam, intro, ' From Sam.');
      await expect(block(kim, intro)).toContainText('Start. From Sam.');
      await typeAtEnd(kim, second, ' From Kim.');
      expect(await agent(address, 'read_page', {})).toContain('From Sam.');
      await agent(address, 'edit_blocks', {
        ops: [{ op: 'insert', type: 'paragraph', text: 'From an agent.' }],
      });
      for (const page of [sam, kim]) {
        await expect(block(page, second)).toContainText('More. From Kim.');
        await expect(page.getByText('From an agent.')).toBeVisible();
      }
      await addFiles(sam, 'point.png');
      await expect.poll(() => draws(kim, 'point.png'), { timeout: 10_000 }).toBe(true);
      const pasted = paragraphs(120, 24);
      await pasteAfter(sam, second, pasted);
      await expect.poll(async () => whole(await shown(kim), pasted)).toBe(pasted.length);

      await service.kill();
      await expect(sam.getByText('Reconnecting…')).toBeVisible();
      await typeAtEnd(sam, intro, ' Offline.');
      await service.start();
      await expect(block(kim, intro)).toContainText('Start. From Sam. Offline.', {
        timeout: 30_000,
      });
      await expect.poll(() => agent(address, 'read_page', {})).toContain('Offline.');

      await manage();
      await dialog.getByRole('button', { name: 'Stop sharing…' }).click();
      await dialog.getByRole('button', { name: 'Stop sharing', exact: true }).click();
      await expect(dialog).toContainText('Sharing has stopped. The shared text is in this page');
      for (const page of [sam, kim])
        await expect(page.getByRole('heading', { name: 'This link has ended' })).toBeVisible();
      await expect(agent(address, 'read_page', {})).rejects.toThrow(/^404/);

      await home.keyboard.press('Escape');
      await expect(home.getByText(/^This page is shared\./)).toHaveCount(0);
      await expect(block(home, intro)).toContainText('Start. From Sam. Offline.');
      await expect(block(home, second)).toContainText('More. From Kim.');
      await expect(home.getByText('From an agent.')).toBeVisible();
      await expect.poll(() => draws(home, 'point.png'), { timeout: 10_000 }).toBe(true);
      await expect.poll(async () => whole(await shown(home), pasted)).toBe(pasted.length);
      await typeAtEnd(home, intro, ' Mine again.');
      await expect
        .poll(() => json('block', 'get', pageId, intro).block.base)
        .toContain('Start. From Sam. Offline. Mine again.');
    },
    undefined,
    { colab: shareBuild.bin },
  );
});

// Remote ends each request after 15 s, and a page with large files takes longer on a busy computer.
test('a large page goes out and comes home by the dialog, however long it takes', async ({
  browser,
}) => {
  test.setTimeout(100_000);
  const way = new Way();
  try {
    await withWorld(
      async (world) => {
        const door = await startDoor(world, await freePort(), [], ['--app-dir', shareBuild.app]);
        await service.start();
        await way.open(service);
        addWorkspace(world, way.base);
        const json = (...args: string[]) =>
          JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
        const { pageId, path } = json('create', '--title', 'Large', '--no-open');
        json('block', 'insert', pageId, '--type', 'paragraph', '--text', 'Start.');
        const owner = await pairBrowser(world, 'owner');
        const home = await owner.context.newPage();
        await ownClipboard(home);
        await home.goto(new URL(path, `${door.address}/`).href);
        const { dialog, manage, copy } = sharing(home);
        /** Only Colab goes the long way; visitors open the service itself. */
        const link = async (kind: string) => (await copy(kind)).replace(way.base, service.base);
        const names = [1, 2, 3, 4, 5].map((n) => `part-${n}.bin`);
        /** Longer than a request may last, with the dialog closed and opened again meanwhile. */
        const slowly = async (begin: () => Promise<void>) => {
          way.hold();
          const from = Date.now();
          await begin();
          const goesOn = dialog.getByText('You can close this dialog');
          await expect(goesOn).toBeVisible({ timeout: 15_000 });
          await home.keyboard.press('Escape');
          await expect(dialog).toHaveCount(0);
          await manage();
          await expect(goesOn).toBeVisible();
          await home.waitForTimeout(Math.max(0, from + 17_000 - Date.now()));
          await expect(goesOn).toBeVisible();
          await expect(dialog.getByRole('alert')).toHaveCount(0);
          way.release();
        };

        await manage();
        await dialog.getByRole('button', { name: 'Share page' }).click();
        await expect(dialog).toContainText('Shared in home.');
        const sam = await visitor(browser, await link('Link to edit'));
        await sam.locator('input[type="file"]').setInputFiles(
          names.map((name, n) => ({
            name,
            mimeType: 'application/octet-stream',
            buffer: Buffer.alloc(7_600_000, n + 1),
          })),
        );
        const { page } = (await service.owner('GET', 'pages')).pages[0];
        await expect
          .poll(async () => (await service.owner('GET', `pages/${page}`)).files.length, {
            timeout: 30_000,
          })
          .toBe(5);

        await slowly(async () => {
          await dialog.getByRole('button', { name: 'Stop sharing…' }).click();
          await dialog.getByRole('button', { name: 'Stop sharing', exact: true }).click();
        });
        await expect(dialog).toContainText('Sharing has stopped.', { timeout: 60_000 });
        await expect(dialog).toContainText('5 files, 38 MB');

        await slowly(() => dialog.getByRole('button', { name: 'Share page' }).click());
        await expect(dialog).toContainText('Shared in home.', { timeout: 60_000 });
        const kim = await visitor(browser, await link('Link to edit'));
        for (const name of names) await expect(kim.getByText(name)).toBeVisible();
      },
      undefined,
      { colab: shareBuild.bin },
    );
  } finally {
    way.close();
  }
});

test('what is typed while the page gets shared elsewhere stays in view', async () => {
  test.setTimeout(90_000);
  await withWorld(
    async (world) => {
      const json = (...args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
      const door = await startDoor(world, await freePort(), [], ['--app-dir', shareBuild.app]);
      await service.start();
      addWorkspace(world, service.base);
      const { pageId, path } = json('create', '--title', 'Plan', '--no-open');
      const intro = json('block', 'insert', pageId, '--type', 'paragraph', '--text', 'Start.')
        .blockIds[0];
      const owner = await pairBrowser(world, 'owner');
      const [writer, other] = [await owner.context.newPage(), await owner.context.newPage()];
      for (const page of [writer, other]) {
        await page.goto(new URL(path, `${door.address}/`).href);
        await expect(block(page, intro)).toContainText('Start.');
      }
      await typeAtEnd(writer, intro, ' Before.');
      await expect(block(other, intro)).toContainText('Start. Before.');
      const { dialog, manage } = sharing(other);
      await manage();
      await dialog.getByRole('button', { name: 'Share page' }).click();
      await expect(dialog).toContainText('Shared in home.');

      // Nothing tells this window, and nobody comes back to it.
      await expect(writer.getByText(/^This page is shared\./)).toHaveCount(0);
      await writer.keyboard.type(' Not lost.');
      await expect(writer.getByText(/^This page is shared\./)).toBeVisible();
      await expect(writer.getByText('Start. Before. Not lost.')).toBeVisible();
      await expect(writer.getByRole('button', { name: 'Copy', exact: true })).toBeVisible();
      await expect(writer.locator('[contenteditable="true"]')).toHaveCount(0);

      await dialog.getByRole('button', { name: 'Stop sharing…' }).click();
      await dialog.getByRole('button', { name: 'Stop sharing', exact: true }).click();
      await expect(dialog).toContainText('Sharing has stopped.');
      await writer.reload();
      await writer.getByRole('button', { name: 'Keep and continue' }).click();
      await expect(block(other, intro)).toContainText('Start. Before. Not lost.');
    },
    undefined,
    { colab: shareBuild.bin },
  );
});

for(const confirmed of [true,false]) test('QA9730 guest and owner during sharing confirmed='+confirmed, async ({
  browser,
}) => {
  test.setTimeout(180_000);
  await withWorld(
    async (world) => {
      const { colab } = world.binaries;
      const json = (...args: string[]) => JSON.parse(run(world, colab, [...args, '--json']));
      const door = await startDoor(world, await freePort(), [], ['--app-dir', shareBuild.app]);
      await service.start();
      addWorkspace(world, service.base);
      const { pageId, path } = json('create', '--title', 'Plan', '--no-open');
      const insert = (text: string): string =>
        json('block', 'insert', pageId, '--type', 'paragraph', '--text', text).blockIds[0];
      const [intro, second] = [insert('Start.'), insert('More.')];

      const marked=json('block','insert',pageId,'--type','heading','--text','Billing','--props','{"level":2,"topic":true}').blockIds[0];
      insert('Invoice');
      const owner = await pairBrowser(world, 'owner');
      const home = await owner.context.newPage();
      await ownClipboard(home);
      await home.goto(new URL(path, `${door.address}/`).href);
      await expect(block(home, intro)).toContainText('Start.');
      const { dialog, manage, copy } = sharing(home);

      await manage();
      await expect(dialog).toContainText('Goes out: 1 page, 0 B.');
      await dialog.getByRole('button', { name: 'Share page' }).click();
      await expect(dialog).toContainText('Shared in home.');
      const link = await copy('Link to edit');

      const sam=await visitor(browser,link);
      await expect(block(sam,marked)).toContainText('Billing');
      await home.keyboard.press('Escape');
      const backup=join(world.root,'while-away');
      expect(()=>json('topic','convert',pageId,'--backup',backup)).toThrow(/COLAB_SHARED/);
      expect(()=>json('topic','revert',pageId)).toThrow(/COLAB_SHARED/);
      const other=confirmed?await visitor(browser,link):null;
      if(other) await expect(block(other,intro)).toContainText('Start.');
      await typeAtEnd(sam,intro,' From Sam.');
      await expect(block(sam,intro)).toContainText('From Sam.');
      if(other) await expect(block(other,intro)).toContainText('From Sam.');
      const shot=(page:Page,name:string)=>page.screenshot({path:process.env.COLAB_CAPTURE_DIR+'/'+name+'-'+confirmed+'.png'});
      await shot(sam,'shared');
      await manage();
      await dialog.getByRole('button', { name: 'Stop sharing…' }).click();
      await dialog.getByRole('button', { name: 'Stop sharing', exact: true }).click();
      await expect(dialog).toContainText('Sharing has stopped. The shared text is in this page');
      await expect(sam.getByRole('heading',{name:'This link has ended'})).toBeVisible();
      await home.keyboard.press('Escape');
      await expect(home.getByText(/^This page is shared\./)).toHaveCount(0);
      await shot(home,'home');
      await shot(sam,'ended');
      console.log('returned paragraph',json('block','get',pageId,intro).block.base);
      await expect(block(home,intro)).toContainText('From Sam.');
      const rows=()=>JSON.stringify(json('block','ls',pageId,'--all').blocks);
      const before=rows();
      expect(json('topic','convert',pageId,'--backup',join(world.root,'home')).topics).toBe(1);
      await expect(block(home,intro)).toContainText('From Sam.');
      expect(json('topic','revert',pageId).topics).toBe(1);
      expect(rows()).toBe(before);
    },undefined,{colab:shareBuild.bin});
});
