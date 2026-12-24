import { backToPageList } from '../test/home-list.js';
import { execFile } from 'node:child_process';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { freePort } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

for (const viewport of [
  { width: 1440, height: 900 },
  { width: 390, height: 844 },
])
  test(`tab frames, ${viewport.width}px wide`, async () => {
    test.setTimeout(360_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const owner = await pairBrowser(world, 'owner');
      const { TMT_AGENT: _, ...person } = world.env();
      const create = async (
        title: string,
        ...args: string[]
      ): Promise<{ pageId: string; path: string }> =>
        JSON.parse(
          (
            await promisify(execFile)(
              world.binaries.colab,
              ['page', 'create', '--title', title, '--no-open', ...args, '--json'],
              { env: person },
            )
          ).stdout,
        );
      const text = 'A sentence that makes the page long. '.repeat(12);
      const parts = (from: number, to: number) =>
        Array.from({ length: to - from }, (_, n) => `<h2>Part ${from + n}</h2><p>${text}</p>`).join(
          '',
        );
      const html = (title: string, count: number) => {
        const file = join(world.root, `${title}.html`);
        writeFileSync(file, `<h1>${title}</h1>${parts(0, count)}<p>The end</p>`);
        return create(title, '--html', '--reason', 'A long HTML page', '--file', file);
      };
      const pages = [await html('A', 4), await html('專案討論與進度追蹤', 8), await create('Notes'), await html('A very long title '.repeat(4).trim(), 2)];
      for(let n=5;n<=200;n++) pages.push(await create(n===6?'Notes':'Topic '+n));
      const dir=process.env.SPEED_DIR+'/'+viewport.width+'-';
      for(const count of [4,2,8,20]){
        const page=await owner.context.newPage();
        await page.setViewportSize(viewport);
        await page.emulateMedia({colorScheme:count===4?'dark':'light'});
        await page.addInitScript(()=>{
          if(window!==top)return;
          const data:any[]=[];
          Object.assign(window,{data});
          function capture(at:number){
            const boxes=[...document.querySelectorAll<HTMLElement>('[data-document-tab], .tmt-ui-document-tabs[data-compact] .tmt-ui-document-tabs-more')].map(el=>{
              const b=el.getBoundingClientRect();
              return [el.dataset.documentTab??'phone',b.x,b.width,b.y,b.height,el.ariaSelected];
            });
            data.push({at,bars:document.querySelectorAll('.tmt-ui-document-tabs').length,headers:document.querySelectorAll('.tmt-ui-topbar .colab-topbar-identity').length,boxes});
            requestAnimationFrame(capture);
          }
          requestAnimationFrame(capture);
        });
        const target=new URL(pages[0].path,door.origin);
        target.searchParams.set('tabs','-,'+pages.slice(1,count).map(p=>p.pageId).join(','));
        const tab=(i:number)=>page.locator('[data-document-tab="'+pages[i].pageId+'"]');
        const draw=async(i:number)=>{
          if(i<2)await expect(page.frameLocator('.frame-host iframe').getByRole('heading',{name:i?'專案討論與進度追蹤':'A',exact:true})).toBeVisible();
          else await expect(page).toHaveTitle(i===2?/Notes/:/Topic 20/);
          await expect(page.locator('[data-page-frame]')).toHaveCount(0);
        };
        const choose=async(i:number)=>{
          if(await tab(i).isVisible())await tab(i).click();
          else {
            await page.getByRole('button',{name:viewport.width===390?count+' tabs':/^\d+ more tabs/,exact:true}).click();
            // Restored pages may have only a work number until first opened.
            const title=['A','專案討論與進度追蹤','Notes'][i]??'Topic 20';
            const list=page.getByRole(viewport.width===390?'dialog':'list',{name:/tabs/});
            const pick=list.getByRole('button',{name:new RegExp('^(?:'+title+'|W-'+(i+1)+')$')});
            await pick.first().click();
          }
          await draw(i);
        };
        const record=async(label:string)=>{
          const frames=await page.evaluate(async()=>{
            for(let i=0;i<6;i++)await new Promise(requestAnimationFrame);
            return (window as any).data.splice(0);
          });
          writeFileSync(dir+count+'-'+label+'.json',JSON.stringify(frames));
          console.log(viewport.width,count,label,frames.length);
        };
        if(count===4)await page.route('**/api/pages',async route=>{await new Promise(r=>setTimeout(r,500));await route.continue()},{times:1});
        await page.goto(target.href);
        await draw(0);
        await expect(page.locator('.tmt-ui-document-tabs')).toBeVisible();
        if(viewport.width===1440)await expect(tab(1)).toBeVisible();
        await record('open');
        const client=await page.context().newCDPSession(page);
        let n=0;
        client.on('Page.screencastFrame',event=>{
          void client.send('Page.screencastFrameAck',{sessionId:event.sessionId}).catch(()=>{});
          writeFileSync(dir+count+'-'+String(n++).padStart(3,'0')+'.jpg',Buffer.from(event.data,'base64'));
        });
        await client.send('Page.startScreencast',{format:'jpeg',quality:90,everyNthFrame:1});
        if(count===4)await page.route('**/renderer.html',async route=>{console.log('holding renderer',viewport.width);await new Promise(r=>setTimeout(r,2000));await route.continue()},{times:1});
        await choose(1);
        await record('switch');
        await client.send('Page.stopScreencast');
        if(count>2){
          await choose(2);
          await record('blocks');
          await page.goBack();await draw(1);await record('back');
          await page.goForward();await draw(2);await record('forward');
        }
        await choose(0);await record('return');
        await backToPageList(page);await expect(page.locator('section.home')).toBeVisible();await record('work');
        await choose(0);await record('fromWork');
        await page.reload();await draw(0);await record('reload');
        if(count===20){await choose(19);await record('overflow')}
        if(count===4&&viewport.width===1440){await tab(1).hover();await tab(1).locator('button').click();await expect(tab(1)).toHaveCount(0);await record('close')}
        await page.close();
      }
    });
  });
