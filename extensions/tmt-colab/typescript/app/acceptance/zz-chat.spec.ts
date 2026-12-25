import { execFile } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort, openChat, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
test.afterEach(disposeActiveWorlds);
test.use({ trace: 'off' });
// CELLS: cpu/blocks/load/field, comma-separated. The largest page is 1,840 blocks, so that 200 more fit.
const CELLS = (process.env.ZZ_CELLS ?? [1, 4].flatMap((cpu) => [600, 1840].flatMap((n) => ['quiet/chat', 'burst/chat', 'elsewhere/chat', 'second/chat', 'quiet/page', 'burst/page'].map((x) => `${cpu}/${n}/${x}`))).concat('1/600/burst/chat/profile', '1/1840/burst/chat/profile', '1/1840/quiet/chat/profile').join(',')).split(',');
const EVERY = 90;
const LONG = 9_000;
test('chat', async () => {
  test.setTimeout(3_000_000);
  const out = process.env.ZZ_OUT ?? `${process.env.GITHUB_WORKSPACE}/zz-out`;
  mkdirSync(out, { recursive: true });
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    await world.startAgent('typing-agent');
    const anna = await pairBrowser(world, 'chat-anna', { talk: true });
    const json = (...args: string[]) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as any;
    const { TMT_AGENT: _, ...person } = world.env();
    const command = async (...args: string[]) => { const t = performance.now(); await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env: person }).catch(() => void refused++); return performance.now() - t; };
    const id = (n: number) => `10000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
    let files = 0; let refused = 0;
    const file = (ops: object[]) => { const f = join(world.root, `ops-${files++}.json`); writeFileSync(f, JSON.stringify({ ops })); return f; };
    for (const cell of CELLS) {
      const [cpuText, countText, load, field, round = 'times'] = cell.split('/') as [string, string, string, string, string?];
      const [cpu, count] = [Number(cpuText), Number(countText)];
      const fill = (title: string) => {
        const one = json('page', 'create', '--title', title, '--no-open');
        for (let from = 0; from < count; from += 200)
          json('block', 'batch', one.pageId, '--file', file(Array.from({ length: Math.min(200, count - from) }, (_, n) => ({ op: 'insert', id: id(from + n), type: 'paragraph', text: `Part ${from + n} of a line with a few more words.` }))));
        return one;
      };
      const made = fill(`C ${cell}`);
      // The same work of the agent on a page nobody looks at: what the busy machine alone costs.
      const target = load === 'elsewhere' ? fill(`Other ${cell}`).pageId : made.pageId;
      const page = await anna.context.newPage();
      await page.setViewportSize({ width: 1440, height: 900 });
      const cdp = await anna.context.newCDPSession(page);
      await page.addInitScript(() => {
        const w = window as any;
        w.zz = { keys: [], long: [], gaps: [], commits: 0, on: false };
        Object.defineProperty(window, '__REACT_DEVTOOLS_GLOBAL_HOOK__', { value: { supportsFiber: true, renderers: new Map(), inject: () => 1, onCommitFiberRoot: () => void w.zz.commits++, onCommitFiberUnmount() {}, onPostCommitFiberRoot() {}, checkDCE() {} } });
        // From the press (the browser's own time stamp) to just after the frame that follows it.
        addEventListener('keydown', (e) => { if (!w.zz.on) return; const t = e.timeStamp; const late = performance.now() - t; const c = w.zz.commits; requestAnimationFrame(() => { const m = new MessageChannel(); m.port1.onmessage = () => w.zz.keys.push([Math.round(t), Math.round(performance.now() - t), Math.round(late), w.zz.commits - c]); m.port2.postMessage(0); }); }, true);
        new PerformanceObserver((l) => { for (const e of l.getEntries()) if (w.zz.on) w.zz.long.push([Math.round(e.startTime), Math.round(e.duration)]); }).observe({ type: 'longtask' });
        let last = 0; const tick = (now: number) => { if (w.zz.on && last && now - last > 34) w.zz.gaps.push([Math.round(last), Math.round(now - last)]); last = now; requestAnimationFrame(tick); }; requestAnimationFrame(tick);
      });
      await page.goto(new URL(made.path, `${door.address}/`).href);
      const blocks = page.locator('[data-block-id]');
      await expect(blocks).toHaveCount(count, { timeout: 60_000 });
      await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
      await openChat(page);
      const input = page.getByTestId('chat-panel').getByRole('combobox', { name: 'Message' });
      await expect(input).toBeEditable();
      await page.waitForTimeout(3000);
      await cdp.send('Emulation.setCPUThrottlingRate', { rate: cpu });
      let text: () => Promise<string>;
      if (field === 'chat') { await input.click(); text = async () => (await input.textContent()) ?? ''; }
      else { await blocks.nth(5).click(); await page.keyboard.press('End'); text = async () => (await blocks.nth(5).textContent()) ?? ''; }
      await page.waitForTimeout(1500);
      const was = await text();
      {
        if (round === 'profile') {
          await cdp.send('Profiler.enable'); await cdp.send('Profiler.setSamplingInterval', { interval: 500 }); await cdp.send('Profiler.start');
        }
        await page.evaluate(() => Object.assign((window as any).zz, { keys: [], long: [], gaps: [], on: true }));
        refused = 0;
        const start = performance.now();
        const at = (ms: number) => new Promise((r) => setTimeout(r, Math.max(0, start + ms - performance.now())));
        const took: number[] = []; const writes: Promise<unknown>[] = [];
        const change = (n: number) => writes.push(command('block', 'text', target, id(n), '--find', 'a few more', '--replace', 'some a few more').then((ms) => took.push(ms)));
        const agent = (async () => {
          if (load === 'second') for (let s = 0; s < 8; s++) { await at(500 + s * 1000); change(10 + s); }
          if (load === 'burst' || load === 'elsewhere') {
            for (let n = 0; n < 20; n++) { await at(1000 + n * 100); change(10 + n); }
            await at(5000);
            const base = 100_000;
            writes.push(command('block', 'batch', target, '--file', file(Array.from({ length: 200 }, (_, n) => ({ op: 'insert', id: id(base + n), type: 'paragraph', after: n ? id(base + n - 1) : id(40), text: `Written ${n} by the agent in one batch.` })))));
          }
        })();
        // Keys come at the pace of a person who does not wait for the page.
        const sent: Promise<unknown>[] = []; let typed = '';
        for (let k = 0; k * EVERY < LONG; k++) {
          await at(k * EVERY);
          const key = 'abcdefghijklmnopqrstuvwxyz'[k % 26]!; typed += key;
          sent.push(cdp.send('Input.dispatchKeyEvent', { type: 'keyDown', key, code: `Key${key.toUpperCase()}`, text: key, windowsVirtualKeyCode: key.toUpperCase().charCodeAt(0) }), cdp.send('Input.dispatchKeyEvent', { type: 'keyUp', key, code: `Key${key.toUpperCase()}`, windowsVirtualKeyCode: key.toUpperCase().charCodeAt(0) }));
        }
        await Promise.all([...sent, agent]); await Promise.all(writes);
        await expect.poll(() => page.evaluate(() => (window as any).zz.keys.length), { timeout: 60_000 }).toBe(typed.length);
        const got = await page.evaluate(() => { const z = (window as any).zz; z.on = false; return z; });
        if (round === 'profile') { writeFileSync(`${out}/profile-${cell.replaceAll('/', '-')}.json`, JSON.stringify((await cdp.send('Profiler.stop')).profile)); }
        const s = got.keys.map((k: number[]) => k[1]).sort((a: number, b: number) => a - b);
        const q = (p: number) => s[Math.min(s.length - 1, Math.floor(p * s.length))];
        const gap = Math.max(0, ...got.gaps.map((g: number[]) => g[1])); const long = Math.max(0, ...got.long.map((g: number[]) => g[1]));
        const lost = (await text()).replace(was, '').length < typed.length ? 'LOST KEYS?' : '';
        console.log('CHAT', process.env.ZZ_NAME ?? '-', round, cell, 'median', q(0.5), 'p95', q(0.95), 'worst', s.at(-1), 'standstill', gap, 'longtask', long, 'tasks>50', got.long.length, '| commits per key', (got.keys.reduce((a: number, k: number[]) => a + k[3]!, 0) / s.length).toFixed(1), '| agent command ms', took.length ? Math.round(took.sort((a, b) => a - b)[took.length >> 1]!) : '-', 'max', Math.round(Math.max(0, ...took)), 'refused', refused, lost);
        writeFileSync(`${out}/keys-${round}-${cell.replaceAll('/', '-')}.json`, JSON.stringify({ start: got.keys[0]?.[0], ...got }));
        await page.waitForTimeout(1500);
      }
      await page.close();
    }
  }, undefined, { pageStore: true });
});
