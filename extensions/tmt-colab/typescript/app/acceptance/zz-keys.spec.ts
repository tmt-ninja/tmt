import { mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { expect, test } from '@playwright/test';
import { pairBrowser, startDoor } from './harness/browser.js';
import { freePort, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
test.afterEach(disposeActiveWorlds);
test.use({ trace: 'off' });
const KEYS = 12;
test('keys', async () => {
  test.setTimeout(900_000);
  const out = `${process.env.GITHUB_WORKSPACE}/zz-out`;
  mkdirSync(out, { recursive: true });
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    const anna = await pairBrowser(world, 'keys-anna');
    const json = (...args: string[]) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'])) as any;
    const made: Record<number, any> = {};
    for (const count of [200, 1000, 2000]) {
      const page = json('page', 'create', '--title', `K${count}`, '--no-open');
      for (let from = 0; from < count; from += 200) {
        const file = join(world.root, `k-${count}-${from}.json`);
        writeFileSync(file, JSON.stringify({ ops: Array.from({ length: Math.min(200, count - from) }, (_, n) => ({ op: 'insert', id: `10000000-0000-4000-8000-${String(from + n).padStart(12, '0')}`, type: 'paragraph', text: `Part ${from + n} of a line with a few more words.` })) }));
        json('block', 'batch', page.pageId, '--file', file);
      }
      made[count] = page;
    }
    for (const cpu of [1, 4]) for (const count of [200, 1000, 2000]) {
      const page = await anna.context.newPage();
      await page.setViewportSize({ width: 1440, height: 900 });
      const cdp = await anna.context.newCDPSession(page);
      await page.addInitScript(() => {
        // What React draws: components whose props object is new, for each commit.
        const w = window as any;
        w.zz = { commits: [] as any[], keys: [] as number[] };
        const name = (f: any) => { let t = f.type; while (t && typeof t === 'object') t = t.type ?? t.render; return typeof t === 'function' ? Function.prototype.toString.call(t).slice(0, 160) : undefined; };
        const visit = (root: any) => {
          const drawn: Record<string, number> = {}; let fibers = 0;
          const walk = (f: any) => {
            for (let n = f; n; n = n.sibling) {
              fibers++;
              const old = n.alternate;
              // PerformedWork is flag 1: this component's function ran in this commit.
              if ((n.flags & 1) && [0, 1, 11, 14, 15].includes(n.tag)) { const k = name(n) ?? `tag${n.tag}`; drawn[k] = (drawn[k] ?? 0) + 1; }
              if (n.child && (!old || n.child !== old.child)) walk(n.child);
            }
          };
          walk(root.current);
          w.zz.commits.push({ at: Math.round(performance.now()), fibers, drawn });
        };
        Object.defineProperty(window, '__REACT_DEVTOOLS_GLOBAL_HOOK__', { value: { supportsFiber: true, renderers: new Map(), inject: () => 1, onCommitFiberRoot: (_: number, r: any) => { if (w.zz.on) visit(r); }, onCommitFiberUnmount() {}, onPostCommitFiberRoot() {}, checkDCE() {} } });
        // A key's delay: from the event to the frame after it.
        addEventListener('keydown', (e) => { const t = e.timeStamp; requestAnimationFrame(() => { const c = new MessageChannel(); c.port1.onmessage = () => w.zz.keys.push(Math.round(performance.now() - t)); c.port2.postMessage(0); }); }, true);
      });
      await page.goto(new URL(made[count].path, `${door.address}/`).href);
      const blocks = page.locator('[data-block-id]');
      await expect(blocks).toHaveCount(count, { timeout: 60_000 });
      await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
      await page.waitForTimeout(3000);
      await cdp.send('Emulation.setCPUThrottlingRate', { rate: cpu });
      await blocks.nth(5).click();
      await page.keyboard.press('End');
      await page.waitForTimeout(1500);
      const metrics = async () => Object.fromEntries((await cdp.send('Performance.getMetrics')).metrics.map((m) => [m.name, m.value]));
      const type = async () => { for (let i = 0; i < KEYS; i++) { await page.keyboard.type('abcdefghijkl'[i]!); await page.waitForTimeout(700); } };
      await cdp.send('Performance.enable');
      // 1: times alone.
      const before = await metrics();
      await page.evaluate(() => { (window as any).zz.keys = []; });
      await type();
      const after = await metrics();
      const keys: number[] = await page.evaluate(() => (window as any).zz.keys);
      const d = (k: string) => Math.round(((after[k]! - before[k]!) * 1000) / KEYS);
      const s = [...keys].sort((a, b) => a - b);
      console.log('KEYS', cpu, count, 'median', s[s.length >> 1], 'max', s.at(-1), '| ms per key: script', d('ScriptDuration'), 'style', d('RecalcStyleDuration'), 'layout', d('LayoutDuration'), 'task', d('TaskDuration'), '| per key: layouts', ((after.LayoutCount! - before.LayoutCount!) / KEYS).toFixed(1), 'styles', ((after.RecalcStyleCount! - before.RecalcStyleCount!) / KEYS).toFixed(1));
      if (count !== 200 || cpu === 1) {
        // 2: what is drawn, by component.
        await page.evaluate(() => { const z = (window as any).zz; z.commits = []; z.on = true; });
        await type();
        const commits: any[] = await page.evaluate(() => { const z = (window as any).zz; z.on = false; return z.commits; });
        const sum: Record<string, number> = {};
        for (const c of commits) for (const [k, v] of Object.entries(c.drawn as Record<string, number>)) sum[k] = (sum[k] ?? 0) + v;
        console.log('DRAWN', cpu, count, 'commits per key', (commits.length / KEYS).toFixed(1), 'components per key', (Object.values(sum).reduce((a, b) => a + b, 0) / KEYS).toFixed(1));
        writeFileSync(`${out}/drawn-${cpu}-${count}.json`, JSON.stringify({ keys: KEYS, sum, commits: commits.map((c) => ({ at: c.at, fibers: c.fibers, drawn: Object.values(c.drawn as Record<string, number>).reduce((a, b) => a + b, 0) })) }));
        // 3: a CPU profile, self and inclusive time.
        await cdp.send('Profiler.enable');
        await cdp.send('Profiler.setSamplingInterval', { interval: 500 });
        await cdp.send('Profiler.start');
        await type();
        const { profile } = await cdp.send('Profiler.stop');
        writeFileSync(`${out}/profile-${cpu}-${count}.json`, JSON.stringify(profile));
      }
      await page.close();
    }
  }, undefined, { pageStore: process.env.ZZ_STORE !== 'off' });
});
