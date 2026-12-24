import {test,expect} from '@playwright/test';
import {writeFileSync} from 'node:fs';
const out = process.env.SPEED_DIR + '/' + process.env.SIDE;
const direct = '/pages/c0000002-1111-4111-8111-000000000001';
const list = '.page-list-table [data-page-id]';
const work = '.work-landing';
for (const [name,path,target] of [['list','/work/list',list],['work','/',work]]) {
  test('measure '+name, async ({browser,baseURL})=>{
    test.setTimeout(180000);
    const results=[];
    for(let i=0;i<12;i++) {
      const page=await browser.newPage({baseURL,viewport:{width:1440,height:900},reducedMotion:'reduce'});
      page.on('pageerror',e=>console.log(e.message.slice(0,180)));
      await page.route('**/home-fixture',r=>r.fulfill({contentType:'text/html',body:'<!doctype html><body></body>'}));
      await page.goto('/home-fixture');
      const cold=await page.evaluate(async ({path,target})=>{
        const start=performance.now();
        const url='/test/page-list-browser.tsx';
        await (await import(url)).mountPageList('work-home',path);
        return new Promise<number>((resolve,reject)=>{
          function frame(){
            if(document.querySelector(target)?.getBoundingClientRect().height)resolve(performance.now()-start);
            else if(performance.now()-start>8000)reject(new Error(document.body.innerText.slice(0,150)));
            else requestAnimationFrame(frame);
          }
          requestAnimationFrame(frame);
        });
      },{path,target});
      await page.close();
      const p=await browser.newPage({baseURL,viewport:{width:1440,height:900},reducedMotion:'reduce'});
      await p.route('**/home-fixture',r=>r.fulfill({contentType:'text/html',body:'<!doctype html><body></body>'}));
      await p.goto('/home-fixture');
      const loaded=process.env.SIDE==='after'?p.waitForResponse(/\/assets\/home-[\w-]+\.js$/,{timeout:12000}):undefined;
      const opening=await p.evaluate(async (direct)=>{
        const t=performance.now(),url='/test/page-list-browser.tsx';
        await (await import(url)).mountPageList('work-home',direct);
        return new Promise<number>((resolve,reject)=>{
          function frame(){
            if(document.body.innerText.includes('Document line 1'))resolve(performance.now()-t);
            else if(performance.now()-t>8000)reject(new Error(document.body.innerText.slice(0,150)));
            else requestAnimationFrame(frame);
          }
          requestAnimationFrame(frame);
        });
      },direct);
      if(loaded)await (await loaded).finished();
      await p.evaluate(()=>new Promise<void>(done=>requestIdleCallback(()=>done())));
      const record=i===0;
      const cdp=await p.context().newCDPSession(p);
      let n=0;
      if(record){
        cdp.on('Page.screencastFrame',evt=>{
          void cdp.send('Page.screencastFrameAck',{sessionId:evt.sessionId});
          writeFileSync(out+'-'+name+'-'+String(n++).padStart(3,'0')+'.jpg',Buffer.from(evt.data,'base64'));
        });
        await cdp.send('Page.startScreencast',{format:'jpeg',quality:86,everyNthFrame:1});
        await p.screenshot({path:out+'-'+name+'-from.png'});
      }
      const move=await p.evaluate(({path,target})=>new Promise((resolve,reject)=>{
        const frames=[],start=performance.now();
        let first=0;
        function frame(){
          const t=performance.now()-start;
          const rect=document.querySelector(target)?.getBoundingClientRect();
          const drawn=!!rect?.height;
          frames.push([Math.round(t),drawn?'target':document.body.innerText.includes('Document line 1')?'page':'gap',rect?.x,rect?.y]);
          if(drawn&&!first)first=t;
          if(first&&t-first>=150)resolve({first,frames});
          else if(t>6000)reject(new Error(document.body.innerText.slice(0,150)));
          else requestAnimationFrame(frame);
        }
        location.hash=path;
        requestAnimationFrame(frame);
      }),{path,target});
      if(record){
        await p.screenshot({path:out+'-'+name+'-to.png'});
        await cdp.send('Page.stopScreencast');
      }
      await expect(p.locator(target).first()).toBeVisible();
      results.push({cold,opening,...move});
      writeFileSync(out+'-'+name+'.json',JSON.stringify(results));
      await p.close();
    }
    console.log(name,results.map(({cold,opening,first})=>[cold,opening,first].map(Math.round)));
    expect(results.flatMap(x=>x.frames).filter(x=>x[1]==='gap')).toEqual([]);
  });
}
test('measure production',async({browser})=>{
  test.setTimeout(120000);
  for (const [name,path,target] of [['direct','/pages/welcome','iframe'],['list','/work/list?stage=all',list],['work','/',work]]) {
    const results=[];
    for(let i=0;i<(name==="direct"?24:12);i++){
      const p=await browser.newPage({viewport:{width:1440,height:900},reducedMotion:'reduce'});
      p.on('pageerror',e=>console.log('production',e.message.slice(0,160)));
      await p.addInitScript((target)=>{
        function frame(){
          const el=document.querySelector(target);
          if(el?.getBoundingClientRect().height) {
            performance.mark('first-view');
            if(target==='iframe'){
              function ready(){
                if(document.querySelector('.page-connection.live'))performance.mark('content-ready');
                else requestAnimationFrame(ready);
              }
              ready();
            }
          }
          else requestAnimationFrame(frame);
        }
        requestAnimationFrame(frame);
      },target);
      await p.goto('http://127.0.0.1:4188/#'+path,{waitUntil:'domcontentloaded'});
      await expect(p.locator(target).first()).toBeVisible({timeout:5000});
      await p.waitForFunction(()=>performance.getEntriesByName('first-view').length>0);
      const t=await p.evaluate(()=>performance.getEntriesByName('first-view')[0].startTime);
      if(name==='direct'){
        await p.waitForFunction(()=>performance.getEntriesByName('content-ready').length>0,undefined,{timeout:5000});
        const ready=await p.evaluate(()=>performance.getEntriesByName('content-ready')[0].startTime);
        console.log('direct sample',i,t,ready);
        writeFileSync(out+'-ready-'+i+'.json',JSON.stringify({frame:t,ready}));
      }
      if(i===0){
        await p.screenshot({path:out+'-production-'+name+'.png'});
        if(name==='work')await p.evaluate(async()=>{const path='/assets/colab-module.js'; await import(path);});
      }
      results.push(t);
      writeFileSync(out+'-production-'+name+'.json',JSON.stringify(results));
      await p.close();
    }
    console.log('production',name,results.map(Math.round));
  }
});
