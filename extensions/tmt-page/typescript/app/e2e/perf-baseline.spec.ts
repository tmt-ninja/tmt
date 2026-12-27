import { appendFileSync, existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Locator, type Page } from '@playwright/test';
import { chatAction, commentsAction } from '../test/page-actions.js';
import { servePageRuntime } from './page-runtime.js';

/**
 * Local list and mockup measurements (#7354 follow-up, topic 688259f3): node counts, open time,
 * scroll frames, layout shift, sandboxes started and heap, at 1440 and 390. Timing is evidence for
 * the PR's table, never a CI assertion, so this runs only when COLAB_PERF_DIR names where the table
 * goes. Budget: at most 1,500 nodes per open surface, open in 100 ms or less, p95 frame ≤ 16.7 ms.
 */
const output = process.env.COLAB_PERF_DIR;
// The table is written once, after the last test, so they run in order on one worker (#8192).
test.describe.configure({ mode: 'default' });
test.skip(!output, 'Set COLAB_PERF_DIR to measure');
// A 30-mockup page and 500-row lists take longer than an ordinary case to open and scroll.
test.setTimeout(120_000);

interface Row {
  surface: string;
  width: number;
  nodes: number;
  pageNodes: number;
  openMs: number;
  p95FrameMs: number;
  worstFrameMs: number;
  longTasks: number;
  cls: number;
  sandboxes?: number;
  heapMb?: number;
  // Chat's batches: the longest task while older turns mounted (0 when none passed 50 ms).
  longestMountTaskMs?: number;
}
// Each row is appended as it is measured: a failed case restarts the worker, and the table is
// drawn from every row the run wrote.
const rowsFile = () => path.join(output!, 'perf-rows.jsonl');

const askFixture = '/test/ask-page-browser.tsx';
const panel = '.tmt-side-panel:not([hidden])';
const chatTab = `${panel} [role="tabpanel"]:not([hidden]):has(.discussion-region[data-panel="chat"])`;
const commentsTab = `${panel} [role="tabpanel"]:not([hidden]):has(.discussion-region[data-panel="comments"])`;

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

/** From the trusted `event` on the trigger until `region` shows `ready` and paints a frame. */
async function timeOpen(
  page: Page,
  trigger: Locator,
  region: string,
  ready: string,
  event: 'click' | 'keydown' = 'click',
) {
  await page.evaluate(
    ({ region, ready, event }) => {
      const scope = globalThis as { perfOpen?: Promise<number> };
      scope.perfOpen = new Promise((resolve) => {
        document.addEventListener(
          event,
          (start) => {
            const tick = () =>
              document.querySelector(region)?.textContent?.includes(ready)
                ? requestAnimationFrame(() => resolve(performance.now() - start.timeStamp))
                : requestAnimationFrame(tick);
            tick();
          },
          { capture: true, once: true },
        );
      });
    },
    { region, ready, event },
  );
  if (event === 'click') await trigger.click();
  else await trigger.press('Enter');
  return page.evaluate(() => (globalThis as { perfOpen?: Promise<number> }).perfOpen!);
}

/** Scroll the nearest scroller around `ready`'s text to its end, one step per frame. */
async function scrollFrames(page: Page, region: string, ready: string, px?: number) {
  return page.evaluate(
    async ({ region, ready, px }) => {
      const root = document.querySelector(region)!;
      const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
      let node: Node | null = walker.nextNode();
      while (node && !node.textContent?.includes(ready)) node = walker.nextNode();
      let scroller: Element | null = node?.parentElement ?? root;
      while (scroller && scroller !== document.documentElement) {
        const style = getComputedStyle(scroller);
        if (
          /(auto|scroll)/.test(style.overflowY) &&
          scroller.scrollHeight > scroller.clientHeight + 1
        )
          break;
        scroller = scroller.parentElement;
      }
      const target = (scroller ?? document.scrollingElement)!;
      const long: number[] = [];
      const observer = new PerformanceObserver((list) => {
        for (const entry of list.getEntries()) long.push(entry.duration);
      });
      observer.observe({ type: 'longtask' });
      // `px` scrolls a fixed distance, the same whatever the list's height; else the whole list.
      const distance = Math.min(px ?? Infinity, target.scrollHeight - target.clientHeight);
      const start = target.scrollTop;
      const frames: number[] = [];
      let last = performance.now();
      for (let step = 1; step <= 120; step++) {
        target.scrollTop = start + ((distance - start) * step) / 120;
        await new Promise((resolve) => requestAnimationFrame(resolve));
        const now = performance.now();
        frames.push(now - last);
        last = now;
      }
      observer.disconnect();
      frames.sort((a, b) => a - b);
      return {
        p95: frames[Math.floor(frames.length * 0.95)]!,
        worst: frames.at(-1)!,
        longTasks: long.length,
      };
    },
    { region, ready, px },
  );
}

