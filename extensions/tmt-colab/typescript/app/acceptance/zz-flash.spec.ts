import { execFile } from 'node:child_process';
import { mkdirSync } from 'node:fs';
import { promisify } from 'node:util';
import { expect, test, type Route } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
test.afterEach(disposeActiveWorlds);
test('what an opening page says', async () => {
  test.setTimeout(300_000);
  const out = `${process.env.GITHUB_WORKSPACE}/zz-out`;
  mkdirSync(out, { recursive: true });
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'owner', { talk: true });
    const { TMT_AGENT: _, ...person } = world.env();
    const colab = async (...args: string[]) =>
      JSON.parse((await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env: person })).stdout);
    const { pageId, path } = await colab('page', 'create', '--title', 'Plan for the week', '--no-open');
    for (let n = 1; n <= 5; n++) await colab('block', 'insert', pageId, '--type', 'paragraph', '--text', `Line ${n} of the plan.`);
    const page = await owner.context.newPage();
    await page.addInitScript(() => {
      const w = window as unknown as { said: string[] };
      w.said = [];
      const look = () => {
        const b = [...document.querySelectorAll<HTMLElement>('.page-mobile-title button.page-meta-state')].find((e) => e.offsetWidth);
        if (b) {
          const inner = b.firstElementChild ?? b;
          const said = getComputedStyle(inner).opacity === '0' ? '(empty)' : b.innerText;
          if (w.said.at(-1) !== said) w.said.push(said);
        }
        requestAnimationFrame(look);
      };
      requestAnimationFrame(look);
    });
    const url = new URL(path, door.origin).href;
    const trigger = page.locator('.page-mobile-title:visible button.page-meta-state');
    await page.goto(url);
    await expect(trigger).toHaveText('Discussing');
    for (let n = 0; n < 15; n++) {
      await page.reload();
      await expect(trigger).toHaveText('Discussing');
      await page.waitForTimeout(300);
      console.log('SAID', JSON.stringify(await page.evaluate(() => (window as unknown as { said: string[] }).said)));
    }
    for (const width of [1440, 390])
      for (const theme of ['light', 'dark']) {
        await page.setViewportSize({ width, height: 900 });
        await page.evaluate((v) => localStorage.setItem('tmt-ui-theme', v), theme);
        let release!: () => void;
        const held = new Promise<void>((r) => (release = r));
        const hold = async (route: Route) => { await held; await route.continue(); };
        await page.route(/\/api\/work-facts$/, hold);
        await page.reload();
        await expect(trigger).toBeVisible();
        await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
        const place = async (when: string) => {
          const b = await trigger.boundingBox();
          const c = await page.locator('[data-block-id]').first().boundingBox();
          console.log('PLACE', width, theme, when, JSON.stringify([b, c?.y]));
          await page.screenshot({ path: `${out}/${when}-${width}-${theme}.png`, animations: 'allow' });
        };
        const at = (time: number) => trigger.evaluate((b, t) => {
          for (const a of b.getAnimations({ subtree: true })) { a.pause(); a.currentTime = t; }
        }, time);
        await at(0);
        await place('1-early');
        await at(1000);
        await place('2-slow');
        release();
        await expect(trigger).toHaveText('Discussing');
        await place('3-known');
        await page.unroute(/\/api\/work-facts$/, hold);
      }
  });
});
