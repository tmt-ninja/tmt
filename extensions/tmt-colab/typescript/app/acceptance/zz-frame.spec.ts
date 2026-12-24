// @ts-nocheck: temporary first-paint probe
import { execFile } from 'node:child_process';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { freePort } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

// #9038: an HTML page's frame measures itself after the page is shown. The place it was left at has
// to be there before that, from a page of blocks and from another HTML page, and also when the page
// got longer or shorter meanwhile.
for (const viewport of [
  { width: 1440, height: 900 },
  { width: 390, height: 844 },
])
  test(`Short HTML and outline on the first paint, ${viewport.width}px wide`, async () => {
    test.setTimeout(120_000);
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
      const article = await html('Article', 60);
      const report = await html('Report', 0);
      const notes = await create('Notes');

      for(let i=0;i<6;i++)await promisify(execFile)(world.binaries.colab,['block','insert',notes.pageId,'--type','heading','--props','{"level":2}','--text','Title '+i],{env:person});
      const page = await owner.context.newPage();
      await page.emulateMedia({reducedMotion:'reduce'});
      await page.setViewportSize(viewport);
      const url = new URL(article.path, door.origin);
      url.searchParams.set('tabs', `-,${report.pageId},${notes.pageId}`);
      await page.goto(url.href);

      const place = () => page.evaluate(() => Math.round(scrollY));
      const height = () =>
        page
          .locator('.frame-host iframe')
          .evaluate((frame) => frame.getBoundingClientRect().height);
      const show = async ({ pageId }: { pageId: string }, title: string) => {
        const tab = page.locator(`[data-document-tab="${pageId}"]`);
        if (await tab.isVisible()) await tab.click();
        else {
          await page.getByRole('button', { name: '3 tabs', exact: true }).click();
          await page
            .getByRole('dialog', { name: '3 tabs' })
            .getByRole('button', { name: title, exact: true })
            .click();
        }
        await expect(page).toHaveTitle(new RegExp(title));
      };
      const drawn = (title: string) =>
        expect(
          page.frameLocator('.frame-host iframe').getByRole('heading', { name: title }),
        ).toBeAttached();
      const leaveAt = async (to: number) => {
        await expect.poll(height).toBeGreaterThan(to + viewport.height);
        await page.evaluate((top) => window.scrollTo({ top, behavior: 'instant' }), to);
        await expect.poll(place).toBe(to);
      };


      await drawn('Article');
      await page.evaluate(()=>{
        window.framesSeen=[];
        const look=()=>{
          const frame=document.querySelector('.frame-host iframe');
          const h=document.querySelector('.page-mobile-title h1');
          const o=document.querySelector('.structured-layout .page-outline-toggle');
          const rec=[h?.textContent,frame?.style.height,document.documentElement.scrollHeight,innerHeight,h?.getBoundingClientRect().top,o?.getBoundingClientRect().top,o?.getBoundingClientRect().width];
          if(JSON.stringify(window.framesSeen.at(-1))!==JSON.stringify(rec))window.framesSeen.push(rec);
          requestAnimationFrame(look);
        };
        requestAnimationFrame(look);
      });
      for (let i=0;i<2;i++){
        await show(report,'Report');
        await drawn('Report');
        await page.evaluate(()=>new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r))));
        await page.screenshot({path:join(process.env.SPEED_DIR,'short-'+viewport.width+'-'+i+'.png')});
        await show(notes,'Notes');
        await expect(page.locator('.structured-page-stage [data-block-id]').first()).toContainText('Title 0');
        await page.evaluate(()=>new Promise(r=>requestAnimationFrame(()=>requestAnimationFrame(r))));
        await page.screenshot({path:join(process.env.SPEED_DIR,'outline-'+viewport.width+'-'+i+'.png')});
      }
      const seen=await page.evaluate(()=>window.framesSeen);
      writeFileSync(join(process.env.SPEED_DIR,'frames-'+viewport.width+'.json'),JSON.stringify(seen));
      console.log('FRAMES',viewport.width,JSON.stringify(seen));
      const htmlFrames=seen.filter(r=>r[0]==='Report'&&r[1]);
      expect(htmlFrames.length).toBeGreaterThan(0);
      expect(new Set(htmlFrames.map(r=>r[1])).size).toBe(1);
      expect(htmlFrames.every(r=>r[2]<=r[3]+1)).toBe(true);
      if(viewport.width===1440){
        const rows=seen.filter(r=>r[0]==='Notes'&&r[6]>0);
        expect(rows.length).toBeGreaterThan(0);
        expect(rows.every(r=>Math.abs(r[4]-r[5])<=4)).toBe(true);
      }
    });
  });