async function record(
  page: Page,
  surface: string,
  width: number,
  region: string,
  ready: string,
  openMs: number,
  px?: number,
  extra: Partial<Row> = {},
) {
  const frames = await scrollFrames(page, region, ready, px);
  const facts = await page.evaluate((region) => {
    const scope = globalThis as { perfShift?: number };
    const memory = (performance as { memory?: { usedJSHeapSize: number } }).memory;
    return {
      nodes: document.querySelector(region)?.querySelectorAll('*').length ?? 0,
      pageNodes: document.querySelectorAll('*').length,
      cls: scope.perfShift ?? 0,
      sandboxes: document.querySelectorAll('iframe').length,
      heapMb: memory ? memory.usedJSHeapSize / 2 ** 20 : undefined,
    };
  }, region);
  const row: Row = {
    surface,
    width,
    nodes: facts.nodes,
    pageNodes: facts.pageNodes,
    openMs,
    p95FrameMs: frames.p95,
    worstFrameMs: frames.worst,
    longTasks: frames.longTasks,
    cls: facts.cls,
    sandboxes: facts.sandboxes,
    ...(facts.heapMb === undefined ? {} : { heapMb: facts.heapMb }),
    ...extra,
  };
  mkdirSync(output!, { recursive: true });
  appendFileSync(rowsFile(), `${JSON.stringify(row)}\n`);
  return row;
}

async function mountAsk(page: Page, width: number, options: Record<string, unknown>) {
  await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
  await observeShifts(page);
  await page.goto('/');
  await page.evaluate(async ({ fixture, options }) => (await import(fixture)).mount(options), {
    fixture: askFixture,
    options,
  });
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
}
async function call(page: Page, method: string, ...args: unknown[]) {
  await page.evaluate(
    async ({ fixture, method, args }) => (await import(fixture))[method](...args),
    { fixture: askFixture, method, args },
  );
}

