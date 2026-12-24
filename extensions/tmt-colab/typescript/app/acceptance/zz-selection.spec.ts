// @ts-nocheck
// Disposable #9038 probe. Measure behavior during actual staged draws, without delaying the loader.
import { expect, test } from '@playwright/test';
import { buildTabWorld } from './harness/tab-world.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);
test('isolated selection on first text', async () => {
  test.setTimeout(360_000);
  await withWorld(async world => {
    const { door, owner, pages } = await buildTabWorld(world, {large:true});
    const page = await owner.context.newPage();
    await page.setViewportSize({width: 1440, height: 900});
    const cdp = await owner.context.newCDPSession(page);
    await cdp.send('Emulation.setCPUThrottlingRate', {rate:4});
    const url = new URL(pages.Large1.path, door.origin);
    url.searchParams.set('tabs', '-,' + pages.Large2.id);
    const selector = '.structured-page-stage [data-block-id]';
    const blocks = page.locator(selector);
    await page.goto(url.href);
    await expect(blocks).toHaveCount(522, {timeout:60000});
    for (const mode of ['text','block']) {
      await page.evaluate(mode=>sessionStorage.setItem('probeMode',mode),mode);
      await page.addInitScript(({mode,selector}) => {
        if(window !== top || sessionStorage.getItem('probeMode') !== mode) return;
        requestAnimationFrame(function read() {
          const rows = document.querySelectorAll(selector);
          if (!rows.length) return void requestAnimationFrame(read);
          const first = rows[0];
          const walker = document.createTreeWalker(first, NodeFilter.SHOW_TEXT);
          let node;
          while ((node=walker.nextNode()) && !node.data.includes('Large1 0')) {}
          if (!node) return void requestAnimationFrame(read);
          const range = document.createRange();
          range.selectNodeContents(mode==='text'?node:first);
          const sel = getSelection();
          sel.removeAllRanges();
          sel.addRange(range);
          const probe = window.probe = {mode,n:rows.length,initial:sel.toString()};
          let full=0;
          requestAnimationFrame(function watch() {
            const count = document.querySelectorAll(selector).length;
            if(!probe.loss && sel.toString()!==probe.initial)
              probe.loss={count,blockConnected:first.isConnected,textConnected:node.isConnected,focus:document.activeElement.tagName,collapsed:sel.isCollapsed};
            if(count===522 && ++full>=5) {
              probe.end=sel.toString();
              return;
            }
            requestAnimationFrame(watch);
          });
        });
      },{mode,selector});
      await page.reload({waitUntil:'commit'});
      await page.waitForFunction(mode=>window.probe?.mode===mode && 'end' in window.probe,mode,{timeout:60000});
      const result=await page.evaluate(()=>window.probe);
      console.log('SELECTION',process.env.VARIANT,JSON.stringify(result));
      expect.soft(result.initial).toContain('Large1 0');
      if(process.env.VARIANT==='B') expect.soft(result.n).toBeLessThan(522);
      expect.soft(result.loss).toBeUndefined();
      expect.soft(result.end).toBe(result.initial);
    }
  });
});
