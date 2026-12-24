import { execFileSync } from 'node:child_process';
import { appendFileSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { setTimeout as interval } from 'node:timers/promises';
import { expect, test } from '@playwright/test';
import { buildTabWorld } from './harness/tab-world.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);
const output = () => join(process.env.SPEED_DIR!, 'observations.jsonl');
const record = (data: object) => appendFileSync(output(), JSON.stringify(data) + '\n');
const trial = process.env.TABS_TRIAL === 'true';
const minute = 60_000;
const names = ['Small1', 'Text', 'Comments', 'Pictures', 'Mockups', 'HTML', 'Small2', 'Small3'];
const ticks = Number(execFileSync('getconf', ['CLK_TCK']));
const proc = (pid: number, file: string) => readFileSync('/proc/' + pid + '/' + file, 'utf8');

// Include worker, GPU and out-of-process frame costs. Never persist process command lines.
function processes(profile: string) {
  const list = execFileSync('ps', ['-e', '-ww', '-o', 'pid=,ppid=,args='], { encoding: 'utf8' })
    .trim().split('\n').map(line => {
      const [, pid, parent, args] = line.match(/^\s*(\d+)\s+(\d+)\s+(.*)$/)!;
      return { pid: Number(pid), parent: Number(parent), args };
    });
  const roots = list.filter(p => p.args.split(' ').includes('--user-data-dir=' + profile) && !p.args.includes('--type='));
  expect(roots.length).toBe(1);
  const tree = [...roots];
  for (const parent of tree) tree.push(...list.filter(p => p.parent === parent.pid));
  const rows = tree.flatMap(({pid, args}) => {
    try {
      const stat = proc(pid, 'stat').split(') ').at(-1)!.split(' ');
      const rss = Number(proc(pid, 'status').match(/^VmRSS:\s+(\d+)/m)![1]);
      let pss: number | null = null;
      try {
        pss = Number(proc(pid, 'smaps_rollup').match(/^Pss:\s+(\d+)/m)![1]);
      } catch (error) {
        if (!['EPERM','EACCES'].includes((error as NodeJS.ErrnoException).code ?? '')) throw error;
      }
      return [{pid, type: args.match(/--type=(\S+)/)?.[1] ?? 'browser', rss, pss,
        birth: stat[19], seconds: (Number(stat[11]) + Number(stat[12])) / ticks }];
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === 'ENOENT') return [];
      throw error;
    }
  });
  expect(rows.some(p => p.type === 'renderer')).toBeTruthy();
  return rows;
}

test('9038 idle CPU and one hour of switching', async () => {
  test.setTimeout(112 * minute);
  await withWorld(async world => {
    const { door, owner, pages: seeded } = await buildTabWorld(world, {fewComments: trial});
    const pages: Record<string, {id: string; path: string}> = seeded;
    for (const name of names) {
      expect(pages[name].id).toBeTruthy();
      expect(pages[name].path).toBeTruthy();
    }
    const page = await owner.context.newPage();
    for (const other of owner.context.pages()) if (other !== page) await other.close();
    await page.setViewportSize({ width: 1920, height: 1000 });
    page.setDefaultTimeout(minute);
    const cdp = await owner.context.newCDPSession(page);
    await cdp.send('Performance.enable');
    record({ trial, head: process.env.GITHUB_SHA, version: await cdp.send('Browser.getVersion'), ticks, names });
    const sample = async () => {
      const { metrics } = await cdp.send('Performance.getMetrics');
      return { time: performance.now(), processes: processes(owner.profile),
        metrics: Object.fromEntries(metrics.map(({name,value}) => [name,value])),
        heap: await cdp.send('Runtime.getHeapUsage'), dom: await cdp.send('Memory.getDOMCounters'),
        frames: page.frames().length, workers: page.workers().length,
        visibility: await page.evaluate(() => document.visibilityState) };
    };
    const live = async () => {
      await page.waitForSelector('.status.live', {state:'attached',timeout:minute});
    };
    const idle = async (name: string) => {
      // Discard the first interval as warmup. No in-page observer or animation loop.
      let previous = await sample();
      for (let i = 0; i <= (trial ? 1 : 5); i++) {
        await interval(trial ? 1000 : 30_000);
        const current = await sample();
        const elapsed = (current.time - previous.time) / 1000;
        const task = (current.metrics.TaskDuration - previous.metrics.TaskDuration) / elapsed;
        const stable = current.processes.map(p => previous.processes.find(q => q.pid === p.pid && q.birth === p.birth));
        const cpu = stable.every(Boolean) && stable.length === previous.processes.length
          ? current.processes.reduce((sum,p,j) => sum + p.seconds - stable[j]!.seconds, 0) / elapsed : null;
        record({phase:'idle', name, i, elapsed, task, cpu, previous, current});
        expect(current.visibility).toBe('visible');
        expect(Number.isFinite(task) && task >= 0).toBeTruthy();
        previous = current;
      }
      if (name !== 'blank') await live();
    };
    await idle('blank');
    const url = new URL(pages.Small1.path, door.origin);
    url.searchParams.set('tabs', ['-', ...names.slice(1).map(n => pages[n].id)].join(','));
    await page.goto(url.href);
    await expect(page.locator('[data-document-tab]')).toHaveCount(8, {timeout: minute});
    const check = async (name: string) => {
      await page.waitForFunction(id =>
        document.querySelector('[data-document-tab][aria-selected="true"]')?.getAttribute('data-document-tab') === id,
        pages[name].id, {polling:100,timeout:minute});
      if (name === 'HTML') {
        await expect.poll(async () => (await Promise.all(page.frames().slice(1).map(f =>
          f.locator('#measured').isVisible().catch(() => false)))).some(Boolean), {timeout: minute}).toBeTruthy();
      } else {
        await page.waitForFunction(prefix => {
          const first = document.querySelector('[data-block-id]');
          return first?.textContent?.startsWith(prefix) && first.getBoundingClientRect().height > 0;
        }, name + ' 0', {polling:100,timeout:minute});
      }
      await live();
    };
    await check('Small1');
    const visit = async (name: string) => {
      await page.locator('[data-document-tab="' + pages[name].id + '"]').click();
      await check(name);
    };
    const cycle = [...names.slice(1), 'Small1'];
    for (const name of cycle) {
      await visit(name);
      if (!['Small2','Small3'].includes(name)) await idle(name);
    }
    await cdp.send('Emulation.setCPUThrottlingRate',{rate:4});
    let switches = 0;
    const memory = async (start: number) => {
      const natural = await sample();
      await cdp.send('HeapProfiler.collectGarbage');
      const retained = await sample();
      record({phase:'memory', switches, elapsed:retained.time-start, natural, retained});
      expect(retained.visibility).toBe('visible');
    };
    const start = performance.now();
    await memory(start);
    do {
      for (const name of cycle) {
        const press = performance.now();
        await visit(name);
        switches++;
        record({phase:'visit', name, switches, ready:performance.now()-press, elapsed:performance.now()-start});
        // Fixed workload cadence. A slow switch lengthens the cycle and never counts as ready by time.
        await interval(Math.max(0, (trial ? 3_000 : 10_000) - (performance.now()-press)));
      }
      await memory(start);
    } while (performance.now()-start < (trial ? 2 : 60)*minute);
    await check('Small1');
    expect(switches).toBeGreaterThanOrEqual(trial ? 8 : 8*20);
    record({phase:'end', switches, elapsed:performance.now()-start});
    await page.close();
  });
});
