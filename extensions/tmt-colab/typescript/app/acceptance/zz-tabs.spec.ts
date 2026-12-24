import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type CDPSession, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { gzipSync } from 'node:zlib';
const startTrace = (cdp: CDPSession) =>
  cdp.send('Tracing.start', {
    transferMode: 'ReturnAsStream',
    traceConfig: {
      includedCategories: [
        'blink.user_timing',
        'disabled-by-default-devtools.screenshot',
        ...(process.env.DETAIL === 'yes'
          ? [
              'devtools.timeline',
              'disabled-by-default-devtools.timeline',
              'disabled-by-default-v8.cpu_profiler',
              'v8',
              'blink',
              'loading',
            ]
          : []),
      ],
    },
  });
async function stopTrace(cdp: CDPSession) {
  const done = new Promise<{ stream?: string; dataLossOccurred: boolean }>((resolve) =>
    cdp.once('Tracing.tracingComplete', resolve),
  );
  await cdp.send('Tracing.end');
  const { stream: handle, dataLossOccurred } = await done;
  if (!handle || dataLossOccurred) throw new Error('Incomplete Chromium trace');
  const parts = [];
  for (;;) {
    const { data, base64Encoded, eof } = await cdp.send('IO.read', { handle, size: 1 << 20 });
    parts.push(base64Encoded ? Buffer.from(data, 'base64') : Buffer.from(data));
    if (eof) break;
  }
  await cdp.send('IO.close', { handle });
  return Buffer.concat(parts);
}

const output = process.env.COLAB_PERF_DIR;
test.skip(!output, 'Set COLAB_PERF_DIR to measure');
test.afterEach(disposeActiveWorlds);

const COUNTS = (process.env.COLAB_TABS ?? '2,4,8').split(',').map(Number);

const ROUNDS = 2;

type Op = Record<string, unknown>;

/** A page as people have them: mostly text, with tables, code, charts, diagrams and mockups. */
function large(n: number, BLOCKS: number) {
  const first = crypto.randomUUID();
  const ops: Op[] = [];
  const add = (type: string, text?: string, props?: object, id: string = crypto.randomUUID()) => {
    ops.push({ op: 'insert', id, type, ...(text ? { text } : {}), ...(props ? { props } : {}) });
    return id;
  };
  add('paragraph', `First words of page ${n}`, undefined, first);
  for (let i = 1; ops.length < BLOCKS; i += 1) {
    if (i % 60 === 7)
      add('chart', undefined, {
        kind: 'bar',
        title: `Chart ${i}`,
        categories: ['Mon', 'Tue', 'Wed'],
        series: [{ name: 'Runs', values: [i, 40, 90] }],
      });
    else if (i % 120 === 31)
      add('diagram', `flowchart LR\n  A${i}[Plan] --> B${i}[Build] --> C${i}[Ship]`);
    else if (i % 120 === 61)
      add('mockup', undefined, {
        system: 'tmt-gui',
        markup: `<tmt-ui-card heading="Card ${i}"></tmt-ui-card>`,
      });
    else if (i % 40 === 11) {
      const table = add('table', undefined, {
        columns: [
          { id: 'a', name: 'Item' },
          { id: 'b', name: 'State' },
        ],
      });
      for (let row = 0; row < 6; row += 1)
        ops.push({
          op: 'table',
          id: table,
          action: 'add-row',
          row: crypto.randomUUID(),
          cells: { a: `Row ${row} of ${i}`, b: 'open' },
        });
    } else if (i % 25 === 3)
      add('code', `const value${i} = ${i};\nreturn value${i};`, { language: 'ts' });
    else if (i % 12 === 0) add('heading', `Part ${i} of page ${n}`, { level: 2 });
    else if (i % 5 === 0) add('todo', `Task ${i}`, { checked: i % 2 === 0 });
    else if (i % 4 === 0) add('list', `Point ${i} with **bold** words`);
    else add('paragraph', `Line ${i} of page ${n}. ${'Some words to read, 也有中文. '.repeat(6)}`);
  }
  return { first, ops };
}

interface Reading {
  shown?: number;
  live?: number;
  /** Each time that no frame came for more than 50 ms: when it began and how long it was. */
  still: [number, number][];
}
type Watched = Window & { tabSwitch: Reading & { at: number; start(block: string): void } };

/** Reads one known block for each frame; it looks at nothing else, so that it costs little. */
function watch() {
  const own = window as unknown as Watched;
  if (own !== own.top) return;
  let block = '';
  let last = performance.now();
  own.tabSwitch = {
    at: 0,
    still: [],
    start(id) {
      block = id;
      this.at = 0;
      this.still = [];
      delete this.shown;
      delete this.live;
    },
  };
  addEventListener(
    'pointerdown',
    (event) => {
      if (!own.tabSwitch.at) {
        own.tabSwitch.at = event.timeStamp;
        performance.mark('switch-press', { startTime: event.timeStamp });
      }
    },
    true,
  );
  const frame = (now: number) => {
    const seen = own.tabSwitch;
    if (seen.at) {
      if (now - last > 50) seen.still.push([Math.max(last, seen.at) - seen.at, now - last]);
      const box = document.querySelector(`[data-block-id="${block}"]`)?.getBoundingClientRect();
      if (seen.shown === undefined && box && box.height > 0) {
        seen.shown = now - seen.at;
        performance.mark('words', { startTime: now });
        performance.mark('words-observed');
      }
      if (seen.shown !== undefined && document.querySelector('.status.live'))
        if (seen.live === undefined) {
          seen.live = now - seen.at;
          performance.mark('live', { startTime: now });
          performance.mark('live-observed');
        }
    }
    last = now;
    requestAnimationFrame(frame);
  };
  requestAnimationFrame(frame);
}

