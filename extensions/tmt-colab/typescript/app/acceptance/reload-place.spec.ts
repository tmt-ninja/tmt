import { execFile } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test, type Page } from '@playwright/test';
import { freePort } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

const WORDS = 'A sentence that fills the page a little more. '.repeat(6);
const SIZE = 60;

/** A picture that is higher than a phone is wide. */
async function drawing(page: Page) {
  const data = await page.evaluate(() => {
    const canvas = document.createElement('canvas');
    canvas.width = 640;
    canvas.height = 480;
    canvas.getContext('2d')!.fillRect(0, 0, 640, 240);
    return canvas.toDataURL('image/png').split(',')[1]!;
  });
  return Buffer.from(data, 'base64');
}

/** Records, per frame, how deep the window was once the page had something to read. */
async function watchFrames(page: Page) {
  await page.addInitScript(() => {
    const depths: number[] = [];
    Object.assign(window, { depths });
    const step = () => {
      if (document.querySelector('[data-block-id]')) depths.push(Math.round(scrollY));
      requestAnimationFrame(step);
    };
    requestAnimationFrame(step);
  });
}

/** While `late-pictures` is set, a picture reaches the page 1.5 s after its text; it counts them. */
async function latePictures(page: Page) {
  await page.addInitScript(() => {
    const set = Element.prototype.setAttribute;
    Element.prototype.setAttribute = function (name, value) {
      const count = sessionStorage.getItem('late-pictures');
      if (count === null || name !== 'src' || !(this instanceof HTMLImageElement))
        return set.call(this, name, value);
      setTimeout(() => {
        set.call(this, name, value);
        sessionStorage.setItem('late-pictures', String(Number(count) + 1));
      }, 1_500);
    };
  });
}

/** The height of the document has stood still for a while. */
async function settle(page: Page) {
  let before = -1;
  let same = 0;
  await expect
    .poll(
      async () => {
        const now = await page.evaluate(() => document.documentElement.scrollHeight);
        same = now === before ? same + 1 : 0;
        before = now;
        return same;
      },
      { intervals: [100], timeout: 20_000 },
    )
    .toBeGreaterThanOrEqual(8);
}

