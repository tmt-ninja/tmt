// @ts-nocheck: a measurement on a throwaway branch, never to merge (#9038).
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { expect, test } from '@playwright/test';
import { buildTabWorld } from './harness/tab-world.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);
const out = process.env.SPEED_DIR!;
const startTrace = (cdp) =>
  cdp.send('Tracing.start', {
    transferMode: 'ReturnAsStream',
    traceConfig: { includedCategories: ['devtools.timeline', 'disabled-by-default-devtools.timeline', 'disabled-by-default-v8.cpu_profiler', 'blink.user_timing', 'loading','v8','blink','cc','latencyInfo', ...(process.env.STRIP === 'true' ? ['disabled-by-default-devtools.screenshot'] : []), ...(process.env.WHY === 'true' ? ['disabled-by-default-devtools.timeline.invalidationTracking', 'disabled-by-default-devtools.timeline.stack', 'disabled-by-default-blink.debug'] : [])] },
  });
async function stopTrace(cdp) {
  const done = new Promise((resolve) => cdp.once('Tracing.tracingComplete', resolve));
  await cdp.send('Tracing.end');
  const { stream: handle } = await done;
  const parts = [];
  for (;;) {
    const { data, base64Encoded, eof } = await cdp.send('IO.read', { handle, size: 1 << 20 });
    parts.push(base64Encoded ? Buffer.from(data, 'base64') : Buffer.from(data));
    if (eof) break;
  }
  await cdp.send('IO.close', { handle });
  return Buffer.concat(parts);
}

import { gzipSync } from 'node:zlib';
test('first words on the large page',async()=>{
  test.setTimeout(900000);
  await withWorld(async world=>{
    const {door,owner,pages}=await buildTabWorld(world,{large:true});
    for(const rate of [4,1]){
      const page=await owner.context.newPage();
      await page.setViewportSize({width:1440,height:900});
      const cdp=await owner.context.newCDPSession(page);
      const url=new URL(pages.Large1.path,door.origin);
      url.searchParams.set('tabs','-,'+pages.Large2.id);
      await page.addInitScript(()=>{
        if(top!==window)return;
        window.results=[];
        window.long=[];
        new PerformanceObserver(l=>l.getEntries().forEach(e=>window.long.push([e.startTime,e.duration]))).observe({type:'longtask'});
        addEventListener('pointerdown',e=>{
          const b=e.target.closest('[data-document-tab]');
          if(!b)return;
          const r={t:e.timeStamp,id:b.dataset.documentTab};
          window.results.push(r);
          performance.mark('switch-press');
          function read(){
            if(!r.selected&&b.getAttribute('aria-selected')==='true'){
              r.selected=performance.now();performance.mark('switch-tab');
            }
            const first=document.querySelector('.structured-page-stage [data-block-id]');
            if(!first?.textContent?.includes(window.want))return void requestAnimationFrame(read);
            r.dom=performance.now();performance.mark('switch-dom');
            requestAnimationFrame(()=>{r.next=performance.now();performance.mark('switch-next')});
          }
          requestAnimationFrame(read);
        },true);
      });
      await page.goto(url.href);
      const ready=async n=>{
        await expect(page.locator('.structured-page-stage [data-block-id]').first()).toContainText('Large'+n+' 0',{timeout:60000});
        await expect(page.locator('.page-connection .status-label')).toHaveText('Live',{timeout:60000});
        await page.waitForFunction(()=>performance.now()-(window.long.at(-1)?.reduce((x,y)=>x+y)??0)>750,null,{timeout:60000});
      };
      await ready(1);
      await cdp.send('Emulation.setCPUThrottlingRate',{rate});
      const go=async n=>{
        await page.evaluate(n=>window.want='Large'+n+' 0',n);
        await page.locator('[data-document-tab="'+pages['Large'+n].id+'"]').click();
        await page.waitForFunction(()=>!!window.results.at(-1)?.next,null,{timeout:60000});
        await ready(n);
      };
      for(const visit of ['first','return','plain']){
        if(visit!=='first')await go(1);
        if(visit!=='plain')await startTrace(cdp);
        try{await go(2)}
        finally{if(visit!=='plain')writeFileSync(join(out,rate+'-'+visit+'.json.gz'),gzipSync(await stopTrace(cdp)))}
        console.log('PRESS',rate,visit,await page.evaluate(()=>window.results.at(-1)));
      }
      writeFileSync(join(out,rate+'-events.json'),JSON.stringify(await page.evaluate(()=>({results:window.results,long:window.long}))));
      await page.close();
    }
  });
});
