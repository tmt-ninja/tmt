import { expect, test, type Page } from '@playwright/test';
import { openReaderLink, pairBrowser, restartColab, startDoor } from './harness/browser.js';
import { expectReconnecting, freePort, run } from './harness/ask.js';
import type { AcceptanceWorld } from './harness/world.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { textEnd } from './harness/structured-page.js';

test.afterEach(disposeActiveWorlds);

/** The messages that this tab sent, by type, and on a failure the kinds of all its messages. */
function sent(world: AcceptanceWorld, page: Page, name: string) {
  const frames: Record<string, unknown>[] = [];
  const kinds: string[] = [];
  page.on('websocket', (socket) => {
    kinds.push('open');
    socket.on('close', () => kinds.push('closed'));
    const heard = (payload: string | Buffer, from: string) => {
      if (typeof payload !== 'string') return;
      const frame = JSON.parse(payload) as Record<string, unknown>;
      if (typeof frame.type !== 'string' || frame.type === 'ack') return;
      kinds.push(`${from}${frame.type}${typeof frame.code === 'string' ? ` ${frame.code}` : ''}`);
      if (from === '>') frames.push(frame);
    };
    socket.on('framesent', ({ payload }) => heard(payload, '>'));
    socket.on('framereceived', ({ payload }) => heard(payload, '<'));
  });
  page.on('pageerror', (error) => kinds.push(`error: ${error.message}`));
  world.onFailure(async () => console.log(`${name}: ${kinds.slice(-80).join(' ')}`));
  return (type: string) => frames.filter((frame) => frame.type === type);
}

// The page store (#8101): tabs type into one paragraph at once and see each other's letters, a
// command reads what is not written back yet, nothing is lost or doubled over a serve restart, and
// undo takes back only this tab's typing.
test('two browsers type into one paragraph of the page store', async () => {
  test.setTimeout(240_000);
  await withWorld(
    async (world) => {
      const door = await startDoor(world, await freePort());
      // The executable ends when anything goes wrong in the page store, and says what.
      door.colab.child.stderr.on('data', (chunk: Buffer) => {
        const line = /FAIL: page store: .*/.exec(chunk.toString());
        if (line) console.log(line[0]);
      });
      const first = await pairBrowser(world, 'pages-first');
      const second = await pairBrowser(world, 'pages-second');
      const colab = world.binaries.colab;
      const json = (args: string[]) => JSON.parse(run(world, colab, [...args, '--json'])) as never;
      const { pageId, path } = json(['page', 'create', '--title', 'Together', '--no-open']) as {
        pageId: string;
        path: string;
      };
      const { blockIds } = json([
        'block',
        'insert',
        pageId,
        '--type',
        'paragraph',
        '--text',
        'middle',
      ]) as { blockIds: string[] };
      const id = blockIds[0]!;
      const stored = () =>
        (json(['block', 'get', pageId, id]) as { block: { base: string } }).block.base;

      json(['share', 'mode', pageId, 'link', '--yes']);
      const { readerPath } = json(['share', 'link', 'add', pageId, '--yes']) as {
        readerPath: string;
      };

      const open = async (browser: typeof first) => {
        const page = await browser.context.newPage();
        const frames = sent(world, page, browser.name);
        await page.goto(new URL(path, `${door.address}/`).href);
        const block = page.locator(`[data-block-id="${id}"]`);
        await expect(block).toContainText('middle');
        await expect.poll(() => frames('page-join').length).toBeGreaterThan(0);
        return { page, frames, block, text: block.locator('[contenteditable="true"]') };
      };
      const [a, b] = [await open(first), await open(second)];
      const reader = await openReaderLink(world, door, readerPath, 'pages-reader');
      const read = reader.page.frameLocator('main iframe');
      await expect(read.getByText('middle', { exact: true })).toBeVisible({ timeout: 30_000 });
      await a.block.click();
      await b.block.click();
      await a.text.press('Home');
      await b.text.press(textEnd);
      const [before, after] = ['typed in front of ', ' and typed behind it'];
      await Promise.all([
        a.text.pressSequentially(before, { delay: 30 }),
        b.text.pressSequentially(after, { delay: 30 }),
      ]);
      const both = `${before}middle${after}`;
      for (const tab of [a, b]) await expect(tab.text).toHaveText(both);
      await expect(read.getByText(both, { exact: true })).toBeVisible();
      // A command reads it at once, and every letter went out as one ordered change.
      expect(stored()).toBe(both);
      for (const tab of [a, b]) {
        expect(tab.frames('page-change').length).toBeGreaterThan(0);
        expect(tab.frames('blocks')).toHaveLength(0);
      }

      // Chinese letters that are being composed stay whole while the other tab types.
      await a.text.press('Home');
      const ime = await a.page.context().newCDPSession(a.page);
      const compose = (text: string) =>
        ime.send('Input.imeSetComposition', { text, selectionStart: 2, selectionEnd: 2 });
      await compose('ㄓㄨ');
      await b.text.press(textEnd);
      await b.text.pressSequentially('.', { delay: 30 });
      // The other tab shows the letter of this one once the change went around.
      await expect(read.getByText(`${both}.`, { exact: false })).toBeVisible();
      await compose('ㄓㄨㄥ');
      await ime.send('Input.insertText', { text: '中' });
      const composed = `中${both}.`;
      for (const tab of [a, b]) await expect(tab.text).toHaveText(composed);
      expect(stored()).toBe(composed);

      // What a command writes goes between the letters of the open tabs.
      json(['block', 'text', pageId, id, '--find', 'middle', '--replace', 'centre']);
      const edited = composed.replace('middle', 'centre');
      for (const tab of [a, b]) await expect(tab.text).toHaveText(edited);

      // The serve restarts while one tab types on.
      await restartColab(world, door, async () => {
        await expectReconnecting(b.page);
        await b.text.press(textEnd);
        await b.text.pressSequentially(', also away');
      });
      const away = `${edited}, also away`;
      for (const tab of [a, b]) await expect(tab.text).toHaveText(away, { timeout: 30_000 });
      await expect.poll(stored, { timeout: 30_000 }).toBe(away);

      // Enter, and undo of it, reach the other tab too.
      await b.text.press(textEnd);
      await b.page.keyboard.press('Enter');
      await b.page.keyboard.type('next');
      await expect(a.page.locator('[data-block-id]').filter({ hasText: /^next$/ })).toBeVisible();
      const undo = process.platform === 'darwin' ? 'Meta+z' : 'Control+z';
      await b.page.keyboard.press(undo);
      await b.page.keyboard.press(undo);
      await expect(a.page.locator('[data-block-id]').filter({ hasText: /^next$/ })).toHaveCount(0);
      await expect(a.text).toHaveText(away);
      expect(stored()).toBe(away);
    },
    undefined,
    { pageStore: true },
  );
});
