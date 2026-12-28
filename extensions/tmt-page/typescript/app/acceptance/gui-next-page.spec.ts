import {test,expect} from '@playwright/test';
import {boardPage} from './harness/board-page.js';
import {freePort,run} from './harness/ask.js';
import {startDoor,pairBrowser} from './harness/browser.js';
import {withWorld,disposeActiveWorlds} from './harness/with-world.js';
import {discussionThread} from '../test/comments-region.js';
test.afterEach(disposeActiveWorlds);
for(const width of [390,1440]){
 test('QA #9721 mockup survives fullscreen '+width,async()=>{
  await withWorld(async world=>{
   const door=await startDoor(world,await freePort());
   const {page}=await pairBrowser(world,'mockup');
   await page.setViewportSize({width,height:900});
   await page.goto(boardPage(world,door.address));
   const stage=page.locator('.tmt-block-mockup-frame').first();
   await expect(stage.locator('iframe')).toHaveCount(1);
   await expect(stage).not.toHaveAttribute('aria-busy','true');
   const first=await stage.evaluateHandle(node=>{
    const state={frame:node.querySelector('iframe'),changes:0};
    new MutationObserver(records=>state.changes+=records.length).observe(node,{childList:true});
    return state;
   });
   const check=async()=>expect(await stage.evaluate((node,s)=>s.frame===node.querySelector('iframe')&&s.frame?.isConnected&&s.changes===0,first)).toBe(true);
   await page.getByRole('button',{name:'Full screen',exact:true}).first().press('Enter');
   const viewer=page.getByRole('dialog');
   await expect(viewer).toBeVisible();
   await page.keyboard.press('Tab');
   await expect(viewer.locator('iframe')).toBeFocused();
   await check();
   await viewer.getByRole('button',{name:'Close full screen',exact:true}).press('Enter');
   await expect(viewer).toHaveCount(0);
   await check();
  });
 });
 test('QA #9718 first comment handoff '+width,async()=>{
  await withWorld(async world=>{
   const door=await startDoor(world,await freePort());
   const cli=(...args:string[])=>JSON.parse(run(world,world.binaries.colab,[...args,'--json']));
   const made=cli('create','--title','Review','--no-open');
   const id=cli('block','insert',made.pageId,'--type','paragraph','--text','A comment here.').blockIds[0];
   const {page}=await pairBrowser(world,'comment',{talk:true});
   await page.setViewportSize({width,height:900});
   await page.goto(new URL(made.path,door.address).href);
   const node=page.locator('[data-block-id="'+id+'"]');
   if(width===390){
    await node.click();
    await node.getByRole('button',{name:'Block actions',exact:true}).click();
    await page.getByRole('menuitem',{name:'Comment',exact:true}).click();
   }else{
    await node.hover();
    await node.getByRole('button',{name:'Comment on block',exact:true}).click();
   }
   const popup=page.getByRole('dialog',{name:'Annotate selection'});
   const input=popup.getByRole('combobox',{name:'Message',exact:true});
   const body='These words should stay visible.';
   await input.fill(body);
   await page.evaluate(text=>{
    const frames:boolean[]=[];
    Object.assign(window,{qaFrames:frames});
    document.addEventListener('keydown',function begin(e){
     if(e.key!=='Enter')return;
     document.removeEventListener('keydown',begin,true);
     const sample=()=>{
      const nodes=document.querySelectorAll('.comment-body,[role=combobox]');
      frames.push([...nodes].some(el=>el.textContent?.includes(text)&&el.checkVisibility({opacityProperty:true,visibilityProperty:true})));
      if(frames.length<500)requestAnimationFrame(sample);
     };
     requestAnimationFrame(sample);
    },true);
   },body);
   await input.press('Enter');
   const row=discussionThread(page).getByTestId('comment-entry');
   await expect(row).toHaveCount(1);
   await expect(row).toContainText(body);
   await expect(popup).toHaveCount(0);
   const frames=await page.evaluate(async()=>{
    await new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r)));
    return (window as any).qaFrames as boolean[];
   });
   console.log(width,frames.length,frames.indexOf(false));
   expect(frames.length).toBeGreaterThan(0);
   expect(frames).not.toContain(false);
  });
 });
}

test('QA #9714 takes agent pages once and respects detach',async()=>{
 await withWorld(async world=>{
  world.linkExtensions();
  const cli=(...args:string[])=>JSON.parse(run(world,world.binaries.colab,[...args,'--json']));
  const plan=cli('create','--title','Release QA','--no-open').pageId;
  const member=await world.startAgent('builder');
  await world.startAgent('other');
  for(const args of [['room','create','squad-tmt-gui','--json'],['room','join','squad-tmt-gui','--identity',member.id,'--json']]){
   const result=await world.tmt(args);
   expect(result.code,result.stderr).toBe(0);
  }
  cli('settings','agent-pages','on');
  cli('agents','sync');
  const own=cli('ls').pages.find((p:{title:string})=>p.title==='builder').pageId;
  const children=()=>cli('subpage','ls',plan).children;
  expect(children()).toEqual([]);
  const taken=cli('set',plan,'--team','tmt-gui');
  expect(taken.agentPages.map((p:{pageId:string})=>p.pageId)).toEqual([own]);
  expect(children()).toEqual([own]);
  cli('subpage','detach',plan,own);
  cli('agents','sync');
  expect(children()).toEqual([]);
  cli('set',plan,'--team','tmt-gui');
  expect(children()).toEqual([]);
 });
});
