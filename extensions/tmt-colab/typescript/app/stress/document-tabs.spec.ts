import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from '../acceptance/harness/browser.js';
import { createPage, freePort, run } from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';

/**
 * Tab switching with 20 document tabs open, half pages of blocks and half HTML pages (#7522).
 * Targets: content visible within 100 ms (blocks) or 300 ms (HTML) in 95% of switches, live again
 * within 800 ms, no task over 50 ms, at most 3 MB per sleeping tab, and memory back within 1 s of
 * closing. Timing is evidence for a PR, never a CI assertion, so this runs only when
 * COLAB_PERF_DIR names where the result goes.
 */
const output = process.env.COLAB_PERF_DIR;
test.skip(!output, 'Set COLAB_PERF_DIR to measure');
test.afterEach(disposeActiveWorlds);

const TABS = 20;
const SWITCHES = 60;
const kinds = ['blocks', 'html'] as const;
type Kind = (typeof kinds)[number];
const mark = (n: number) => `tab-mark-${n}-end`;

/** In every frame, page content's included: log when a mark is first drawn, in epoch time. */
function watchMarks() {
  let shown = '';
  const now = () => performance.timeOrigin + performance.now();
  const look = () => {
    // The bar and menus never hold a mark, so the first match is the page's own text.
    const found = document.evaluate(
      '//*[not(self::script)]/text()[contains(., "tab-mark-")]',
      document,
      null,
      XPathResult.FIRST_ORDERED_NODE_TYPE,
      null,
    ).singleNodeValue;
    const text = found?.textContent?.match(/tab-mark-\d+-end/)?.[0] ?? '';
    const box = found?.parentElement?.getBoundingClientRect();
    const drawn = box && box.height > 0 ? text : '';
    if (drawn !== shown) {
      shown = drawn;
      // The frame after the one that drew it: the text is on screen by then.
      if (drawn) requestAnimationFrame(() => console.log(`tab-speed drawn ${drawn} ${now()}`));
    }
    requestAnimationFrame(look);
  };
  requestAnimationFrame(look);
  if (window !== window.top) return;
  addEventListener(
    'click',
    (event) => console.log(`tab-speed click - ${performance.timeOrigin + event.timeStamp}`),
    true,
  );
  let live = false;
  const status = () => {
    const next = document.querySelector('.status.live') !== null;
    if (next !== live) console.log(`tab-speed ${next ? 'live' : 'away'} - ${now()}`);
    live = next;
    requestAnimationFrame(status);
  };
  requestAnimationFrame(status);
  new PerformanceObserver((list) => {
    for (const task of list.getEntries())
      console.log(`tab-speed task ${task.duration} ${performance.timeOrigin + task.startTime}`);
  }).observe({ type: 'longtask' });
}

async function heapMb(page: Page) {
  const session = await page.context().newCDPSession(page);
  await session.send('HeapProfiler.collectGarbage');
  const { usedSize } = await session.send('Runtime.getHeapUsage');
  await session.detach();
  return usedSize / 1024 / 1024;
}
const p95 = (values: number[]) =>
  [...values].sort((a, b) => a - b)[Math.ceil(values.length * 0.95) - 1]!;
const median = (values: number[]) =>
  [...values].sort((a, b) => a - b)[Math.floor(values.length / 2)]!;

