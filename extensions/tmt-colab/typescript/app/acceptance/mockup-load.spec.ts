import fs from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

/**
 * Mockup load timings through the real serve and door (#7449), for the PR's before/after table: a
 * page of 1 and of 5 phone mockups opened twice in one browser (the second time, the browser may
 * keep what the serve let it keep), and full screen opened on the first. Timing is evidence, never
 * a CI assertion: this runs only when COLAB_PERF_DIR names where the rows go, and
 * COLAB_PERF_LABEL names the build measured.
 */
const output = process.env.COLAB_PERF_DIR;
test.skip(!output, 'Set COLAB_PERF_DIR to measure');
test.setTimeout(300_000);
test.afterEach(disposeActiveWorlds);

const markup = (n: number) =>
  `<div data-tmt-ds-scope style="width:390px;height:640px"><tmt-ui-card heading="Mockup ${n}"><p>A phone screen drawn with the system's parts.</p><tmt-ui-button>Action ${n}</tmt-ui-button></tmt-ui-card></div>`;

/** Layout shift without recent input, summed from the first paint. */
async function observeShifts(page: Page) {
  await page.addInitScript(() => {
    const scope = globalThis as { perfShift?: number };
    scope.perfShift = 0;
    new PerformanceObserver((list) => {
      for (const entry of list.getEntries() as (PerformanceEntry & {
        value: number;
        hadRecentInput: boolean;
      })[])
        if (!entry.hadRecentInput) scope.perfShift! += entry.value;
    }).observe({ type: 'layout-shift', buffered: true });
  });
}

/** Milliseconds from the page's start until every mockup frame `inView` (or all) has drawn. */
function drawnBy(page: Page, inView: boolean) {
  return page.evaluate(
    (inView) =>
      new Promise<number>((resolve) => {
        const drawn = () => {
          const frames = [...document.querySelectorAll('.tmt-block-mockup-frame')].filter(
            (node) => {
              if (!inView) return true;
              const box = node.closest('.tmt-block-mockup-viewport')!.getBoundingClientRect();
              return box.bottom > 0 && box.top < innerHeight;
            },
          );
          return frames.length > 0 && frames.every((node) => !node.hasAttribute('aria-busy'));
        };
        const tick = () =>
          drawn()
            ? requestAnimationFrame(() => resolve(performance.now()))
            : requestAnimationFrame(tick);
        tick();
      }),
    inView,
  );
}

for (const count of [1, 5])
  test(`a page of ${count} mockup${count > 1 ? 's' : ''}: open, open again and full screen`, async () => {
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const browser = await pairBrowser(world, `mockup-load-${count}`);
      const cli = (args: string[]) =>
        JSON.parse(run(world, world.binaries.colab, [...args, '--json']));
      const created = cli(['page', 'create', '--title', `Mockups ${count}`, '--no-open']);
      for (let n = 1; n <= count; n++)
        cli([
          'block',
          'insert',
          created.pageId,
          '--type',
          'mockup',
          '--props',
          JSON.stringify({ preset: '390', theme: 'light', markup: markup(n) }),
        ]);
      const page = await browser.context.newPage();
      await page.setViewportSize({ width: 1440, height: 900 });
      await observeShifts(page);
      // Each renderer shell the browser asks for, and whether it came from its cache.
      const shells: { cached: boolean; cacheControl: string }[] = [];
      const cdp = await page.context().newCDPSession(page);
      await cdp.send('Network.enable');
      const fromCache = new Set<string>();
      cdp.on('Network.requestServedFromCache', ({ requestId }) => fromCache.add(requestId));
      cdp.on('Network.responseReceived', ({ requestId, response }) => {
        if (!response.url.includes('renderer.html')) return;
        shells.push({
          cached:
            fromCache.has(requestId) ||
            response.fromDiskCache === true ||
            response.fromPrefetchCache === true,
          cacheControl:
            response.headers['Cache-Control'] ?? response.headers['cache-control'] ?? '',
        });
      });
      const rows: Record<string, unknown>[] = [];
      for (const visit of ['first', 'again']) {
        shells.length = 0;
        await page.goto(new URL(created.path, door.origin).href);
        const openMs = await drawnBy(page, true);
        // Then each mockup brought into view in turn (a frame starts only near the view), until
        // every one has drawn.
        const scrolled = await page.evaluate(() => performance.now());
        for (const frame of await page.locator('.tmt-block-mockup-frame').all()) {
          await frame.scrollIntoViewIfNeeded();
          await expect(frame).not.toHaveAttribute('aria-busy', { timeout: 30_000 });
        }
        const allMs = (await page.evaluate(() => performance.now())) - scrolled;
        const cls = await page.evaluate(
          () => (globalThis as { perfShift?: number }).perfShift ?? 0,
        );
        await page.evaluate(() => window.scrollTo(0, 0));
        const frames = await page.locator('iframe').count();
        // Full screen on the first mockup: from the press until its frame shows drawn there.
        const open = page.getByRole('button', { name: 'Full screen', exact: true }).first();
        await open.scrollIntoViewIfNeeded();
        const fullMs = await open.evaluate(
          (button) =>
            new Promise<number>((resolve) => {
              const start = performance.now();
              (button as HTMLButtonElement).click();
              const tick = () => {
                const view = document.querySelector('[role="dialog"]');
                const frame = view?.querySelector('.tmt-block-mockup-frame');
                if (frame && !frame.hasAttribute('aria-busy') && frame.querySelector('iframe'))
                  requestAnimationFrame(() => resolve(performance.now() - start));
                else requestAnimationFrame(tick);
              };
              tick();
            }),
        );
        const fullFrames = await page.locator('iframe').count();
        await page.keyboard.press('Escape');
        await expect(page.getByRole('dialog')).toHaveCount(0);
        rows.push({
          build: process.env.COLAB_PERF_LABEL ?? '',
          mockups: count,
          visit,
          openMs: Math.round(openMs),
          allMs: Math.round(allMs),
          cls: Math.round(cls * 1000) / 1000,
          framesAtRest: frames,
          fullMs: Math.round(fullMs),
          framesInFullScreen: fullFrames,
          shells: shells.length,
          shellsFromCache: shells.filter((shell) => shell.cached).length,
          shellCacheControl: [...new Set(shells.map((shell) => shell.cacheControl))].join(' | '),
        });
      }
      fs.mkdirSync(output!, { recursive: true });
      fs.appendFileSync(
        path.join(output!, 'mockup-load.jsonl'),
        rows.map((row) => JSON.stringify(row)).join('\n') + '\n',
      );
    });
  });
