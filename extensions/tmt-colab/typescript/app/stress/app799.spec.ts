import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, startDoor, type Door } from '../acceptance/harness/browser.js';
import { annotationInput, composerText, expectLive, expectReconnecting, openChat, openPage, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';
import type { AcceptanceWorld } from '../acceptance/harness/world.js';

/** COLAB_APPS: a folder with `app` (the same version, unpacked) and `app-a` (another build, with a mark). */
const apps = process.env.COLAB_APPS;
test.skip(!apps, 'Set COLAB_APPS');
test.afterEach(disposeActiveWorlds);

const entry = (page: Page) =>
  page.evaluate(async () => {
    const pick = (html: string) => /<script[^>]*src="([^"]+)"/.exec(html)?.[1]?.split('/').pop();
    const html = await (await fetch(location.href, { cache: 'no-store' })).text();
    const mine = document.querySelector<HTMLScriptElement>('script[type="module"][src]')?.src;
    return { mine: mine?.split('/').pop(), served: pick(html), a: html.includes('qa-layout-a'), whole: /<script[^>]*src="([^"]+)"/.exec(html)?.[1] };
  });

async function swap(world: AcceptanceWorld, door: Door, dir: string | null, meanwhile: () => Promise<void>) {
  await door.colab.stop();
  await meanwhile();
  const colab = world.spawn(`colab-serve-${Date.now()}`, world.binaries.colab, ['serve', '--json', '--no-open', ...(dir ? ['--app-dir', dir] : [])]);
  await colab.event((value) => value.state === 'mounted');
  door.colab = colab;
}

test('APPDIR a page with unsent drafts stays over the change to a local app and back', async () => {
  test.setTimeout(200_000);
  await withWorld(async (world) => {
    const door = await startDoor(world);
    const browser = await pairBrowser(world, 'the-mac', { talk: true });
    const colab = (args: string[], input?: string) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    const made = colab(['page', 'create', '--title', 'One', '--no-open']);
    const id = crypto.randomUUID();
    colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify([{ op: 'insert', type: 'paragraph', id, text: 'start' }]));
    const page = await openPage(door, browser, made);
    await expectLive(page);
    let moved = 0;
    page.on('framenavigated', (frame) => frame === page.mainFrame() && moved++);
    await openChat(page);
    const chat = async () => annotationInput(page.getByTestId('chat-panel'));
    await (await chat()).fill('An unsent draft 草稿');
    const line = page.locator(`[data-block-id="${id}"]`);
    await line.click();
    await page.keyboard.press('Meta+ArrowRight');
    let whole = 'start';
    const type = async (text: string) => { whole += text; await page.keyboard.type(text); };
    const same = async (when: string) => {
      await expectLive(page, 60_000);
      await expect(line).toHaveText(whole);
      await expect.poll(() => colab(['block', 'get', made.pageId, id]).block.base, { timeout: 30_000 }).toBe(whole);
      expect(await composerText(await chat())).toBe('An unsent draft 草稿');
      const says = await page.getByText(/new version|Reload|update/i).allInnerTexts();
      console.log(`ok   APPDIR ${when}: live, text and draft kept, loads ${moved}; ${JSON.stringify(await entry(page))}; notices ${JSON.stringify(says)}`);
    };
    await type(' a');
    await same('embedded app');
    const go = async (when: string, dir: string | null, letter: string) => {
      const began = Date.now();
      await swap(world, door, dir, async () => { await expectReconnecting(page); await type(` ${letter}`); });
      await expectLive(page, 60_000);
      console.log(`     live ${Date.now() - began} ms after the stop`);
      await type(` ${letter}2`);
      await same(when);
      expect(moved).toBe(0);
    };
    await go('same version from a folder', `${apps}/app`, 'b');
    await go('embedded again', null, 'c');
    await go('another build from a folder', `${apps}/app-a`, 'd');
    const load = async (when: string, a: boolean) => {
      await page.reload();
      await expectLive(page);
      await openChat(page);
      moved = 0;
      await same(when);
      expect((await entry(page)).a).toBe(a);
      await line.click();
      await page.keyboard.press('Meta+ArrowRight');
    };
    await load('another build, loaded again', true);
    await go('back to the embedded app', null, 'e');
    await load('embedded, loaded again', false);
  });
});
