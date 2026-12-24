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
    traceConfig: { includedCategories: ['blink.user_timing','disabled-by-default-devtools.screenshot',...(process.env.DETAIL==='yes'?['devtools.timeline','disabled-by-default-devtools.timeline','disabled-by-default-v8.cpu_profiler','v8','blink','loading']:[])] },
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
test('first words on both page sizes',async()=>{
  test.setTimeout(900000);
  await withWorld(async world=>{
    const {door,owner,pages}=await buildTabWorld(world,{large:true});
    for(const size of ['Large'])for(const rate of [4,1]){
      const page=await owner.context.newPage();
      await page.setViewportSize({width:1440,height:900});
      const cdp=await owner.context.newCDPSession(page);
      const url=new URL(pages[size+'1'].path,door.origin);
      url.searchParams.set('tabs','-,'+pages[size+'2'].id);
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
        await expect(page.locator('.structured-page-stage [data-block-id]').first()).toContainText(size+n+' 0',{timeout:60000});
        await expect(page.locator('.page-connection .status-label')).toHaveText('Live',{timeout:60000});
        await page.waitForFunction(()=>performance.now()-(window.long.at(-1)?.reduce((x,y)=>x+y)??0)>750,null,{timeout:60000});
      };
      await ready(1);
      await cdp.send('Emulation.setCPUThrottlingRate',{rate});
      const go=async n=>{
        await page.evaluate(want=>window.want=want,size+n+' 0');
        await page.locator('[data-document-tab="'+pages[size+n].id+'"]').click();
        await page.waitForFunction(()=>!!window.results.at(-1)?.next,null,{timeout:60000});
        await ready(n);
      };
      for(const visit of ['first','return']){
        if(visit!=='first')await go(1);
        if(visit==='return')await startTrace(cdp);
        try{await go(2)}
        finally{if(visit==='return')writeFileSync(join(out,size+'-'+rate+'-'+visit+'.json.gz'),gzipSync(await stopTrace(cdp)))}
        console.log('PRESS',size,rate,visit,await page.evaluate(()=>window.results.at(-1)));
      }
      writeFileSync(join(out,size+'-'+rate+'-events.json'),JSON.stringify(await page.evaluate(()=>({results:window.results,long:window.long}))));
      await page.evaluate(async()=>{await document.fonts.ready;});
      const stage=page.locator('.structured-page-stage');
      await expect(stage.locator('.tmt-block-doc-body > [data-block-id]')).toHaveCount(522);
      await expect(stage.locator('.structured-diagram-drawing:has(svg)')).toHaveCount(5,{timeout:60000});
      const mockups=stage.locator('.tmt-block-mockup-frame');
      await expect(mockups).toHaveCount(4);
      for(const mockup of await mockups.all()){
        await mockup.evaluate(node=>node.scrollIntoView({block:'center',behavior:'instant'}));
        await expect(mockup).not.toHaveAttribute('aria-busy','true',{timeout:30000});
        await expect(mockup.locator('iframe')).toBeAttached();
      }
      await page.evaluate(()=>window.scrollTo({top:0,behavior:'instant'}));
      await expect(stage.locator('.tmt-block-mockup-frame[aria-busy="true"]')).toHaveCount(0,{timeout:60000});
      await ready(2);
      await page.screenshot({path:join(out,rate+'-finished.png')});
      await startTrace(cdp);
      const measured=await page.evaluate(()=>{
        const stage=document.querySelector('.structured-page-stage');
        const rows=[...stage.querySelectorAll('.tmt-block-doc-body > [data-block-id]')];
        const frames=[...stage.querySelectorAll('iframe')];
        const info=()=>[document.body.offsetHeight,document.documentElement.scrollHeight,stage.getBoundingClientRect().height,rows.at(-1).getBoundingClientRect().bottom,stage.querySelectorAll('*').length,rows.length,frames.length,stage.querySelectorAll('[aria-busy="true"]').length,stage.querySelectorAll('svg').length];
        const before=info();
        const body=document.body,old=body.style.display;
        // Drop the layout tree outside the timed interval, keeping every DOM node and the
        // settled content alive. One synchronous geometry read rebuilds the complete document.
        body.style.display='none';
        const empty=body.offsetHeight;
        performance.mark('floor-start');
        body.style.display=old;
        const full=body.offsetHeight;
        performance.mark('floor-end');
        return {before,empty,full,after:info(),same:rows.every(r=>r.isConnected)&&frames.every(r=>r.isConnected)};
      });
      const trace=await stopTrace(cdp);
      writeFileSync(join(out,rate+'-floor.json.gz'),gzipSync(trace));
      const events=JSON.parse(trace).traceEvents;
      const begin=events.find(e=>e.name==='floor-start'),end=events.find(e=>e.name==='floor-end');
      const spans=events.filter(e=>e.pid===begin.pid&&e.tid===begin.tid&&e.ts>=begin.ts&&e.ts<end.ts&&['UpdateLayoutTree','Layout'].includes(e.name)&&e.ph==='X').map(e=>[e.name,e.dur/1000,e.args]);
      console.log('FLOOR',rate,JSON.stringify({measured,elapsed:(end.ts-begin.ts)/1000,spans}));
      writeFileSync(join(out,rate+'-floor.json'),JSON.stringify({measured,elapsed:(end.ts-begin.ts)/1000,spans}));
      await page.screenshot({path:join(out,rate+'-restored.png')});
      expect.soft(measured.before).toEqual(measured.after);
      expect.soft(measured.empty).toBe(0);
      expect.soft(measured.same).toBe(true);
      expect.soft(spans.map(s=>s[0])).toEqual(['UpdateLayoutTree','Layout']);
      await page.close();
    }
  });
});
