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
  test(`a tab goes back to where its HTML page was left, ${viewport.width}px wide`, async () => {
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
      const report = await html('Report', 40);
      const notes = await create('Notes');

      const page = await owner.context.newPage();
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
      await leaveAt(2600);
      const whole = await height();
      const back = async () => {
        await show(article, 'Article');
        await drawn('Article');
        await expect.poll(height).toBe(whole);
        expect(await place()).toBe(2600);
      };

      await show(notes, 'Notes');
      await expect.poll(place).toBe(0);
      // Resize a returning page after its saved height is in place and before the frame can
      // report its content height. A shorter viewport must not collapse the saved scroll range.
      let release!: () => void;
      const held = new Promise<void>((resolve) => {
        release = resolve;
      });
      await page.route(
        '**/renderer.html',
        async (route) => {
          await held;
          await route.continue();
        },
        { times: 1 },
      );
      const request = page.waitForRequest('**/renderer.html');
      let resized: number;
      try {
        await show(article, 'Article');
        await request;
        await expect.poll(place).toBe(2600);
        await page.setViewportSize({ ...viewport, height: viewport.height - 40 });
        await page.evaluate(
          () =>
            new Promise<void>((resolve) =>
              requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
            ),
        );
        resized = await place();
      } finally {
        release();
      }
      await drawn('Article');
      await expect.poll(height).toBe(whole);
      expect(resized).toBe(2600);
      expect(await place()).toBe(2600);
      await page.setViewportSize(viewport);

      await show(report, 'Report');
      await drawn('Report');
      await expect.poll(place).toBe(0);
      await leaveAt(1500);
      await back();
      await show(report, 'Report');
      await drawn('Report');
      await expect.poll(place).toBe(1500);

      /** The places the window had, one after the other, from the press until the page is whole. */
      const placesOf = async (returned: () => Promise<void>) => {
        await page.evaluate(() => {
          const seen: number[] = [];
          Object.assign(window, { seen });
          const look = () => {
            const frame = document.querySelector<HTMLElement>('.frame-host iframe');
            if (document.title.startsWith('Article') && frame?.dataset.renderId)
              if (seen.at(-1) !== Math.round(scrollY)) seen.push(Math.round(scrollY));
            requestAnimationFrame(look);
          };
          look();
        });
        await returned();
        return page.evaluate(() => (window as unknown as { seen: number[] }).seen);
      };
      const patch = (find: string, replace: string) =>
        promisify(execFile)(
          world.binaries.colab,
          ['page', 'patch', article.pageId, '--find', find, '--replace', replace, '--json'],
          { env: person },
        );
      const words = page.frameLocator('.frame-host iframe');

      // Longer below the place: nothing moves.
      await patch('<p>The end</p>', `${parts(60, 70)}<p>The new end</p>`);
      const longer = await placesOf(async () => {
        await show(article, 'Article');
        await expect(words.getByText('The new end')).toBeAttached();
        await expect.poll(height).toBeGreaterThan(whole);
      });
      expect(longer).toEqual([2600]);

      // Shorter than the place: the page's end, and it stays there.
      await show(notes, 'Notes');
      await patch(`${parts(2, 70)}<p>The new end</p>`, '<p>The short end</p>');
      const shorter = await placesOf(async () => {
        await show(article, 'Article');
        await expect(words.getByText('The short end')).toBeAttached();
        await expect.poll(height).toBeLessThan(2600);
      });
      const end = await page.evaluate(() =>
        Math.round(document.documentElement.scrollHeight - innerHeight),
      );
      console.log(
        `places after it got shorter, ${viewport.width}px: ${shorter.join(', ')}; end ${end}`,
      );
      expect(shorter.at(-1)).toBe(end);
      expect(shorter.length).toBeLessThanOrEqual(2);
    });
  });
