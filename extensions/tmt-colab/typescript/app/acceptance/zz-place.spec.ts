// @ts-nocheck
import {expect,test} from '@playwright/test';
import {writeFileSync,appendFileSync} from 'node:fs';
import {join} from 'node:path';
import {execFileSync} from 'node:child_process';
import {disposeActiveWorlds,withWorld} from './harness/with-world.js';
import {startDoor,pairBrowser} from './harness/browser.js';
import {freePort,selectInRenderer,composerText,annotationInput} from './harness/ask.js';
import {discussionThread,commentsRegion,openCard} from '../test/comments-region.js';
import {selectBlockByFocus} from './harness/structured-page.js';
import {commentsAction} from '../test/page-actions.js';
test.afterEach(disposeActiveWorlds);
const out=process.env.SPEED_DIR;
const log=data=>{appendFileSync(join(out,'places.jsonl'),JSON.stringify(data)+'\n');console.log('PLACE',JSON.stringify(data).slice(0,650))};
test('state across tab changes',async()=>{
 test.setTimeout(1200000);
 await withWorld(async world=>{
  const door=await startDoor(world,await freePort());
  const owner=await pairBrowser(world,'owner',{talk:true});
  world.linkExtensions();
  const {TMT_AGENT:_,...person}=world.env();
  const cli=(...args)=>JSON.parse(execFileSync(world.binaries.colab,[...args,'--json'],{env:person,encoding:'utf8'}));
  const words='The project has a long list of people who review these notes. '.repeat(5);
  const make=(name,html=false)=>{
    const file=join(world.root,name+(html?'.html':'.json'));
    if(html)writeFileSync(file,'<h1 id="top">Article</h1>'+Array.from({length:65},(_,i)=>'<p id="p'+i+'">Passage '+i+'. '+words+'</p>').join(''));
    const p=cli('page','create','--title',name,'--no-open',...(html?['--html','--reason','Tab switch measurements','--file',file]:['--structured']));
    const ids=Array.from({length:65},()=>crypto.randomUUID());
    if(!html){
      writeFileSync(file,JSON.stringify(ids.map((id,i)=>({op:'insert',id,type:'paragraph',text:name+' '+i+'. '+words}))));
      cli('block','batch',p.pageId,'--file',file);
    }
    return {...p,ids,html,name};
  };
  const away=make('Away'), docs=[make('Notes')];
  const errors=[];
  for(const doc of docs)for(const width of [1440,390])for(const mode of ['selected']){
    const page=await owner.context.newPage();
    page.setDefaultTimeout(7000);
    const key={kind:doc.name,width,mode};
    const label=Object.values(key).join('-');
    const url=new URL(doc.path,door.origin);url.searchParams.set('tabs','-,'+away.pageId);
    const block=(d,i)=>page.locator('[data-block-id="'+d.ids[i]+'"]');
    const target=doc.html?page.frameLocator('.frame-host iframe').first().locator('#p12'):block(doc,12);
    const ready=async d=>{
      await expect(d===away?block(d,0):target).toBeVisible({timeout:25000});
      await expect(page.locator('.page-connection .status-label')).toHaveText('Live',{timeout:25000});
      await page.waitForFunction(()=>document.fonts.status==='loaded'&&performance.now()-window.lastMove>350,null,{timeout:15000});
    };
    const go=async d=>{
      const direct=page.locator('[data-document-tab="'+d.pageId+'"]');
      if(await direct.isVisible())return direct.click();
      const button=page.getByRole('button',{name:'2 tabs',exact:true});
      await button.click();
      const list=page.getByRole('dialog',{name:'2 tabs'});
      await list.getByRole('button',{name:d.name,exact:true}).click();
    };
    const thread=discussionThread(page);
    const message=thread.getByRole('combobox',{name:'Message',exact:true});
    const selection=()=>target.evaluate(el=>el.ownerDocument.getSelection()?.toString().slice(0,40));
    const compose=page.getByRole('dialog',{name:'Annotate selection'});
    const field=compose.getByRole('combobox',{name:'Message',exact:true});
    const start=async()=>{
      if(await compose.isVisible())return;
      if(await commentsRegion(page).isVisible())await page.locator('.tmt-side-panel:visible').getByRole('button',{name:'Close (Esc)',exact:true}).click();
      if(doc.html){await selectInRenderer(page,'#p12');await page.getByTestId('selection-ask').click()}
      else{
        await target.scrollIntoViewIfNeeded();
        await target.hover();
        const action=target.getByRole('button',{name:'Comment on block',exact:true});
        if(await action.isVisible())await action.click();
        else{
          await target.click();await page.keyboard.press('End');await page.keyboard.press('Shift+Home');
          await page.getByRole('button',{name:'Annotate',exact:true}).click();
        }
      }
      await annotationInput(compose);
    };
    const state=async()=>({
      selected:await target.evaluate(el=>el.hasAttribute('data-selected')),
      newComment:await field.isVisible()?await composerText(field):null,
      y:await page.evaluate(()=>scrollY),
      top:Math.round((await target.boundingBox())?.y??-999),
      selection:await selection(),
      editing:await target.evaluate(el=>el.contains(el.ownerDocument.activeElement)&&el.ownerDocument.activeElement.isContentEditable),
      thread:await thread.isVisible()?await thread.getAttribute('data-thread-id'):null,
      draft:await message.isVisible()?await composerText(message):null,
      panel:await commentsRegion(page).isVisible(),
      hash:new URL(page.url()).hash,
    });
    try{
      await page.setViewportSize({width:1440,height:900});
      await page.addInitScript(({id,docId})=>{
        if(window!==top)return;
        window.lastMove=performance.now();
        window.moves=[];
        let last='';
        requestAnimationFrame(function read(){
          const line=[Math.round(scrollY),document.documentElement.scrollHeight,location.pathname.includes(docId),!!document.querySelector('[data-block-id="'+id+'"]'),!!document.querySelector('.frame-host iframe'),!!document.querySelector('.page-connection.live')];
          if(String(line)!==last){last=String(line);window.lastMove=performance.now();window.moves.push([Math.round(window.lastMove),...line])}
          requestAnimationFrame(read);
        });
      },{id:doc.ids[12],docId:doc.pageId});
      log({...key,stage:'initial'});await page.goto(url.href);await ready(doc);
      if(mode==='thread'||mode==='draft'){
        if(doc.html){await selectInRenderer(page,'#p12');await page.getByTestId('selection-ask').click()}
        else{await target.hover();await target.getByRole('button',{name:'Comment on block',exact:true}).click()}
        const compose=page.getByRole('dialog',{name:'Annotate selection'});
        const input=await annotationInput(compose);
        await input.fill('Thread '+label);
        await compose.getByRole('button',{name:/^(Send|Comment)$/}).click();
        await expect(thread).toContainText('Thread '+label,{timeout:20000});
      }
      await page.setViewportSize({width,height:width===390?844:900});
      await ready(doc);

      for(const visit of ['first','second','quick']){
        const draft='Unsent '+label+' '+visit;
        const token='Write'+width+visit;
        if(mode==='selected'){
          await page.keyboard.press('Tab');
          await target.scrollIntoViewIfNeeded();
          await selectBlockByFocus(target);
          await expect(target).toHaveAttribute('data-selected','');
        }else if(mode==='new'){
          await start();
          await field.fill(draft);
          await expect.poll(()=>composerText(field)).toBe(draft);
        }else{
          if(!await thread.isVisible()){
            if(!await commentsRegion(page).isVisible())await commentsAction(page).click();
            if(!await thread.isVisible())await openCard(page,'Thread '+label);
          }
          await expect(thread).toContainText('Thread '+label);
          if(mode==='draft'){
            await message.fill(draft);await expect.poll(()=>composerText(message)).toBe(draft);
          }
        }
        const before=await state();
        expect(before.selected).toBe(true);
        await target.evaluate(el=>window.originalBlock=el);
        await page.evaluate(()=>window.moves=[]);
        await go(away);
        if(visit!=='quick')await ready(away);
        const awayAt=await page.evaluate(()=>({y:scrollY,away:location.pathname,shown:document.querySelector('[data-block-id]')?.textContent?.slice(0,12)}));
        await go(doc);
        await ready(doc);
        const after=await state();
        after.sameNode=await target.evaluate(el=>el===window.originalBlock);
        after.focused=await target.evaluate(el=>el===document.activeElement);
        if(visit==='first')await page.screenshot({path:join(out,label+'-returned.png')});
        const moves=await page.evaluate(()=>window.moves);
        let recovered,stored;
        if(mode==='thread'||mode==='draft'){
          if(!after.thread){
            if(!after.panel)await commentsAction(page).click();
            if(!await thread.isVisible())await openCard(page,'Thread '+label);
          }
          await expect(thread).toContainText('Thread '+label);
          recovered=await state();
        }
        if(mode==='new'){
          log({...key,stage:'before reopening',visit,before,after});
          await start();
          await expect.poll(()=>composerText(field),{timeout:3000}).toBe(draft).catch(()=>{});
          recovered=await state();
        }
        if(mode==='edit'){
          await expect.poll(()=>cli('block','get',doc.pageId,doc.ids[12]).block.base,{timeout:20000}).toContain(token);
          stored=cli('block','get',doc.pageId,doc.ids[12]).block.base.split(token).length-1;
        }
        log({...key,visit,before,after,awayAt,recovered,stored,moves});
        if(visit==='first')await page.screenshot({path:join(out,label+'.png')});
      }
    }catch(e){
      errors.push(label);log({...key,error:String(e).slice(0,1000)});
      await page.screenshot({path:join(out,label+'-failed.png'),timeout:3000}).catch(()=>{});
    }finally{await page.close()}
  }
  expect(errors).toEqual([]);
 });
});
