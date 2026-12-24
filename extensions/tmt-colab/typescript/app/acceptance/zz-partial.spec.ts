// @ts-nocheck
// Disposable #9038 probe. Measure behavior during actual staged draws, without delaying the loader.
import { execFile } from 'node:child_process';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { buildTabWorld } from './harness/tab-world.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);
test('early interaction with a staged page', async () => {
  test.setTimeout(360_000);
  await withWorld(async world => {
    const { door, owner, pages } = await buildTabWorld(world, {large:true});
    const { TMT_AGENT: _, ...person } = world.env();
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
    const tail = {text:'Line 521 of page 1.', id:await blocks.last().getAttribute('data-block-id')};
    const first = await blocks.first().getAttribute('data-block-id');
    console.log('tail',tail);
    expect(tail.text.length).toBeGreaterThan(3);
    for (const mode of ['select','print','anchor','edit']) {
      await page.evaluate(mode=>sessionStorage.setItem('probeMode',mode),mode);
      await page.addInitScript(({mode,selector,tail}) => {
        if(window !== top || sessionStorage.getItem('probeMode') !== mode) return;
        window.probeMode = mode;
        requestAnimationFrame(function read() {
          if(window.probeMode !== mode) return;
          const rows = document.querySelectorAll(selector);
          if (!rows.length) return void requestAnimationFrame(read);
          const probe = window.probe = {n:rows.length,mode};
          if(mode==='anchor') location.hash = 'block-' + tail.id;
          if(mode==='print') {
            window.dispatchEvent(new Event('beforeprint'));
            probe.printed = document.querySelectorAll(selector).length;
            window.dispatchEvent(new Event('afterprint'));
          }
          if(mode==='select') {
            probe.found = window.find(tail.text,false,false,true);
            const range = document.createRange();
            range.selectNodeContents(rows[0]);
            const sel = getSelection();
            sel.removeAllRanges(); sel.addRange(range);
            probe.selection = sel.toString();
            scrollTo({top:600,behavior:'instant'});
            probe.scroll = scrollY;
          }
          if(mode==='edit') document.addEventListener('input',()=>probe.atInput = document.querySelectorAll(selector).length,{once:true,capture:true});
        });
      }, {mode,selector,tail});
      await page.evaluate(()=>history.replaceState(null,'',location.pathname+location.search));
      await page.reload({waitUntil:'commit'});
      await page.waitForFunction(mode=>window.probe?.mode===mode,mode,{timeout:60000});
      if(mode==='edit') {
        await blocks.first().click();
        await page.keyboard.press('End');
        await page.keyboard.insertText('PROBE');
      }
      await expect(blocks).toHaveCount(522,{timeout:60000});
      const result = await page.evaluate(tail=>({...window.probe, endScroll:scrollY,endSelection:getSelection().toString(),
        foundLater:window.probe.mode==='select'?window.find(tail.text,false,false,true):undefined}),tail);
      console.log('STAGE', JSON.stringify(result));
      expect.soft(result.n).toBeLessThan(522);
      if(mode==='select') {
        expect.soft(result.foundLater).toBe(true);
        expect.soft(result.found).toBe(true);
        expect.soft(result.selection).toContain('Large1 0');
        expect.soft(result.endSelection).toBe(result.selection);
        expect.soft(result.scroll).toBeGreaterThan(0);
        expect.soft(Math.abs(result.endScroll-result.scroll)).toBeLessThanOrEqual(2);
      } else if(mode==='anchor') await expect.soft(blocks.last()).toBeInViewport();
      else if(mode==='print') expect.soft(result.printed).toBe(522);
      else {
        expect.soft(result.atInput).toBeLessThan(522);
        const read = async () => JSON.parse((await promisify(execFile)(world.binaries.colab,
          ['block','get',pages.Large1.id,first,'--json'],{env:person})).stdout).block.base;
        await expect.poll(read,{timeout:30000}).toBe('Large1 0. First words of the pagePROBE');
      }
    }
  });
});