test('switching between 20 document tabs', async () => {
  test.setTimeout(300_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const browser = await pairBrowser(world, 'tab-speed');
    const pages = Array.from({ length: TABS }, (_, n) => {
      const kind = kinds[n % 2]!;
      const title = `Speed ${kind} ${n}`;
      const lines = Array.from({ length: 40 }, (_, line) => `Line ${line} of page ${n}.`);
      if (kind === 'html')
        return {
          kind,
          ...createPage(
            world,
            title,
            `<h1>${mark(n)}</h1>${lines.map((line) => `<p>${line}</p>`).join('')}`,
          ),
        };
      const created = JSON.parse(
        run(world, world.binaries.colab, [
          'page',
          'create',
          '--title',
          title,
          '--no-open',
          '--json',
        ]),
      ) as { pageId: string; path: string };
      run(
        world,
        world.binaries.colab,
        ['block', 'batch', created.pageId, '--file', '-'],
        JSON.stringify(
          [mark(n), ...lines].map((text) => ({
            op: 'insert',
            type: 'paragraph',
            text,
            id: crypto.randomUUID(),
          })),
        ),
      );
      return { kind, ...created };
    });

    const page = await browser.context.newPage();
    const log: { what: string; detail: string; at: number }[] = [];
    page.on('console', (message) => {
      const [tag, what, detail, at] = message.text().split(' ');
      if (tag === 'tab-speed') log.push({ what: what!, detail: detail!, at: Number(at) });
    });
    await page.addInitScript(watchMarks);
    await page.setViewportSize({ width: 1440, height: 900 });
    const url = new URL(pages[0]!.path, `${door.address}/`);
    url.searchParams.set('tabs', ['-', ...pages.slice(1).map((entry) => entry.pageId)].join(','));
    await page.goto(url.href);
    const strip = page.getByRole('tablist', { name: 'Open pages' });
    await expect(page.locator('.status.live')).toHaveCount(1);
    await expect.poll(() => log.some((entry) => entry.detail === mark(0))).toBe(true);
    const heapFirst = await heapMb(page);

    // The tabs in the strip, in turn: each switch waits for its page and its connection.
    const drawn = await strip
      .locator('[data-document-tab]')
      .evaluateAll((tabs) => tabs.map((tab) => (tab as HTMLElement).dataset.documentTab!));
    expect(drawn.length).toBeGreaterThan(3);
    const samples: {
      kind: Kind;
      visit: 'first' | 'again';
      contentMs: number;
      liveMs: number;
      longestTaskMs: number;
    }[] = [];
    const seen = new Set([drawn[0]]);
    const heapByTurn: { turn: number; mb: number }[] = [];
    const from = log.length;
    for (let turn = 1; turn <= SWITCHES; turn += 1) {
      const id = drawn[turn % drawn.length]!;
      const n = pages.findIndex((entry) => entry.pageId === id);
      const start = log.length;
      await strip.locator(`[data-document-tab="${id}"]`).click();
      const after = (what: string, detail?: string) => {
        const click = log.slice(start).find((entry) => entry.what === 'click');
        const hit = log
          .slice(start)
          .find((entry) => entry.what === what && (!detail || entry.detail === detail));
        return click && hit ? hit.at - click.at : undefined;
      };
      await expect.poll(() => after('drawn', mark(n)), { intervals: [20] }).toBeDefined();
      // The page left closes its connection first, so this is the new page's own.
      await expect.poll(() => after('live'), { intervals: [20] }).toBeDefined();
      samples.push({
        kind: pages[n]!.kind,
        visit: seen.has(id) ? 'again' : 'first',
        contentMs: after('drawn', mark(n))!,
        liveMs: after('live')!,
        longestTaskMs: Math.max(
          0,
          ...log
            .slice(start)
            .filter((entry) => entry.what === 'task')
            .map((entry) => Number(entry.detail)),
        ),
      });
      seen.add(id);
      // Growth per round of the same tabs is a leak; growth in the first round alone is loading.
      if (turn % (drawn.length * 2) === 0) heapByTurn.push({ turn, mb: await heapMb(page) });
    }
    expect(log.length).toBeGreaterThan(from);
    const heapVisited = await heapMb(page);

    // Close every other tab, then give the page the second the target allows.
    await page.getByRole('button', { name: /^\d+ more/ }).click();
    await page.getByRole('button', { name: 'Close others' }).click();
    await expect(strip).toHaveCount(0);
    await page.waitForTimeout(1_000);
    const heapClosed = await heapMb(page);

    const table = kinds.flatMap((kind) =>
      (['first', 'again'] as const).map((visit) => {
        const rows = samples.filter((entry) => entry.kind === kind && entry.visit === visit);
        const of = (key: 'contentMs' | 'liveMs') => rows.map((entry) => entry[key]);
        return {
          kind,
          visit,
          switches: rows.length,
          contentMedianMs: Math.round(median(of('contentMs'))),
          contentP95Ms: Math.round(p95(of('contentMs'))),
          liveMedianMs: Math.round(median(of('liveMs'))),
          liveP95Ms: Math.round(p95(of('liveMs'))),
          longestTaskMs: Math.round(Math.max(...rows.map((entry) => entry.longestTaskMs))),
        };
      }),
    );
    const heap = { heapFirst, heapByTurn, heapVisited, heapClosed, visited: seen.size };
    mkdirSync(output!, { recursive: true });
    writeFileSync(
      path.join(output!, 'document-tabs.json'),
      JSON.stringify({ table, heap, samples }, null, 2),
    );
    console.table(table);
    console.log(JSON.stringify(heap));
  });
});
