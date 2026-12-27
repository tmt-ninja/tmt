import { heldSends } from './harness/held-sends.js';
import { execFile } from 'node:child_process';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { textEnd } from './harness/structured-page.js';
import { capturePath } from '../e2e/captures.js';
import { freePort, run } from './harness/ask.js';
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
              ['create', '--title', title, '--no-open', ...args, '--json'],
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
        // The page may have got its size since the last frame: the next ones say where that leaves it.
        return page.evaluate(async () => {
          for (let frame = 0; frame < 2; frame += 1) await new Promise(requestAnimationFrame);
          return (window as unknown as { seen: number[] }).seen;
        });
      };
      const patch = (find: string, replace: string) =>
        promisify(execFile)(
          world.binaries.colab,
          ['patch', article.pageId, '--find', find, '--replace', replace, '--json'],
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

test('a tab pressed right after typing asks nothing while the browser stores slowly (#9344)', async () => {
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'owner');
    const colab = (...args: string[]) =>
      JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
    const create = (title: string) =>
      colab('create', '--title', title, '--structured', '--no-open') as {
        pageId: string;
        path: string;
      };
    const a = create('First draft');
    const b = create('Second draft');
    const { blockIds } = colab(
      'block',
      'insert',
      a.pageId,
      '--type',
      'paragraph',
      '--text',
      'Plan',
    ) as { blockIds: string[] };
    const page = await owner.context.newPage();
    await page.setViewportSize({ width: 1440, height: 900 });
    // Every write of a draft keeps its transaction open for 150 ms.
    await page.addInitScript(() => {
      for (const name of ['put', 'delete'] as const) {
        const write = IDBObjectStore.prototype[name] as (...args: unknown[]) => IDBRequest;
        (IDBObjectStore.prototype as unknown as Record<string, unknown>)[name] = function (
          this: IDBObjectStore,
          ...args: unknown[]
        ) {
          const request = write.apply(this, args);
          const key = name === 'put' ? args[1] : args[0];
          if (typeof key === 'string' && /^(owner-)?block-drafts:/.test(key)) {
            const until = performance.now() + 150;
            const hold = () => {
              if (performance.now() < until) this.get(key).onsuccess = hold;
            };
            hold();
          }
          return request;
        };
      }
    });
    const asked: string[] = [];
    page.on('dialog', (dialog) => {
      asked.push(dialog.message());
      void dialog.accept();
    });
    const url = new URL(a.path, door.origin);
    url.searchParams.set('tabs', `-,${b.pageId}`);
    await page.goto(url.href);
    const tab = (id: string) => page.locator(`[data-document-tab="${id}"]`);
    const block = page.locator(`[data-block-id="${blockIds[0]!}"]`);
    let words = 'Plan';
    for (const word of ['one', 'two', 'three', 'four', 'five', 'six']) {
      await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
      await expect(block).toContainText(words);
      await block.click();
      await block.locator('[contenteditable="true"]').press(textEnd);
      await page.keyboard.type(` ${word}`);
      words += ` ${word}`;
      await tab(b.pageId).click();
      await expect(tab(b.pageId)).toHaveAttribute('aria-selected', 'true');
      await page.goBack();
      await expect(tab(a.pageId)).toHaveAttribute('aria-selected', 'true');
    }
    await expect(block).toContainText(words);
    expect(asked).toEqual([]);
  });
});

