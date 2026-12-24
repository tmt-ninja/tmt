import { expect, test, type Page } from '@playwright/test';
import { readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { freePort, run } from '../acceptance/harness/ask.js';
import { pairBrowser, startDoor } from '../acceptance/harness/browser.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
import { addFiles, block, draws, Service, shareBuild, typeAtEnd, visitor } from './service.js';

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
      // Only a person at the computer adds a workspace, and a test is none: this is the file that
      // their command leaves (`tmt colab share workspace add`).
      writeFileSync(
        join(world.dataRoot, 'colab', 'shares.json'),
        JSON.stringify({
          workspaces: [
            {
              name: 'home',
              address: service.base,
              key: readFileSync(service.keyFile, 'utf8').trim(),
            },
          ],
          default: 'home',
        }),
        { mode: 0o600 },
      );
      const { pageId, path } = json('page', 'create', '--title', 'Plan', '--no-open');
      const insert = (text: string): string =>
        json('block', 'insert', pageId, '--type', 'paragraph', '--text', text).blockIds[0];
      const [intro, second] = [insert('Start.'), insert('More.')];

      const owner = await pairBrowser(world, 'owner');
      const home = await owner.context.newPage();
      await ownClipboard(home);
      await home.goto(new URL(path, `${door.address}/`).href);
      await expect(block(home, intro)).toContainText('Start.');
      const dialog = home.getByRole('region', { name: 'Share with a link' });
      const manage = async () => {
        const actions = home.getByRole('navigation', { name: 'Page actions' });
        await actions.getByRole('button', { name: 'More', exact: true }).click();
        await actions.getByRole('menuitem', { name: /^Share…/ }).click();
      };
      const copy = async (kind: string) => {
        await dialog.getByRole('button', { name: `Copy: ${kind}` }).click();
        await expect(dialog.getByText('The address is on the clipboard.')).toBeVisible();
        return home.evaluate(() => (window as unknown as { copied: string }).copied);
      };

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
      await typeAtEnd(home, intro, ' Mine again.');
      await expect
        .poll(() => json('block', 'get', pageId, intro).block.base)
        .toContain('Start. From Sam. Offline. Mine again.');
    },
    undefined,
    { colab: shareBuild.bin },
  );
});
