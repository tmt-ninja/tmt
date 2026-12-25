// #9245: on an HTML page the question's card stands in the space that the page keeps for it, in the
// built app: after the page's own script drew it again many times, folded and open, at both widths,
// and after a time in another browser tab.
import { randomUUID } from 'node:crypto';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { createPage, freePort, openPage } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

const heights = [300, 60, 420, 200, 120];
const source = (id: string) =>
  `<!doctype html><html><head><style>*{box-sizing:border-box}body{margin:0;font:16px/1.5 sans-serif}.wrap{max-width:1100px;margin:auto;padding:0 24px}#art{height:120px;background:#c2c8c8}footer{margin-top:34px;padding:28px 0;border-top:2px solid}</style></head><body><main class="wrap"><h1>Study</h1><nav>${heights.map((height) => `<button data-height="${height}">${height}</button>`).join('')}</nav><div id="art"></div><p class="words">Words before.</p><tmt-question data-id="${id}" data-kind="single"><p data-question>Which one stays?</p><span data-choice>One</span><span data-choice>Two</span></tmt-question><footer class="words">Words after.</footer></main><script>for(const b of document.querySelectorAll('button'))b.onclick=()=>{document.getElementById('art').style.height=b.dataset.height+'px'}</script></body></html>`;

/** How far the card is from its space, and whether it is over the page's words. */
async function apart(page: Page) {
  const frame = page.frameLocator('iframe');
  const card = await page.locator('.question-inline:not([data-detached])').boundingBox();
  const space = await frame.locator('[data-colab-block-slot]').first().boundingBox();
  if (!card || !space) return 'not drawn';
  if (Math.abs(card.y - space.y) > 1 || Math.abs(card.height - space.height) > 1)
    return `${card.y - space.y} px from its space`;
  for (const words of await frame.locator('.words').all()) {
    const box = (await words.boundingBox())!;
    if (box.y < card.y + card.height - 1 && box.y + box.height > card.y + 1) return 'over words';
  }
  return 'in place';
}
const together = (page: Page, message: string) =>
  expect.poll(() => apart(page), { message, timeout: 15_000 }).toBe('in place');

test('the card of a question stays in its space on a page that draws itself again', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const agent = await world.startAgent('card-agent');
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'card-reader', { talk: true });
    const id = randomUUID();
    const page = await openPage(
      door,
      browser,
      createPage(world, 'Card in its space', source(id), agent.pane, [{ id }]),
    );
    const press = async (height: number) => {
      await page.frameLocator('iframe').locator(`[data-height="${height}"]`).click();
      await together(page, `after ${height}`);
    };
    await together(page, 'open');
    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 900 });
      for (const height of heights) await press(height);
    }
    const card = page.locator('.question-group-card');
    await card.getByText('One', { exact: true }).first().click();
    await card.getByRole('button', { name: /^Send answer/ }).click();
    const strip = card.locator('.answered-strip');
    await expect(strip).toHaveAttribute('aria-expanded', 'false', { timeout: 30_000 });
    for (const width of [390, 1440]) {
      await page.setViewportSize({ width, height: 900 });
      for (const height of heights) {
        await press(height);
        await strip.click();
        await together(page, `turned over at ${height}`);
      }
    }
    const other = await browser.context.newPage();
    await other.bringToFront();
    await page
      .frameLocator('iframe')
      .locator('#art')
      .evaluate((art) => ((art as HTMLElement).style.height = '360px'));
    await page.bringToFront();
    await together(page, 'back from another tab');
    for (const height of heights) await press(height);
    // A movement that makes the page taller for a second (#9255).
    const art = page.frameLocator('iframe').locator('#art');
    await art.evaluate((node) => {
      node.style.transition = 'height 1s';
      node.style.height = '900px';
    });
    await expect.poll(() => art.evaluate((node) => node.clientHeight)).toBe(900);
    await together(page, 'after a movement');
    await expect(page.locator('iframe')).toHaveAttribute('data-scroll-mode', 'window');
    // A page whose height follows the window still gets its own scrolling.
    const coupled = await openPage(
      door,
      browser,
      createPage(
        world,
        'As tall as the window',
        '<style>body{margin:0}</style><div style="height:calc(100vh + 120px)">Tall</div>',
        agent.pane,
      ),
    );
    await expect(coupled.locator('iframe')).toHaveAttribute('data-scroll-mode', 'frame');
  });
});