const tab = (page: Page, id: string) => page.locator(`[data-document-tab="${id}"]`);
const block = (page: Page, id: string) => page.locator(`[data-block-id="${id}"]`);
const middle = (values: number[]) =>
  [...values].sort((a, b) => a - b)[Math.floor(values.length / 2)]!;

for (const BLOCKS of [600, 30])
  for (const SLOWER of [1, 4])
    for (const count of COUNTS)
      test(`switch between ${count} large tabs ${BLOCKS} ${SLOWER}x`, async () => {
        test.setTimeout(600_000);
        await withWorld(async (world) => {
          const door = await startDoor(world, await freePort());
          const browser = await pairBrowser(world, 'tab-switch');
          const colab = (args: string[], input?: string) =>
            run(world, world.binaries.colab, args, input);
          const pages = Array.from({ length: count }, (_, n) => {
            const { pageId, path: address } = JSON.parse(
              colab(['page', 'create', '--title', `Large ${n}`, '--no-open', '--json']),
            ) as { pageId: string; path: string };
            const made = large(n, BLOCKS);
            for (let from = 0; from < made.ops.length; from += 250)
              colab(
                ['block', 'batch', pageId, '--file', '-'],
                JSON.stringify(made.ops.slice(from, from + 250)),
              );
            return { ...made, pageId, address };
          });
          const a = pages[0]!;

          const page = await browser.context.newPage();
          // A step that cannot work ends here, not with the whole test.
          page.setDefaultTimeout(30_000);
          await page.addInitScript(watch);
          await page.setViewportSize({ width: 1920, height: 1000 });
          const url = new URL(a.address, `${door.address}/`);
          url.searchParams.set(
            'tabs',
            ['-', ...pages.slice(1).map((entry) => entry.pageId)].join(','),
          );
          await page.goto(url.href);
          await expect(page.locator('.status.live')).toHaveCount(1);
          await expect(block(page, a.first)).toBeVisible();
          const cdp = await page.context().newCDPSession(page);
          await cdp.send('Emulation.setCPUThrottlingRate', { rate: SLOWER });

          const samples: (Reading & {
            trace: boolean;
            visit: string;
            settled: number;
            stillMs: number;
          })[] = [];
          for (let round = 0; round <= ROUNDS; round += 1)
            for (let turn = 1; turn <= count; turn += 1) {
              const trace = round === 2 && turn <= 3;
              if (trace) await startTrace(cdp);
              const to = pages[turn % count]!;
              await page.evaluate(
                (id) => (window as unknown as Watched).tabSwitch.start(id),
                to.first,
              );
              await tab(page, to.pageId).click();
              const read = () =>
                page.evaluate(() => {
                  const { at, shown, live, still } = (window as unknown as Watched).tabSwitch;
                  return { shown, live, still, quiet: performance.now() - at };
                });
              // It is over when the page is live and a whole second had no long gap.
              let now = await read();
              await expect
                .poll(
                  async () => {
                    now = await read();
                    const end = Math.max(
                      now.live ?? Infinity,
                      ...now.still.map(([at, ms]) => at + ms),
                    );
                    return now.quiet - end;
                  },
                  { timeout: 60_000, intervals: [250] },
                )
                .toBeGreaterThan(1_000);
              if (trace)
                writeFileSync(
                  path.join(output!, `trace-${BLOCKS}-${SLOWER}-${turn}.json.gz`),
                  gzipSync(await stopTrace(cdp)),
                );
              samples.push({
                trace,
                visit: round === 0 && turn < count ? 'first' : 'again',
                shown: now.shown,
                live: now.live,
                still: now.still,
                settled: Math.max(now.live!, ...now.still.map(([at, ms]) => at + ms)),
                stillMs: now.still.reduce((sum, [, ms]) => sum + ms, 0),
              });
            }
          const table = ['first', 'again'].map((visit) => {
            const rows = samples.filter((row) => row.visit === visit);
            const of = (value: (row: (typeof rows)[number]) => number) => {
              const all = rows.map(value);
              return `${Math.round(middle(all))} / ${Math.round(Math.max(...all))}`;
            };
            return {
              tabs: count,
              visit,
              switches: rows.length,
              shown: of((row) => row.shown!),
              live: of((row) => row.live!),
              'longest still': of((row) => Math.max(0, ...row.still.map(([, ms]) => ms))),
              'still in all': of((row) => row.stillMs),
              settled: of((row) => row.settled),
            };
          });
          console.table(table);
          mkdirSync(output!, { recursive: true });
          writeFileSync(
            path.join(output!, `tab-switch-${count}-${BLOCKS}-${SLOWER}.json`),
            JSON.stringify({ count, blocks: BLOCKS, slower: SLOWER, table, samples }, null, 2),
          );
        });
      });
