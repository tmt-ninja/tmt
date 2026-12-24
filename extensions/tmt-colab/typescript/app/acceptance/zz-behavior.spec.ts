// @ts-nocheck: isolated probe only
import {writeFileSync} from 'node:fs';
import {join} from 'node:path';
import {expect,test} from '@playwright/test';
import {buildTabWorld} from './harness/tab-world.js';
import {disposeActiveWorlds,withWorld} from './harness/with-world.js';
test.afterEach(disposeActiveWorlds);
test('inspect off-screen content on the built binary',async()=>{
 test.setTimeout(360000);
 await withWorld(async world=>{
  const {door,owner,pages}=await buildTabWorld(world,{large:true});
  const out=process.env.SPEED_DIR;
  const web=!!process.env.PROBE_WEBKIT;
  const f=n=>join(out,n);
  const page=await owner.context.newPage();
  page.setDefaultTimeout(10000);
  await page.setViewportSize({width:1440,height:900});
  await page.emulateMedia({reducedMotion:'reduce'});
  const url=new URL(pages.Large1.path,door.origin);
  url.searchParams.set('tabs','-,'+pages.Large2.id);
  const rows='.structured-page-stage .tmt-block-doc-body > [data-block-id]';
  const blocks=page.locator(rows);
  const settle=()=>page.evaluate(()=>new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(()=>requestAnimationFrame(r)))));
  const result={};
  const run=async(name,fn)=>{
   try{result[name]=await fn()}catch(e){result[name]={error:String(e).slice(0,480)}}
   writeFileSync(f('observed.json'),JSON.stringify(result,null,2));console.log(name,JSON.stringify(result[name]).slice(0,350));
  };
  const ready=async n=>{
   await expect(blocks.first()).toContainText('Large'+n+' 0',{timeout:60000});
   await expect(page.locator('.page-connection .status-label')).toHaveText('Live',{timeout:60000});
   await settle();
  };
  const open=async()=>{await page.goto(url.href);await ready(1)};
  await open();
  await run('support',()=>blocks.last().evaluate(el=>[getComputedStyle(el).contentVisibility,getComputedStyle(el).containIntrinsicBlockSize,el.firstElementChild?.checkVisibility?.({contentVisibilityAuto:true}),document.documentElement.scrollHeight]));
  if(!web)await run('ax',async()=>{
   const cdp=await owner.context.newCDPSession(page);
   const {nodes}=await cdp.send('Accessibility.getFullAXTree');
   const byId=new Map(nodes.map(n=>[n.nodeId,n])),text=[];
   function walk(n){if(!n)return;if(!n.ignored&&n.role.value==='StaticText')text.push(n.name?.value);for(const id of n.childIds??[])walk(byId.get(id))}
   walk(nodes[0]);
   const lines=text.join(' ').match(/Line [0-9]+ of page 1/g)??[];
   const dom=await blocks.evaluateAll(ns=>ns.flatMap(n=>n.textContent.match(/Line [0-9]+ of page 1/g)??[]));
   return {nodes:nodes.length,lines:lines.length,dom:dom.length,same:JSON.stringify(lines)===JSON.stringify(dom),last:lines.slice(-2)};
  });
  await run('find',async()=>{
   const found=await page.evaluate(()=>window.find('Part 480 of page 1',false,false,true));
   await settle();
   return [found,await page.evaluate(()=>[getSelection()?.toString(),getSelection()?.rangeCount?getSelection().getRangeAt(0).getBoundingClientRect().top:null,scrollY])];
  });
  await run('outline',async()=>{
   await page.evaluate(()=>{getSelection().removeAllRanges();scrollTo(0,0)});
   await page.locator('.page-outline-strip').focus();
   await page.locator('.page-outline-float').getByRole('button',{name:/Part 480 of page 1/}).press('Enter');
   await settle();
   return page.evaluate(()=>[document.activeElement?.textContent?.slice(0,60),document.activeElement.getBoundingClientRect().top,scrollY]);
  });
  await run('keys',async()=>{
   const target=blocks.filter({hasText:'Part 480 of page 1'}).first();
   await target.focus();
   const before=await target.getAttribute('data-block-id');
   await page.keyboard.press('ArrowDown');
   await settle();
   return page.evaluate(({rows,before})=>{const a=[...document.querySelectorAll(rows)],b=document.activeElement.closest('[data-block-id]');return [a.findIndex(n=>n.dataset.blockId===before),a.indexOf(b),b?.getBoundingClientRect().top,scrollY]}, {rows,before});
  });
  await run('scroll',async()=>{
   await open();
   const records=await page.evaluate(async()=>{
    const list=[];
    for(let i=0;i<45;i++){
     const y=scrollY+700;
     scrollTo({top:y,behavior:'instant'});
     const h=document.documentElement.scrollHeight;
     await new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(()=>requestAnimationFrame(r))));
     list.push([y,scrollY,h,document.documentElement.scrollHeight]);
    }
    return list;
   });
   return {maxJump:Math.max(...records.map(([y,v])=>Math.abs(y-v))),heightSwing:Math.max(...records.map(r=>r[3]))-Math.min(...records.map(r=>r[3])),records};
  });
  await run('restore',async()=>{
   const target=blocks.filter({hasText:'Part 360 of page 1'}).first();
   await target.evaluate(el=>el.scrollIntoView({block:'center',behavior:'instant'}));await settle();
   const before=await target.evaluate(el=>[scrollY,el.getBoundingClientRect().top,document.documentElement.scrollHeight]);
   const go=async n=>{await page.locator('[data-document-tab="'+pages['Large'+n].id+'"]').click();await ready(n)};
   await go(2);
   await page.evaluate(rows=>{
    window.places=[];
    const read=()=>{
     const a=document.querySelectorAll(rows);
     if(a[0]?.textContent.includes('Large1 0')){
      const el=[...a].find(n=>n.textContent.includes('Part 360 of page 1'));
      const pos=[scrollY,el?.getBoundingClientRect().top,document.documentElement.scrollHeight];
      if(JSON.stringify(pos)!==JSON.stringify(window.places.at(-1)))window.places.push(pos);
     }
     if(!window.done)requestAnimationFrame(read);
    };requestAnimationFrame(read);
   },rows);
   await go(1);await settle();
   return {before,after:await page.evaluate(()=>{window.done=true;return window.places})};
  });
  await run('copy',async()=>{
   await open();
   if(!web)await owner.context.grantPermissions(['clipboard-write','clipboard-read'],{origin:url.origin});
   const selection=await page.evaluate(()=>{
    const sel=getSelection(),r=document.createRange();
    r.selectNodeContents(document.querySelector('.structured-page-stage .tmt-block-doc-body'));sel.removeAllRanges();sel.addRange(r);
    return sel.toString();
   });
   await page.keyboard.press('Control+c');
   const copied=await page.evaluate(()=>navigator.clipboard.readText());
   const items=s=>s.match(/Line [0-9]+ of page 1/g)??[];
   const dom=await blocks.evaluateAll(ns=>ns.flatMap(n=>n.textContent.match(/Line [0-9]+ of page 1/g)??[]));
   return {dom:dom.length,selected:items(selection).length,copied:items(copied).length,ordered:JSON.stringify(dom)===JSON.stringify(items(copied)),hasEnd:copied.includes('Part 480 of page 1')};
  });
  if(!web)await run('print',async()=>{
   await open();await page.pdf({path:f('print.pdf'),format:'A4'});return 'wrote PDF';
  });
  await run('comment',async()=>{
   await open();
   const target=blocks.filter({hasText:'Part 480 of page 1'}).first();
   await target.hover();const button=target.getByRole('button',{name:'Comment on block',exact:true});
   await button.click();const dialog=page.getByRole('dialog',{name:'Annotate selection'});
   await expect(dialog).toBeVisible();return [await dialog.boundingBox(),await target.boundingBox()];
  });
  await page.close();
 });
});
