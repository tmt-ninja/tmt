// @ts-nocheck: a measurement on a throwaway branch, never to merge (#9038).
import { execFile } from 'node:child_process';
import { appendFileSync, mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { freePort } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

// How often a return to a page that is written meanwhile reads the whole page again, and what each
// kind of return costs (#9038). The serve combines the updates of one writer after 50 of them.
test.skip(process.env.AGENT !== 'true', 'only when asked for');
test.afterEach(disposeActiveWorlds);
const out = process.env.SPEED_DIR!;
const [CPU, ROUNDS] = [process.env.CPU, process.env.ROUNDS].map(Number);
const SENTENCE = 'A sentence of the plan that somebody wrote and somebody else changed later. '.repeat(40);
/** Changes while the page is hidden, or while it is open just before it is left. */
const KINDS = [
  { hidden: 0, open: 0 },
  { hidden: 1, open: 0 },
  { hidden: 5, open: 0 },
  { hidden: 20, open: 0 },
  { hidden: 0, open: 10 },
];

test('returns to a page that is written meanwhile', async () => {
  test.setTimeout(90 * 60_000);
  mkdirSync(out, { recursive: true });
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const owner = await pairBrowser(world, 'owner');
    const { TMT_AGENT: _, ...person } = world.env();
    const colab = async (...args) =>
      JSON.parse((await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env: person, maxBuffer: 1 << 26 })).stdout);
    const make = async (name, count, size) => {
      const { pageId, path } = await colab('page', 'create', '--title', name, '--no-open');
      const ids = Array.from({ length: count }, () => crypto.randomUUID());
      const ops = ids.map((id, n) => ({ op: 'insert', id, type: 'paragraph', text: n === 1 ? 'Count 0 of the agent' : `${name} ${n}. ${SENTENCE.slice(0, size)}` }));
      // One update holds at most 256 KiB.
      for (let from = 0; from < ops.length; from += 40) {
        const file = join(world.root, `${name}-${from}.json`);
        writeFileSync(file, JSON.stringify(ops.slice(from, from + 40)));
        await colab('block', 'batch', pageId, '--file', file);
      }
      return { name, id: pageId, path, ids };
    };
    const plan = await make('Written', 135, 2100);
    const other = await make('Other', 30, 400);
    let count = 0;
    const write = async (times) => {
      for (let n = 0; n < times; n++, count++)
        await colab('block', 'text', plan.id, plan.ids[1], '--find', `Count ${count} of`, '--replace', `Count ${count + 1} of`);
    };

    const page = await owner.context.newPage();
    page.on('pageerror', (error) => console.log('PAGE ERROR', String(error).slice(0, 300)));
    let wire = { hellos: [], errors: [], bytes: 0 };
    page.on('websocket', (socket) => {
      let own = false;
      socket.on('framesent', ({ payload }) => {
        const frame = typeof payload === 'string' && payload.startsWith('{') && JSON.parse(payload);
        if (frame && frame.type === 'hello' && frame.page === plan.id) {
          own = true;
          wire.hellos.push(frame.cursors.length);
        }
      });
      socket.on('framereceived', ({ payload }) => {
        if (!own) return;
        wire.bytes += payload.length;
        const frame = typeof payload === 'string' && payload.length < 4096 && payload.startsWith('{') && JSON.parse(payload);
        if (frame && frame.type === 'error') wire.errors.push(frame.code);
      });
    });
    await page.addInitScript(() => {
      if (window !== top) return;
      const log = { click: 0, want: '', name: '', count: '', content: 0, fresh: 0, live: 0, still: [], busy: 0 };
      window.speed = log;
      // The decoder: what each command holds, how long the Worker had it, and how long the page's own
      // side then checked the answer.
      log.fold = [];
      const Plain = window.Worker;
      // No private field: the test runner rewrites it to a helper that the page does not have.
      const opened = new WeakMap();
      const of = (worker) => opened.get(worker) ?? opened.set(worker, new Map()).get(worker);
      window.Worker = class extends Plain {
        postMessage(data, ...more) {
          if (data?.command) {
            const { command, prefix } = data;
            const one = { type: command.type, sent: performance.now(), worker: 0, check: 0, checkpoints: prefix?.checkpoints.length ?? 0, baseline: !!prefix?.baseline, updates: (command.updates?.length ?? 0) + (command.own?.length ?? 0) };
            of(this).set(data.id, one);
            log.fold.push(one);
          }
          return super.postMessage(data, ...more);
        }
        set onmessage(run) {
          super.onmessage = (event) => {
            const from = performance.now();
            const one = of(this).get(event.data?.id);
            run.call(this, event);
            if (one) Object.assign(one, { worker: from - one.sent, check: performance.now() - from });
          };
        }
      };
      addEventListener('pointerdown', (event) => (log.click = event.timeStamp), true);
      let before = performance.now();
      const read = (now) => {
        if (now - before > 50) log.still.push([before, now - before]);
        before = now;
        if (log.click && document.querySelector('[data-document-tab][aria-selected="true"]')?.getAttribute('data-document-tab') === log.want) {
          const [first, second] = document.querySelectorAll('[data-block-id]');
          if (first?.textContent.includes(log.name)) {
            log.content ||= now;
            if (!log.count || second?.textContent.includes(log.count)) log.fresh ||= now;
            if (log.fresh && document.querySelector('.status.live')) log.live ||= now;
          }
        }
        requestAnimationFrame(read);
      };
      requestAnimationFrame(read);
    });
    await page.setViewportSize({ width: 1920, height: 1000 });
    const cdp = await owner.context.newCDPSession(page);
    await cdp.send('Performance.enable');
    const url = new URL(plan.path, door.origin);
    url.searchParams.set('tabs', `-,${other.id}`);
    await page.goto(url.href);
    await expect(page.locator('[data-block-id]').first()).toContainText('Written 0', { timeout: 60_000 });
    await page.waitForTimeout(2000);
    await cdp.send('Emulation.setCPUThrottlingRate', { rate: CPU });
    const go = async (to) => {
      await page.evaluate((want) => Object.assign(window.speed, { click: 0, content: 0, fresh: 0, live: 0, still: [], fold: [], ...want }), {
        want: to.id, name: `${to.name} 0`, count: to === plan ? `Count ${count} of` : '',
      });
      await page.locator(`[data-document-tab="${to.id}"]`).click({ timeout: 60_000 });
      await page.waitForFunction(() => {
        const { live, still } = window.speed;
        return live && performance.now() - Math.max(live, ...still.map(([at, took]) => at + took)) > 1000;
      }, undefined, { timeout: 60_000, polling: 100 });
      return page.evaluate(() => {
        const { click, content, fresh, live, still, fold } = window.speed;
        const sum = (key) => Math.round(fold.reduce((n, one) => n + one[key], 0));
        const since = (t) => Math.round(t - click);
        return { content: since(content), fresh: since(fresh), live: since(live), steps: fold.reduce((n, one) => n + 1 + one.checkpoints + (one.baseline ? 1 : 0), 0), worker: sum('worker'), check: sum('check'), fold: fold.map((one) => ({ ...one, sent: since(one.sent), worker: Math.round(one.worker), check: Math.round(one.check * 10) / 10 })), gap: Math.round(Math.max(0, ...still.map(([, took]) => took))) };
      });
    };
    const results = [];
    // Round 0 is not counted: it warms up.
    for (let round = 0; round <= ROUNDS; round++)
      for (const kind of KINDS) {
        await write(kind.open);
        if (kind.open) await expect(page.locator(`[data-block-id="${plan.ids[1]}"]`)).toContainText(`Count ${count} of`, { timeout: 60_000 });
        await go(other);
        await write(kind.hidden);
        wire = { hellos: [], errors: [], bytes: 0 };
        const times = await go(plan);
        const { metrics } = await cdp.send('Performance.getMetrics');
        const heap = Math.round(metrics.find((one) => one.name === 'JSHeapUsedSize').value / (1 << 20));
        // Whole: a connection of this return named no position, so the serve sent everything.
        if (round) results.push({ round, ...kind, count, ...times, ...wire, whole: wire.hellos.includes(0), heap });
        writeFileSync(join(out, 'agent.json'), JSON.stringify(results));
      }
    const at = (values, part) => (values.length ? [...values].sort((a, b) => a - b)[Math.max(0, Math.ceil(values.length * part) - 1)] : '-');
    const rows = ['| Changes hidden | Changes open | Return | n | Content | Newest change | Live | Longest frame gap | Decoder steps | Worker | Check of its answers | KB from the serve | Refused with |', '| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |'];
    for (const kind of KINDS)
      for (const whole of [false, true]) {
        const own = results.filter((one) => one.hidden === kind.hidden && one.open === kind.open && one.whole === whole);
        const cell = (key) => `${at(own.map((one) => one[key]), 0.5)} / ${at(own.map((one) => one[key]), 0.95)}`;
        rows.push(`| ${kind.hidden} | ${kind.open} | ${whole ? 'everything again' : 'only what changed'} | ${own.length} | ${['content', 'fresh', 'live', 'gap', 'steps', 'worker', 'check'].map(cell).join(' | ')} | ${own.length ? Math.round(at(own.map((one) => one.bytes), 0.5) / 1024) : '-'} | ${[...new Set(own.flatMap((one) => one.errors))].join(', ')} |`);
      }
    const summary = `Returns to a page that is written meanwhile, CPU ${CPU}x, median / 95% in ms\n\n${rows.join('\n')}\n`;
    writeFileSync(join(out, 'agent.md'), summary);
    console.log(summary);
    if (process.env.GITHUB_STEP_SUMMARY) appendFileSync(process.env.GITHUB_STEP_SUMMARY, summary);
    expect(results).toHaveLength(ROUNDS * KINDS.length);
  });
});
