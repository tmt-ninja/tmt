import { expect, test } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { createPage, expectLive, freePort, openPage, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';

test.skip(!process.env.COLAB_770, 'Set COLAB_770=1');
test.afterEach(disposeActiveWorlds);

test('switching tabs for a minute stays below 120 signed calls', async () => {
  test.setTimeout(200_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    await restartColab(world, door, async () => {
      run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']);
    });
    const colab = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    const agent = await world.startAgent('tab-agent');
    const ids: string[] = [];
    let first: any;
    for (const [n, count] of [[0, 600], [1, 30]] as const) {
      const made = colab(['page', 'create', '--title', `Blocks ${n}`, '--no-open']);
      first ??= made;
      ids.push(made.pageId);
      for (let at = 0; at < count; at += 100)
        colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify(Array.from({ length: Math.min(100, count) }, (_, i) => ({ op: 'insert', type: 'paragraph', text: `Text ${n} ${at + i}` }))));
    }
    for (const n of [0, 1]) ids.push((createPage(world, `Sheet ${n}`, `<h1>Sheet ${n}</h1>`, agent.pane) as any).pageId);
    const browser = await pairBrowser(world, 'tabs');
    const calls: string[] = [];
    const refused: number[] = [];
    browser.context.on('request', (request) => {
      if (request.method() === 'POST' && new URL(request.url()).pathname.endsWith('/append')) calls.push((() => { try { return String(request.postDataJSON()?.operation); } catch { return 'other'; } })());
    });
    browser.context.on('response', (response) => { if (response.status() === 429) refused.push(429); });
    const windows = [];
    for (let n = 0; n < 2; n++) {
      const page = await browser.context.newPage();
      const url = new URL(first.path, door.origin);
      url.searchParams.set('tabs', ['-', ...ids.slice(1)].join(','));
      await page.goto(url.href);
      await expect(page.locator('[data-document-tab]')).toHaveCount(4);
      windows.push(page);
    }
    for (const [what, seconds, wait, pages] of [['one window, once a second', 30, 1000, windows.slice(0, 1)], ['two windows, three times a second', 60, 333, windows]] as const) {
      calls.length = 0;
      const end = Date.now() + seconds * 1000;
      let switched = 0;
      await Promise.all(pages.map(async (page, w) => {
        for (let n = w; Date.now() < end; n++) {
          const began = Date.now();
          await page.locator(`[data-document-tab="${ids[n % 4]}"]`).click();
          switched++;
          await page.waitForTimeout(Math.max(0, wait - (Date.now() - began)));
        }
      }));
      const kinds = Object.entries(calls.reduce((all: Record<string, number>, one) => ({ ...all, [one]: (all[one] ?? 0) + 1 }), {}));
      console.log(`     walk, ${what}: ${switched} switches, ${calls.length} calls in ${seconds} s ${JSON.stringify(kinds)}, refused ${refused.length}`);
      expect((calls.length * 60) / seconds).toBeLessThan(120);
    }
    expect(refused).toHaveLength(0);
    await windows[0]!.locator(`[data-document-tab="${ids[0]}"]`).click();
    await expect(windows[0]!.getByText('Text 0 0', { exact: true })).toBeVisible();
    console.log('ok   the page with 600 blocks shows after all of it');
  });
});

test('large batches, and a large paste with the page store off', async () => {
  test.setTimeout(100_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const colab = (args: string[], input?: string) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    const browser = await pairBrowser(world, 'large');
    const make = () => colab(['page', 'create', '--title', 'Large', '--no-open']);
    const batch = (page: any, count: number, size: number) =>
      colab(['block', 'batch', page.pageId, '--file', '-'], JSON.stringify(Array.from({ length: count }, (_, n) => ({ op: 'insert', type: 'paragraph', text: `${n} `.padEnd(size, 'words ') + '.' }))));
    const texts = (page: any): string[] => colab(['block', 'ls', page.pageId]).blocks.map(({ text }: any) => text?.s ?? text);
    // Page store off, as a new space has it.
    expect(colab(['settings']).pageStore.state).toBe('off');
    const old = make();
    colab(['block', 'insert', old.pageId, '--type', 'paragraph', '--text', 'Anna']);
    const page = await openPage(door, browser, old);
    await expectLive(page);
    await page.locator('[data-slot="block"]').first().click();
    await page.keyboard.press(process.platform === 'darwin' ? 'Meta+ArrowRight' : 'End');
    await page.keyboard.type(' before');
    await page.evaluate((text) => {
      const data = new DataTransfer();
      data.setData('text/plain', text);
      document.activeElement!.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }));
    }, Array.from({ length: 14 }, (_, n) => `Part ${n} `.padEnd(5000, 'word ')).join('\n\n'));
    await expect(page.getByText(/64 KB/).first()).toBeVisible();
    console.log('     notice:', (await page.getByText(/64 KB/).first().innerText()).slice(0, 300));
    await page.keyboard.type(' after');
    await expect.poll(() => texts(old), { timeout: 15_000 }).toEqual(['Anna before after']);
    await page.reload();
    await expectLive(page);
    await expect(page.getByText('Anna before after')).toBeVisible();
    console.log('ok   page store off: nothing pasted, the notice, all typed words saved and there after a reload');
    // Page store on.
    await restartColab(world, door, async () => {
      run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']);
    });
    const made = make();
    batch(made, 10, 45_000);
    expect(texts(made).map((one) => one.length)).toEqual(Array(10).fill(45_001));
    console.log('ok   a batch of 450 KB is taken');
    let said = '';
    try {
      batch(made, 95, 45_000);
    } catch (error) {
      said = String((error as any).stderr ?? '') + String((error as any).stdout ?? '') + String(error);
    }
    console.log('     notice of the batch above 4 MB:', said.replace(/words /g, '').slice(0, 500));
    expect(said).not.toBe('');
    expect(texts(made)).toHaveLength(10);
    console.log('ok   the batch above 4 MB is refused as a whole');
  });
});