for (const width of [1440, 390]) {
  test(`Chat with 1,000 turns at ${width}`, async ({ page }) => {
    await mountAsk(page, width, { history: 'chat' });
    await call(page, 'scrollHistory', 1000);
    const ready = 'History turn 1000.';
    const open = await timeOpen(page, chatAction(page), chatTab, ready);
    await record(page, 'Chat, 1,000 turns', width, chatTab, ready, open);
    // Every batch mounted: the reader scrolls back until the first turn is drawn, and the turns stay.
    const first = page
      .locator(chatTab)
      .getByTestId('comment-entry')
      .filter({ hasText: 'History turn 1.' });
    await page.evaluate(() => {
      const scope = globalThis as { perfMountTasks?: number[] };
      scope.perfMountTasks = [];
      new PerformanceObserver((list) => {
        for (const entry of list.getEntries()) scope.perfMountTasks!.push(entry.duration);
      }).observe({ type: 'longtask' });
    });
    const started = Date.now();
    await expect
      .poll(
        async () => {
          await page.evaluate((ready) => {
            const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
            let node: Node | null = walker.nextNode();
            while (node && !node.textContent?.includes(ready)) node = walker.nextNode();
            let scroller = node?.parentElement ?? null;
            while (scroller && !/(auto|scroll)/.test(getComputedStyle(scroller).overflowY))
              scroller = scroller.parentElement;
            scroller?.scrollTo({ top: 0 });
          }, ready);
          return first.count();
        },
        { timeout: 30_000 },
      )
      .toBe(1);
    const mounted = Date.now() - started;
    const longestMountTaskMs = await page.evaluate(() =>
      Math.max(0, ...(globalThis as { perfMountTasks?: number[] }).perfMountTasks!),
    );
    await record(
      page,
      'Chat, 1,000 turns, all mounted',
      width,
      chatTab,
      'History turn 1.',
      mounted,
      undefined,
      { longestMountTaskMs },
    );
  });

  test(`Comments with 500 threads at ${width}`, async ({ page }) => {
    await mountAsk(page, width, { history: 'thread' });
    await call(page, 'scaleThreads', 500);
    const ready = 'Comment 1 on the selected text.';
    const open = await timeOpen(page, await commentsAction(page), commentsTab, ready);
    await record(page, 'Comments, 500 threads', width, commentsTab, ready, open);
  });

  test(`To-dos with 500 items at ${width}`, async ({ page }) => {
    // The To-dos tab is the page creator's.
    await mountAsk(page, width, { structuredOutline: true, scaleTodos: 500, creator: true });
    await chatAction(page).click();
    const region = `${panel} [role="tabpanel"]:not([hidden])`;
    const ready = 'To-do 2: check the shared page';
    const open = await timeOpen(
      page,
      page.locator(panel).getByRole('tab', { name: 'To-dos', exact: true }),
      region,
      ready,
    );
    await record(page, 'To-dos, 500 items', width, region, ready, open);
  });

  // No Resources row: Resources lists the page's own resources now (#7340), not links read from
  // Chat, so this fixture's 500 Chat links give it nothing to draw.

  // The whole list in 120 steps, and a fixed 2,400 px in 120 steps (20 px a frame): a windowed
  // list is its whole height from the start, while a list that loads 50 rows at a time is not, so
  // only the fixed distance compares the two at one speed.
  for (const [surface, hash, px] of [
    ['All pages, 2,000', '/work/list?stage=all', undefined],
    ['All pages, 2,000 · 2,400 px', '/work/list?stage=all', 2400],
    ['Work, 2,000', '/', undefined],
  ] as const)
    test(`${surface} at ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
      await observeShifts(page);
      await page.goto('/');
      const ready = 'Review 2';
      // Open time here is the mount: from the call until the first rows paint.
      const open = await page.evaluate(
        async ({ hash, ready }) => {
          const start = performance.now();
          const path = '/test/page-list-browser.tsx';
          await (await import(path)).mountPageList('scale', hash);
          await new Promise<void>((resolve) => {
            const tick = () =>
              document.body.textContent?.includes(ready)
                ? requestAnimationFrame(() => resolve())
                : requestAnimationFrame(tick);
            tick();
          });
          return performance.now() - start;
        },
        { hash, ready },
      );
      await record(page, surface, width, 'body', ready, open, px);
    });

  test(`Emoji picker at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await observeShifts(page);
    await page.goto('/');
    await page.evaluate(async () => {
      const path = '/test/work-page-browser.tsx';
      (await import(path)).mountWorkPage(true, 'tree', false);
    });
    const tile = page.getByRole('button', { name: 'Add page icon', exact: true }).first();
    await expect(tile).toBeVisible();
    // A popover named Page icon at 1440, a sheet titled Page icon on a phone.
    const region = '[role="dialog"]';
    // The first category's first emoji: the picker is open once its first grid has drawn.
    const ready = '😀';
    const open = await timeOpen(page, tile, region, ready, 'keydown');
    await record(page, 'Emoji picker', width, region, ready, open);
  });

  test(`Page with 30 mockups (Both) at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await observeShifts(page);
    // The mockups' design system comes from the page runtime, as the door serves it.
    await servePageRuntime(page);
    await page.goto('/');
    const open = await page.evaluate(async () => {
      const markup = (n: number) =>
        `<main><h1>Mockup ${n}</h1><p>A stage with the system's parts.</p><tmt-ui-button>Action ${n}</tmt-ui-button></main>`;
      const start = performance.now();
      const path = '/test/structured-page-browser.tsx';
      (await import(path)).mount('spec', {
        // The page opens on its mockups: open waits for the ones in the first view to draw.
        mockupsFirst: true,
        mockup: { preset: '390', theme: 'both', markup: markup(1) },
        mockups: Array.from({ length: 29 }, (_, index) => ({
          id: `mock-${index + 2}`,
          props: {
            preset: index % 2 ? '390' : 'auto',
            theme: 'both',
            markup: markup(index + 2),
          },
        })),
      });
      // Open is when the first screen has settled: the blocks have drawn, and every mockup stage
      // in view has drawn its sandboxed frame (the stage's own busy state says so).
      const drawn = () =>
        document.querySelector('[data-block-id]') !== null &&
        [...document.querySelectorAll('.tmt-block-mockup-frame')]
          .filter((node) => {
            const box = node.getBoundingClientRect();
            return box.bottom > 0 && box.top < innerHeight;
          })
          .every((node) => !node.hasAttribute('aria-busy'));
      await new Promise<void>((resolve) => {
        const tick = () =>
          drawn() ? requestAnimationFrame(() => resolve()) : requestAnimationFrame(tick);
        tick();
      });
      return performance.now() - start;
    });
    // Sandboxes started before any scroll, then after scrolling the whole page.
    const before = await page.evaluate(() => document.querySelectorAll('iframe').length);
    await record(
      page,
      `Page, 30 mockups (Both) · ${before} sandboxes before scroll`,
      width,
      '#structured-page-fixture',
      '',
      open,
    );
  });
}

test.afterAll(() => {
  if (!output || !existsSync(rowsFile())) return;
  const rows = readFileSync(rowsFile(), 'utf8')
    .split('\n')
    .filter(Boolean)
    .map((line) => JSON.parse(line) as Row);
  const fixed = (value: number | undefined, digits = 1) =>
    value === undefined ? '' : value.toFixed(digits);
  const table = [
    '| Surface | Width | Nodes (surface) | Nodes (page) | Open ms | p95 frame ms | Worst frame ms | Long tasks | CLS | Sandboxes | Heap MB | Longest mount task ms |',
    '| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |',
    ...rows.map(
      (row) =>
        `| ${row.surface} | ${row.width} | ${row.nodes} | ${row.pageNodes} | ${fixed(row.openMs)} | ${fixed(row.p95FrameMs)} | ${fixed(row.worstFrameMs)} | ${row.longTasks} | ${fixed(row.cls, 3)} | ${row.sandboxes ?? ''} | ${fixed(row.heapMb)} | ${fixed(row.longestMountTaskMs)} |`,
    ),
  ].join('\n');
  writeFileSync(path.join(output, 'perf-baseline.md'), `${table}\n`);
  writeFileSync(path.join(output, 'perf-baseline.json'), JSON.stringify(rows, null, 2));
});
