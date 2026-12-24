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
test('first-frame comments or first words on both sizes',async()=>{
  const framesOnly=process.env.FRAMES_ONLY==='yes';
  test.setTimeout(360000);
  await withWorld(async world=>{
    const {door,owner,pages}=await buildTabWorld(world,{large:true});
    if(!framesOnly)for(const size of ['Large','Small'])for(const rate of [4,1]){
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
      for(const visit of ['first','return','plain','plain2','plain3']){
        if(visit!=='first')await go(1);
        if(!visit.startsWith('plain'))await startTrace(cdp);
        try{await go(2)}
        finally{if(!visit.startsWith('plain'))writeFileSync(join(out,size+'-'+rate+'-'+visit+'.json.gz'),gzipSync(await stopTrace(cdp)))}
        console.log('PRESS',size,rate,visit,await page.evaluate(()=>window.results.at(-1)));
      }
      writeFileSync(join(out,size+'-'+rate+'-events.json'),JSON.stringify(await page.evaluate(()=>({results:window.results,long:window.long}))));
      await page.close();
    }
    // Outside all timing samples, put a real marker on the first paragraph.
    if (!framesOnly) return;
    const seed = await owner.context.newPage();
    await seed.setViewportSize({width:1440,height:900});
    await seed.goto(new URL(pages.Large2.path,door.origin).href);
    const block = seed.locator('.structured-page-stage [data-block-id]').first();
    await expect(block).toContainText('Large2 0',{timeout:60000});
    await expect(seed.locator('.page-connection .status-label')).toHaveText('Live',{timeout:60000});
    await block.hover();
    await block.getByRole('button',{name:'Comment on block',exact:true}).click();
    const composer = seed.getByRole('dialog',{name:'Annotate selection'});
    await composer.getByRole('combobox',{name:'Message'}).fill('First-frame marker');
    await composer.getByRole('button',{name:/^(?:Send(?: · to .+)?|Comment)$/,exact:true}).click();
    await expect(block.locator('[data-structured-marker]')).toBeAttached({timeout:30000});
    await seed.keyboard.press('Escape');
    await expect(composer).toHaveCount(0);
    await seed.close();
    const failures=[];
    for(const width of [1440,390]){
      const page=await owner.context.newPage();
      try {
      await page.setViewportSize({width,height:900});
      const cdp=await owner.context.newCDPSession(page);
      const url=new URL(pages.Large1.path,door.origin);
      url.searchParams.set('tabs','-,'+pages.Large2.id);
      await page.goto(url.href);
      const first=page.locator('.structured-page-stage [data-block-id]').first();
      const ready=async n=>{
        await expect(first).toContainText('Large'+n+' 0',{timeout:60000});
        await expect(page.locator('.page-connection .status-label')).toHaveText('Live',{timeout:60000});
      };
      await ready(1);
      await cdp.send('Emulation.setCPUThrottlingRate',{rate:4});
      const select=async n=>{
        const tab=page.locator('[data-document-tab="'+pages['Large'+n].id+'"]');
        if(await tab.isVisible())return tab;
        await page.getByRole('button',{name:'2 tabs',exact:true}).click({timeout:10000});
        return page.getByRole('dialog',{name:'2 tabs',exact:true})
          .getByRole('button',{name:'Large'+n,exact:true});
      };
      for(const visit of ['first','return']){
        if(visit==='return'){await (await select(1)).click({timeout:10000});await ready(1)}
        const name=join(out,'marker-'+width+'-'+visit);
        const target=await select(2);
        await expect(target).toBeVisible({timeout:10000});
        await target.evaluate(node=>node.addEventListener('pointerdown',()=>{
          performance.mark('switch-press');
          let text=false, marker=false, state=false;
          const observer=new MutationObserver(()=>{
            const first=document.querySelector('.structured-page-stage [data-block-id]');
            if(!first?.textContent?.includes('Large2 0'))return;
            if(!text){performance.mark('switch-dom');text=true}
            const status=document.querySelector('.page-meta-state');
            if(!state && status && status.dataset.state!=='checking'){
              performance.mark('status-dom-'+status.dataset.state);
              state=true;
            }
            if(!marker && first.querySelector('[data-structured-marker]')){
              performance.mark('marker-dom');
              marker=true;
            }
            if(marker && state)observer.disconnect();
          });
          observer.observe(document.body,{childList:true,subtree:true,characterData:true,attributeFilter:["data-state"]});
        },{capture:true,once:true}));
        await startTrace(cdp);
        try{
          await target.click({timeout:10000});
          await ready(2);
          await expect(first.locator('[data-structured-marker]')).toBeAttached({timeout:30000});
          await page.evaluate(async()=>{await document.fonts.ready;await new Promise(done=>requestAnimationFrame(()=>requestAnimationFrame(done)))});
          await page.screenshot({path:name+'.png',timeout:10000});
          console.log('MARKER',width,visit,await first.locator('[data-structured-marker]').boundingBox());
          await expect(first.locator('[data-structured-marker]')).toBeInViewport({timeout:5000});
        }finally{
          writeFileSync(name+'.json.gz',gzipSync(await stopTrace(cdp)));
        }
      }
      } catch(error){
        console.error('Marker viewport failed',width,error);
        failures.push(error);
      } finally { await page.close(); }
    }
    if(failures.length)throw new AggregateError(failures,'Marker frame probe failed');
  });
});
