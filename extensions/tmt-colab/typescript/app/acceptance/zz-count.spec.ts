// Temporary hosted observation on #9091. No product changes.
import { DatabaseSync } from 'node:sqlite';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { setTimeout as pace } from 'node:timers/promises';
import { chromium, expect, test, type BrowserContext, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);
for (const scenario of ['restore','windows','fast']) test(scenario, async () => {
  test.setTimeout(180000);
  await withWorld(async world => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'count');
    let ctx = owner.context;
    if (scenario==='windows' || scenario==='restore') {
      await ctx.close();
      ctx = await chromium.launchPersistentContext(owner.profile,{headless:true,channel:'chromium'});
      world.onDispose(async ()=>{ if (scenario==='windows' || ctx.pages().length) await ctx.close(); });
    }
    const cli = (args:string[]): {pageId:string;path:string} => JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const docs = ['Article','Notes','Report','Tasks'].map((title,i) => {
      const file = join(world.root,title+'.html');
      const html = i%2===0;
      if (html) writeFileSync(file,(i===0?'<meta name="tmt-ds" content="tmt-gui">':'')+'<h1>Read '+title+'</h1>');
      const made = cli(['page','create','--title',title,'--no-open',...(html?['--html','--reason','Measure tab switching','--file',file]:[])]);
      if (!html && scenario==='large') {
        for (let batch=0; batch<24; batch++) {
          const input = Array.from({length:25},(_,n)=>({
            op:'insert', type:'paragraph',
            text:batch===0 && n===0 ? 'Read '+title : title+' '+(25*batch+n)+' '+('This is a long paragraph. '.repeat(45)),
          }));
          run(world,world.binaries.colab,['block','batch',made.pageId,'--file','-','--json'],JSON.stringify(input));
        }
      } else if (!html) cli(['block','insert',made.pageId,'--type','paragraph','--text','Read '+title]);
      return {...made,html,title,url:new URL(made.path,door.origin).href};
    });
    const db = new DatabaseSync(join(world.dataRoot,'remote','remote.db'),{readOnly:true,timeout:1500});
    const count = () => db.prepare("SELECT used, ? - started_ms AS ageMs FROM budgets WHERE kind='call'").all(Date.now());
    const ops: Record<string,number> = {};
    const watch = (context:BrowserContext) => context.on('request', req => {
      if (!/\/(append|ack|subscribe)$/.test(new URL(req.url()).pathname)) return;
      const op = req.postDataJSON()?.operation;
      const key = typeof op==='string' && /^[a-zA-Z]+(\.[a-zA-Z]+){0,3}$/.test(op) && op.length<42 ? op : 'other';
      ops[key] = (ops[key]??0)+1;
    });
    watch(ctx);
    const start = Date.now();
    const log = (event:string,extra={})=>console.log(JSON.stringify({scenario,event,ms:Date.now()-start,budget:count(),ops,...extra}));
    ctx.on('response', response => {
      if (response.status()>=400 && new URL(response.url()).pathname.endsWith('/append'))
        log('append refused',{status:response.status()});
    });
    type Doc = (typeof docs)[number];
    const drawn = async (page:Page,doc:Doc) => {
      await expect(page).toHaveTitle(new RegExp(doc.title),{timeout:20000});
      const root = doc.html ? page.frameLocator('.frame-host iframe') : page;
      if (!doc.html && scenario==='large')
        await expect(page.locator('.structured-page-stage [data-block-id]')).toHaveCount(600,{timeout:20000});
      await expect(root.getByText('Read '+doc.title,{exact:true}).first()).toBeVisible({timeout:20000});
    };
    const open = async (page:Page,doc:Doc,tabs=false) => {
      const url = new URL(doc.url);
      if (tabs) url.searchParams.set('tabs',['-',...docs.slice(1).map(x=>x.pageId)].join(','));
      await page.goto(url.href);
      await drawn(page,doc);
    };
    const newPage = async () => {
      const page = await ctx.newPage();
      await page.setViewportSize({width:1600,height:900});
      return page;
    };
    try {
      log('paired');
      if (scenario==='ten' || scenario==='restore') {
        const old = ctx.pages();
        const pages = await Promise.all(Array.from({length:10},newPage));
        await Promise.all(old.map(p=>p.close()));
        log('before ten');
        await Promise.all(pages.map((p,i)=>open(p,docs[i%4])));
        log('ten drawn');
        if (scenario==='ten') {
          await pace(10000);
          await Promise.all(pages.map((p,i)=>drawn(p,docs[i%4])));
          log('ten still drawn');
          return;
        }
        await ctx.close();
        log('closed');
        const restored = await chromium.launchPersistentContext(owner.profile,{headless:true,channel:'chromium',args:['--restore-last-session']});
        try {
          watch(restored);
          await expect.poll(()=>restored.pages().length,{timeout:20000}).toBeGreaterThanOrEqual(10);
          const tabs = restored.pages().filter(p=>p.url()!=='about:blank');
          expect(tabs).toHaveLength(10);
          log('restored addresses',{tabs:tabs.length});
          const restoredTitles: string[] = [];
          for (const p of tabs) {
            await p.bringToFront();
            await expect(p).toHaveTitle(/Article|Notes|Report|Tasks/,{timeout:20000});
            const title = await p.title();
            const doc = docs.find(d=>title.includes(d.title));
            if (!doc) throw new Error('Unknown restored page title');
            await drawn(p,doc);
            restoredTitles.push(doc.title);
          }
          expect(restoredTitles.sort()).toEqual(pages.map((_,i)=>docs[i%4].title).sort());
          log('restored drawn',{verified:restoredTitles.length});
        } finally { await restored.close(); }
        return;
      }
      const first = await newPage();
      await open(first,docs[0],scenario!=='idle');
      log('first drawn');
      if (scenario==='idle') {
        for (const second of [5,15,30,45,60]) {
          await pace((second===5?5:second===15?10:15)*1000);
          log('idle '+second);
        }
        await drawn(first,docs[0]);
        return;
      }
      const pages = [first];
      if (scenario==='windows') {
        const cdp = await ctx.newCDPSession(first);
        const next = ctx.waitForEvent('page');
        await cdp.send('Target.createTarget',{url:'about:blank',newWindow:true});
        const second = await next;
        const ids = await Promise.all([first,second].map(async p=>(await (await ctx.newCDPSession(p)).send('Browser.getWindowForTarget')).windowId));
        expect(new Set(ids).size).toBe(2);
        await second.setViewportSize({width:1600,height:900});
        await open(second,docs[0],true);
        pages.push(second);
        log('two distinct windows drawn');
      }
      const began = Date.now();
      for (let i=1;i<=(scenario==='fast'?125:60);i++) {
        await pace(Math.max(0,began+i*(scenario==='fast'?440:1000)-Date.now()));
        const doc=docs[i%4];
        await Promise.all(pages.map(async page=>{
          await page.locator('[data-document-tab="'+doc.pageId+'"]').click({timeout:4000});
          await drawn(page,doc);
        }));
        if (i<=8 || i%10===0 || i>=(scenario==='fast'?112:53)) log('switch '+i,{title:doc.title,elapsed:Date.now()-began});
      }
    } finally {log('end'); db.close();}
  });
});
