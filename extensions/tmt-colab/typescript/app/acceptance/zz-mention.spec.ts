// Temporary hosted observation on an isolated instance.
import { expect, test } from '@playwright/test';
import { writeFileSync, mkdirSync } from 'node:fs';
import { setTimeout as hold } from 'node:timers/promises';
import { join } from 'node:path';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort, run } from './harness/ask.js';
test.afterEach(disposeActiveWorlds);
for (const mode of ['normal','held','early','arrow']) test('mention '+mode, async()=>{
  test.setTimeout(90000);
  await withWorld(async world=>{
    const door=await startDoor(world,await freePort());
    const owner=await pairBrowser(world,'owner',{talk:true});
    await world.startAgent('reviewer');
    await world.startAgent('editor');
    const cli=(...args)=>JSON.parse(run(world,world.binaries.colab,[...args,'--json']));
    const {pageId,path}=cli('page','create','--title','Meeting notes','--no-open','--structured');
    for(const text of ['Review','Current draft','Next steps','Next meeting']) cli('block','insert',pageId,'--type','paragraph','--text',text);
    const page=await owner.context.newPage();
    await page.setViewportSize({width:1440,height:900});
    const out=join(process.env.SPEED_DIR,mode);
    mkdirSync(out,{recursive:true});
    const listing=r=>new URL(r.url()).pathname.endsWith('/append')&&r.postDataJSON()?.operation==='agents.list';
    const initial=page.waitForResponse(r=>listing(r.request()));
    await page.goto(new URL(path,door.origin).href);
    await initial;
    await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
    const item=page.locator('[data-block-id]').filter({hasText:'Review'}).last();
    let start=Date.now();
    const timeline=[];
    if(mode!=='normal')await page.route('**/append',async route=>{
      if(!listing(route.request()))return route.continue();
      const response=await route.fetch();
      timeline.push(['held',Date.now()-start]);
      await hold(500);
      timeline.push(['released',Date.now()-start]);
      await route.fulfill({response});
    });
    page.on('response',r=>{if(listing(r.request()))timeline.push(['answered',Date.now()-start]);});
    await item.getByText('Review',{exact:true}).click();
    const editor=item.locator('[contenteditable=true]');
    await expect(editor).toBeFocused();
    await editor.press('End');
    await editor.press('Space');
    await page.mouse.move(12,12);
    const cdp=await owner.context.newCDPSession(page);
    const shots=[];
    cdp.on('Page.screencastFrame',f=>{
      shots.push([f.metadata.timestamp*1000,f.data]);
      void cdp.send('Page.screencastFrameAck',{sessionId:f.sessionId}).catch(()=>{});
    });
    await cdp.send('Page.startScreencast',{format:'png',everyNthFrame:1});
    await page.evaluate(()=>{
      window.states=[];
      let last='';
      requestAnimationFrame(function sample(){
        const rows=Array.from(document.querySelectorAll('[role=listbox][aria-label="@ mention"] [role=option]')).map(r=>[r.textContent,Math.round(r.getBoundingClientRect().y),r.getAttribute('aria-selected')==='true']);
        if(JSON.stringify(rows)!==last){
          last=JSON.stringify(rows);
          window.states.push([Date.now(),rows]);
        }
        requestAnimationFrame(sample);
      });
    });
    const menu=page.getByRole('listbox',{name:'@ mention'});
    const marked=menu.getByRole('option',{selected:true});
    const report=async()=>{
      const states=await page.evaluate(()=>window.states);
      const frames=shots.map(([t,data],i)=>{
        const ms=Math.round(t-start);
        if(i<45)writeFileSync(join(out,String(i).padStart(2,'0')+'-'+ms+'.png'),Buffer.from(data,'base64'));
        return ms;
      });
      const result={mode,timeline,states:states.map(([t,r])=>[t-start,r]),frames};
      writeFileSync(join(out,'sequence.json'),JSON.stringify(result,null,2));
      console.log(JSON.stringify(result));
    };
    try {
      timeline.push(['@',Date.now()-start]);
      await editor.pressSequentially('@');
      await expect(marked).toBeVisible();
      timeline.push(['first',Date.now()-start,await marked.textContent()]);
      if(mode==='arrow')await editor.press('ArrowDown');
      const positions=async()=>menu.getByRole('option').evaluateAll(rows=>rows.map(r=>[r.textContent,Math.round(r.getBoundingClientRect().y),r.getAttribute('aria-selected')]));
      const before=await positions();
      if(mode!=='early'){
        await page.screenshot({path:join(out,'first.png')});
        await expect.poll(()=>timeline.some(([what])=>what==='answered')).toBeTruthy();
        await expect(menu.getByText('@reviewer',{exact:true})).toBeVisible();
        await page.evaluate(()=>new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r))));
      }
      if(mode!=='early')await page.screenshot({path:join(out,'answered.png')});
      const after=await positions();
      timeline.push(['rows',before,after]);
      const choice=await marked.textContent();
      timeline.push(['Enter',Date.now()-start,choice]);
      await editor.press('Enter');
      await expect(menu).toHaveCount(0);
      await expect(editor).toContainText(choice);
      await editor.press('Escape');
      await expect(item).toContainText(choice);
      await expect.poll(()=>timeline.some(([what])=>what==='answered')).toBeTruthy();
      const other=await owner.context.newPage();
      await other.goto(new URL(path,door.origin).href);
      await expect(other.locator('[data-block-id]').filter({hasText:'Review'}).last()).toContainText(choice,{timeout:12000});
      timeline.push(['saved',choice]);
      expect(after).toEqual(before);
      if(mode!=='normal')expect(timeline.some(([what])=>what==='held')).toBeTruthy();
    }finally{
      await cdp.send('Page.stopScreencast');
      await report();
    }
  });
});