// Hold the completion notification of a real draft write until all pointer events have arrived, and
// the page's own sends with it: text that the page has taken needs no draft and no wait (#9344).
type HeldVisit = Window & { releaseDraft?: () => void; pushes: string[] };
for (const action of ['drag', 'double click', 'B then C'] as const)
  test(`QA-074 tab choice while storing text: ${action}`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const owner = await pairBrowser(world, 'owner');
      const create = (title: string) =>
        JSON.parse(
          run(world, world.binaries.colab, [
            'create',
            '--title',
            title,
            '--structured',
            '--no-open',
            '--json',
          ]),
        ) as { pageId: string; path: string };
      const a = create('First draft');
      const b = create('Second draft');
      const c = create('Third draft');
      const paragraph = (
        JSON.parse(
          run(world, world.binaries.colab, [
            'block',
            'insert',
            a.pageId,
            '--type',
            'paragraph',
            '--text',
            'Plan',
            '--json',
          ]),
        ) as { blockIds: string[] }
      ).blockIds[0]!;
      const sends = await heldSends(owner.context);
      const page = await owner.context.newPage();
      await page.setViewportSize({ width: 1440, height: 900 });
      await page.addInitScript(() => {
        const visit = window as unknown as HeldVisit;
        visit.pushes = [];
        const push = history.pushState;
        history.pushState = function (...args) {
          push.apply(this, args);
          visit.pushes.push(location.pathname);
        };
      });
      const url = new URL(a.path, door.origin);
      url.searchParams.set('tabs', `-,${b.pageId},${c.pageId}`);
      await page.goto(url.href);
      const live = page.locator('.page-connection .status-label');
      await expect(live).toHaveText('Live');
      const tab = (id: string) => page.locator(`[data-document-tab="${id}"]`);
      await expect(tab(c.pageId)).toBeVisible();
      const block = page.locator(`[data-block-id="${paragraph}"]`);
      await block.click();
      await block.locator('[contenteditable="true"]').press(textEnd);
      // The browser can combine two router pushes in the same microtask into one entry.
      const visits = await page.evaluateHandle(() => {
        const paths: string[] = [];
        const router = (
          window as unknown as {
            __TSR_ROUTER__: ReturnType<typeof import('../src/router.js').createAppRouter>;
          }
        ).__TSR_ROUTER__;
        const unsubscribe = router.history.subscribe(({ action, location }) => {
          if (action.type === 'PUSH') paths.push(location.pathname);
        });
        return { paths, unsubscribe };
      });
      const before = await page.evaluate(() => {
        const visit = window as unknown as HeldVisit;
        visit.pushes = [];
        const put = IDBObjectStore.prototype.put;
        IDBObjectStore.prototype.put = function (value: unknown, key?: IDBValidKey) {
          const request = put.call(this, value, key);
          if (typeof key === 'string' && /^(owner-)?block-drafts:/.test(key)) {
            IDBObjectStore.prototype.put = put;
            const tx = this.transaction;
            tx.addEventListener(
              'complete',
              (event) => {
                event.stopImmediatePropagation();
                visit.releaseDraft = () => tx.oncomplete?.call(tx, event);
              },
              { capture: true, once: true },
            );
          }
          return request;
        };
        return history.length;
      });
      sends.hold();
      await page.keyboard.insertText(' tomorrow');
      await page.waitForFunction(() => !!(window as unknown as HeldVisit).releaseDraft, undefined, {
        timeout: 10000,
      });
      if (action === 'drag') {
        const start = (await tab(b.pageId).boundingBox())!;
        const end = (await tab(c.pageId).boundingBox())!;
        await page.mouse.move(start.x + 40, start.y + 10);
        await page.mouse.down();
        await page.mouse.move(end.x + 40, start.y + 10, { steps: 8 });
        await page.mouse.up();
        await expect.poll(async () => (await tab(b.pageId).boundingBox())?.x).toBe(end.x);
      } else if (action === 'double click') await tab(b.pageId).dblclick();
      else {
        await tab(b.pageId).click();
        await tab(c.pageId).click();
      }
      await expect(tab(a.pageId)).toHaveAttribute('aria-selected', 'true');
      const frames = await page.evaluateHandle(() => {
        const frames: (string | number)[][] = [];
        let frame: number;
        const read = () => {
          frames.push(
            Array.from(document.querySelectorAll('[data-document-tab]')).flatMap((el) => {
              const { x, y, width, height } = el.getBoundingClientRect();
              return [el.getAttribute('data-document-tab')!, x, y, width, height];
            }),
          );
          frame = requestAnimationFrame(read);
        };
        read();
        (window as unknown as HeldVisit).releaseDraft!();
        return { frames, stop: () => cancelAnimationFrame(frame) };
      });
      sends.release();
      const chosen = action === 'B then C' ? c : b;
      await expect(tab(chosen.pageId)).toHaveAttribute('aria-selected', 'true');
      await expect(live).toHaveText('Live');
      const result = await frames.evaluate(async (recording, historyEvents) => {
        await new Promise<void>((resolve) =>
          requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
        );
        recording.stop();
        historyEvents.unsubscribe();
        return {
          visits: historyEvents.paths,
          frames: recording.frames,
          pushes: (window as unknown as HeldVisit).pushes,
          length: history.length,
          tabs: new URL(location.href).searchParams.get('tabs'),
        };
      }, visits);
      writeFileSync(capturePath(`tabs-${action}.json`), JSON.stringify(result));
      expect.soft(result.visits).toHaveLength(1);
      expect.soft(result.pushes).toHaveLength(1);
      expect.soft(result.length).toBe(before + 1);
      expect
        .soft(result.tabs)
        .toBe(
          action === 'drag'
            ? `${a.pageId},${c.pageId},-`
            : action === 'double click'
              ? `${a.pageId},-,${c.pageId}`
              : `${a.pageId},${b.pageId},-`,
        );
      expect(result.frames[0]).toHaveLength(15);
      expect.soft(new Set(result.frames.map((frame) => JSON.stringify(frame))).size).toBe(1);
      await page.goBack();
      await expect(tab(a.pageId)).toHaveAttribute('aria-selected', 'true');
      await expect(block).toContainText('Plan tomorrow');
    });
  });
