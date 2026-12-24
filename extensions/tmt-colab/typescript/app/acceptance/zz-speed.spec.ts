import { expect, test } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
test.afterEach(disposeActiveWorlds);
test('speed', async () => {
  test.setTimeout(420_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const anna = await pairBrowser(world, 'speed-anna');
    const json = (...args: string[]) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as any;
    for (const cpu of [1, 4]) for (const count of [200, 1000, 2000]) {
      const page = await anna.context.newPage();
      const cdp = await anna.context.newCDPSession(page);
      const made = json('page', 'create', '--title', `S${count}`, '--no-open');
      for (const t of ['First', 'Last']) json('block', 'insert', made.pageId, '--type', 'paragraph', '--text', t);
      await page.goto(new URL(made.path, `${door.address}/`).href);
      const blocks = page.locator('[data-block-id]');
      await expect(blocks).toHaveText(['First', 'Last']);
      await cdp.send('Emulation.setCPUThrottlingRate', { rate: cpu });
      await blocks.first().click();
      await page.keyboard.press('End');
      await page.evaluate(() => {
        const w = window as any;
        w.long = [];
        new PerformanceObserver((l) => l.getEntries().forEach((e) => w.long.push([Math.round(e.startTime), Math.round(e.duration)]))).observe({ type: 'longtask' });
      });
      const until = (n: number) => page.evaluate((n) => new Promise<number>((done) => {
        const look = () => document.querySelectorAll('[data-block-id]').length === n ? requestAnimationFrame(() => done(Math.round(performance.now() - (window as any).began))) : requestAnimationFrame(look);
        look();
      }), n);
      const long = async () => { await page.waitForTimeout(3000); const l = await page.evaluate(() => { const w = window as any; const l = w.long; w.long = []; return l.map((x: number[]) => x[1]); }); return `longest ${Math.max(0, ...l)} sum ${l.reduce((a: number, b: number) => a + b, 0)} n ${l.length}`; };
      await page.evaluate((text) => {
        const data = new DataTransfer(); data.setData('text/plain', text);
        (window as any).began = performance.now();
        document.activeElement!.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }));
      }, Array.from({ length: count }, (_, n) => `Part ${n} of a line with a few more words.`).join('\n\n'));
      console.log('SPEED', cpu, count, 'paste shown', await until(count + 1), await long());
      const keys: number[] = [];
      for (let i = 0; i < 5; i++) { const t = await page.evaluate(() => performance.now()); await page.keyboard.type('x'); keys.push(Math.round(await page.evaluate((t) => new Promise<number>((d) => requestAnimationFrame(() => d(performance.now() - t))), t))); await page.waitForTimeout(300); }
      console.log('SPEED', cpu, count, 'keys', keys.join(' '), await long());
      // The typed letters are one step or more: undo them first.
      const lastText = () => blocks.nth(count - 1).innerText();
      for (let i = 0; i < 6 && (await lastText()).includes('x'); i++) { await page.keyboard.press('Control+z'); await page.waitForTimeout(800); }
      await page.evaluate(() => { (window as any).began = performance.now(); });
      await page.keyboard.press('Control+z');
      console.log('SPEED', cpu, count, 'undo shown', await until(2), await long());
      await page.close();
    }
  }, undefined, { pageStore: true });
});