for (const [width, height] of [
  [1440, 900],
  [390, 844],
] as const)
  test(`a reload keeps the place in a long page, ${width}px wide`, async () => {
    test.setTimeout(150_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const { context } = await pairBrowser(world, 'reload');
      const { TMT_AGENT: _, ...person } = world.env();
      const colab = async (...args: string[]) =>
        JSON.parse(
          (
            await promisify(execFile)(world.binaries.colab, [...args, '--json'], {
              env: person,
            })
          ).stdout,
        );
      const page = await context.newPage();
      page.setDefaultTimeout(20_000);
      await page.setViewportSize({ width, height });

      const plan = await colab('create', '--title', 'Plan', '--no-open', '--structured');
      const picture = join(world.root, 'picture.png');
      writeFileSync(picture, await drawing(page));
      const { attachment } = await colab('attachment', 'attach', plan.pageId, picture);
      const src = `colab-attachment:${attachment.attachmentId}`;
      const ids = Array.from({ length: SIZE }, () => randomUUID());
      const batch = join(world.root, 'plan.json');
      writeFileSync(
        batch,
        JSON.stringify(
          ids.map((id, n) => ({
            op: 'insert',
            id,
            ...(n % 6 === 3
              ? { type: 'image', props: { images: [{ src, alt: `Picture ${n}` }] } }
              : { type: 'paragraph', text: `Plan ${n}. ${WORDS}` }),
          })),
        ),
      );
      await colab('block', 'batch', plan.pageId, '--file', batch);
      const html = join(world.root, 'article.html');
      writeFileSync(
        html,
        `<h1>Article</h1>${Array.from({ length: 50 }, (_, n) => `<p id="p${n}">Passage ${n}. ${WORDS}</p>`).join('')}`,
      );
      const article = await colab(
        'create',
        '--title',
        'Article',
        '--no-open',
        '--html',
        '--reason',
        'A long HTML page',
        '--file',
        html,
      );

      const at = new URL(plan.path, door.origin).href;
      const depth = () => page.evaluate(() => Math.round(scrollY));
      const held = page.locator(`[data-block-id="${ids[20]}"]`);
      const top = async () => (await held.boundingBox())!.y;
      const last = page.locator(`[data-block-id="${ids[SIZE - 1]}"]`);
      const wheelTo = async (target: number) => {
        await page.mouse.move(width / 2, height / 2);
        await expect
          .poll(async () => {
            const away = (await top()) - target;
            if (Math.abs(away) > 60) await page.mouse.wheel(0, away);
            return Math.abs(away);
          })
          .toBeLessThanOrEqual(60);
        await settle(page);
      };

      await page.goto(at);
      await expect(last).toBeAttached();
      await settle(page);
      expect(await depth()).toBe(0);
      await wheelTo(120);
      const left = { depth: await depth(), top: await top() };
      expect(left.depth).toBeGreaterThan(height);

      await watchFrames(page);
      await latePictures(page);
      // Twice: the place is also kept when nothing was scrolled in between.
      for (const time of ['first', 'second']) {
        await page.reload();
        await expect(last).toBeAttached();
        await settle(page);
        expect(Math.abs((await top()) - left.top), `${time} reload`).toBeLessThanOrEqual(2);
        expect(Math.abs((await depth()) - left.depth), `${time} reload`).toBeLessThanOrEqual(2);
        const depths = await page.evaluate(
          () => (window as unknown as { depths: number[] }).depths,
        );
        expect(
          depths.filter((y) => y < height),
          `${time} reload: frames near the top`,
        ).toEqual([]);
      }

      // Pictures that come after the text do not carry the reader away.
      await page.evaluate(() => sessionStorage.setItem('late-pictures', '0'));
      await page.reload();
      await expect(last).toBeAttached();
      const late = () => page.evaluate(() => Number(sessionStorage.getItem('late-pictures')));
      await expect.poll(late).toBeGreaterThan(0);
      await settle(page);
      expect(Math.abs((await top()) - left.top), 'late pictures').toBeLessThanOrEqual(2);
      await page.evaluate(() => sessionStorage.removeItem('late-pictures'));

      // A new visit to the same address starts at the top, and so does its own reload there.
      await page.goto('about:blank');
      await page.goto(at);
      await expect(last).toBeAttached();
      await settle(page);
      expect(await depth()).toBe(0);
      await page.reload();
      await expect(last).toBeAttached();
      await settle(page);
      expect(await depth()).toBe(0);

      // An address that names a block opens at the block again, wherever the reader went.
      await wheelTo(120);
      await page.goto('about:blank');
      await page.goto(`${at}#anchor=block-${ids[40]}`);
      const named = page.locator(`[data-block-id="${ids[40]}"]`);
      await expect(named).toBeInViewport();
      await settle(page);
      await page.mouse.move(width / 2, height / 2);
      await page.mouse.wheel(0, -2 * height);
      await expect(named).not.toBeInViewport();
      expect(page.url()).toContain(`block-${ids[40]}`);
      await page.reload();
      await expect(named).toBeInViewport();

      // An owner route has the page itself in its fragment, which is no place in it.
      const { spaceId } = await colab('show', plan.pageId);
      await page.goto('about:blank');
      await page.goto(`${door.mounts}colab/#space=${spaceId}&path=%2Fpages%2F${plan.pageId}`);
      await expect(last).toBeAttached();
      await settle(page);
      expect(await depth()).toBe(0);
      await wheelTo(120);
      const routed = await top();
      await page.reload();
      await expect(last).toBeAttached();
      await settle(page);
      expect(Math.abs((await top()) - routed), 'owner route').toBeLessThanOrEqual(2);

      // A page of HTML.
      await page.goto(new URL(article.path, door.origin).href);
      const passage = page.frameLocator('.frame-host iframe').locator('#p30');
      await expect(passage).toBeAttached();
      await settle(page);
      await page.mouse.move(width / 2, height / 2);
      await page.mouse.wheel(0, 1_200);
      await expect.poll(depth).toBe(1_200);
      await page.reload();
      await expect(passage).toBeAttached();
      await settle(page);
      expect(await depth()).toBe(1_200);
    });
  });
