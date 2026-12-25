// @ts-nocheck
import { expect, test } from '@playwright/test';
import { appendFileSync, mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { execFileSync } from 'node:child_process';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { startDoor, pairBrowser } from './harness/browser.js';
import { freePort } from './harness/ask.js';
test.afterEach(disposeActiveWorlds);
const out = process.env.SPEED_DIR;
const ROUNDS = Number(process.env.ROUNDS ?? 10);
const WORDS = 'The project has a long list of people who review these notes every week. '.repeat(4);
test('what is under the marked tab', async () => {
  test.setTimeout(3_000_000);
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const { TMT_AGENT: _, ...person } = world.env();
    const cli = (...args) =>
      JSON.parse(
        execFileSync(world.binaries.colab, [...args, '--json'], {
          env: person,
          encoding: 'utf8',
          maxBuffer: 1 << 28,
        }),
      );
    const make = (name, count) => {
      const p = cli('page', 'create', '--title', name, '--no-open', '--structured');
      const ids = Array.from({ length: count }, () => crypto.randomUUID());
      for (let from = 0; from < count; from += 100) {
        const file = join(world.root, name + from + '.json');
        writeFileSync(
          file,
          JSON.stringify(
            ids.slice(from, from + 100).map((id, n) => ({
              op: 'insert',
              id,
              type: 'paragraph',
              text: `${name} ${from + n}. ${WORDS}`,
            })),
          ),
        );
        cli('block', 'batch', p.pageId, '--file', file);
      }
      return { id: p.pageId, path: p.path, name };
    };
    const size = Number(process.env.TABS);
    const a = make('LargeA', size);
    const b = make('LargeB', size);
    for (const cpu of [Number(process.env.CPU)]) {
      // A device holds a limited number of page sessions: each cell has its own.
      const owner = await pairBrowser(world, `owner-${size}-${cpu}`, { talk: true });
      for (let round = 0; round <= ROUNDS + 2; round++) {
        // Round 0 takes pictures and does not count.
        const page = await owner.context.newPage();
        await page.setViewportSize({ width: 1440, height: 900 });
        await page.addInitScript((source) => {
          const names = new RegExp(source);
          if (window !== top) return;
          window.shifts = [];
          new PerformanceObserver((list) => {
            for (const e of list.getEntries())
              window.shifts.push([e.startTime, e.value, e.hadRecentInput]);
          }).observe({ type: 'layout-shift', buffered: true });
          window.seen = [];
          window.pressed = 0;
          addEventListener(
            'pointerdown',
            () => {
              window.pressed ||= performance.now();
            },
            true,
          );
          let last = '';
          requestAnimationFrame(function read(now) {
            const tab = document.querySelector(
              '[data-document-tab][aria-selected="true"],[data-document-tab] [aria-selected="true"]',
            );
            const block = document.querySelector('[data-block-id]');
            const state = [
              tab?.textContent?.match(names)?.[0] ?? '-',
              block?.textContent?.match(names)?.[0] ?? (block ? 'empty' : 'none'),
              document.querySelector('.page-mobile-title')?.textContent?.match(names)?.[0] ?? '-',
              document.querySelector('[data-page-frame]') ? 'spinner' : '',
              document.querySelectorAll('.tmt-ui-document-tabs [aria-busy="true"]').length
                ? 'tab-busy'
                : '',
              document.querySelectorAll('[data-block-id]').length,
              document.scrollingElement?.scrollHeight ?? 0,
            ];
            if (String(state) !== last) {
              last = String(state);
              window.seen.push([performance.now(), ...state]);
            }
            requestAnimationFrame(read);
          });
        }, '(Small|Large)[AB]');
        const cdp = await owner.context.newCDPSession(page);
        const browserTrace = await owner.context.browser().newBrowserCDPSession();
        const url = new URL(a.path, door.origin);
        url.searchParams.set('tabs', '-,' + b.id);
        const drawn = (d) =>
          page.waitForFunction(
            (n) =>
              document.querySelector('[data-block-id]')?.textContent?.startsWith(n + ' 0.') &&
              !document.querySelector('[data-page-frame]'),
            d.name,
            { timeout: 90_000, polling: 'raf' },
          );
        const ready = async (d) => {
          await drawn(d);
          await expect(page.locator('.page-connection .status-label')).toHaveText('Live', {
            timeout: 60_000,
          });
          await page.waitForFunction(() => performance.now() - window.seen.at(-1)[0] > 700, null, {
            timeout: 60_000,
          });
        };
        await page.goto(url.href);
        await ready(a).catch(async (error) => {
          await page.screenshot({ path: join(out, `failed-${size}-${cpu}-${round}.png`) });
          throw error;
        });
        await cdp.send('Emulation.setCPUThrottlingRate', { rate: cpu });
        const record = async (kind, act, end) => {
          const shots = [];
          const take = async (f) => {
            shots.push([f.metadata.timestamp * 1000, f.data]);
            await cdp.send('Page.screencastFrameAck', { sessionId: f.sessionId }).catch(() => {});
          };
          if (round === 0) {
            cdp.on('Page.screencastFrame', take);
            await cdp.send('Page.startScreencast', {
              format: 'jpeg',
              quality: 60,
              maxWidth: 960,
              maxHeight: 600,
            });
          }
          await page.evaluate(() => {
            window.pressed = 0;
            window.seen = [window.seen.at(-1)];
            window.shifts = [];
          });
          await act();
          await ready(end);
          const r = await page.evaluate(() => ({
            origin: performance.timeOrigin,
            pressed: window.pressed,
            seen: window.seen,
            shifts: window.shifts,
          }));
          const at = (t) => Math.round(t - r.pressed);
          appendFileSync(
            join(out, 'oldpage.jsonl'),
            JSON.stringify({
              size,
              cpu,
              round,
              kind,
              seen: r.seen.map(([t, ...s]) => [at(t), ...s]),
              shifts: r.shifts.map(([t, v, i]) => [at(t), +v.toFixed(4), i]),
            }) + '\n',
          );
          if (round === 0) {
            await cdp.send('Page.stopScreencast');
            cdp.off('Page.screencastFrame', take);
            const dir = join(out, 'frames', `${size}-${cpu}x-${kind}`);
            mkdirSync(dir, { recursive: true });
            for (const [t, data] of shots)
              writeFileSync(
                join(dir, String(Math.round(t - r.origin - r.pressed)).padStart(6, '0') + '.jpg'),
                Buffer.from(data, 'base64'),
              );
          }
        };
        const tab = (d) => page.locator(`[data-document-tab="${d.id}"]`);
        // Rounds after the counted ones are traced and do not count either.
        const traced = async (name, act) => {
          if (round <= ROUNDS) return act();
          await browserTrace.send('Tracing.start', {
            transferMode: 'ReturnAsStream',
            traceConfig: {
              includedCategories: [
                'toplevel',
                'devtools.timeline',
                'disabled-by-default-v8.cpu_profiler',
                'disabled-by-default-devtools.timeline',
                'disabled-by-default-devtools.timeline.stack',
                'v8.execute',
                'blink.user_timing',
                'devtools.timeline.frame',
              ],
            },
          });
          await act();
          const done = new Promise((resolve) =>
            browserTrace.once('Tracing.tracingComplete', resolve),
          );
          await browserTrace.send('Tracing.end');
          const { stream } = await done;
          for (;;) {
            const part = await browserTrace.send('IO.read', { handle: stream, size: 1 << 20 });
            appendFileSync(
              join(out, `trace-${name}-${round}.json`),
              part.base64Encoded ? Buffer.from(part.data, 'base64') : part.data,
            );
            if (part.eof) break;
          }
        };
        const place = () =>
          page.evaluate(() => {
            for (let at = document.querySelector('[data-block-id]'); at; at = at.parentElement)
              if (at.scrollTop > 0) return Math.round(at.scrollTop);
            return Math.round(document.scrollingElement.scrollTop);
          });
        await traced('first', () => record('first', () => tab(b).click(), b));
        await traced('return', () => record('return', () => tab(a).click(), a));
        // The same with a page that was left in its middle.
        await page.evaluate(() => {
          const blocks = document.querySelectorAll('[data-block-id]');
          blocks[Math.floor(blocks.length / 2)].scrollIntoView({ block: 'center' });
        });
        await page.waitForTimeout(700);
        const left = await place();
        await record('return-b', () => tab(b).click(), b);
        await traced('return-middle', () => record('return-middle', () => tab(a).click(), a));
        appendFileSync(
          join(out, 'place.jsonl'),
          JSON.stringify({ round, left, found: await place() }) + '\n',
        );
        await page.close();
      }
    }
  });
});
