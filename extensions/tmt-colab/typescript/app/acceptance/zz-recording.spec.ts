// @ts-nocheck: a measurement on a throwaway branch, never to merge (#9073).
// The same tabs and switches in a browser no test tool is attached to, but for raw CDP that records nothing
// (RECORD=off) or records the network as Playwright always does (RECORD=net).
import { spawn } from 'node:child_process';
import { appendFileSync, existsSync, readdirSync, readFileSync, rmSync } from 'node:fs';
import { join } from 'node:path';
import { setTimeout as interval } from 'node:timers/promises';
import { expect, test } from '@playwright/test';
import { buildTabWorld } from './harness/tab-world.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);
const record = (data) => {
  appendFileSync(join(process.env.SPEED_DIR, 'observations.jsonl'), JSON.stringify(data) + '\n');
  if (data.phase !== 'visit') console.log(JSON.stringify(data));
};
const recording = process.env.RECORD === 'net';
const trial = process.env.TRIAL === 'true';
const cycles = Number(process.env.CYCLES);
const cadence = Number(process.env.CADENCE);
const minute = 60_000;
const names = ['Small1', 'Text', 'Comments', 'Pictures', 'Mockups', 'HTML', 'Small2', 'Small3'];
const read = (pid, file) => readFileSync(`/proc/${pid}/${file}`, 'utf8');
const pids = () => readdirSync('/proc').filter((name) => /^\d+$/.test(name)).map(Number);
const args = (pid) => { try { return read(pid, 'cmdline').split(/[\0 ]/).filter(Boolean); } catch { return []; } };
const roots = (profile) => pids().filter((pid) => {
  const own = args(pid);
  return own.includes(`--user-data-dir=${profile}`) && !own.some((one) => one.startsWith('--type='));
});

test('switching with and without a recording of the network', async () => {
  test.setTimeout(175 * minute);
  await withWorld(async (world) => {
    const { door, owner, pages } = await buildTabWorld(world, { fewComments: trial });
    const [first, ...more] = roots(owner.profile);
    expect(first).toBeTruthy();
    expect(more).toEqual([]);
    const [binary, ...flags] = args(first);
    for (const page of owner.context.pages()) await page.close();
    await owner.context.close();
    await expect.poll(() => roots(owner.profile).length, { timeout: minute }).toBe(0);
    const portFile = join(owner.profile, 'DevToolsActivePort');
    rmSync(portFile, { force: true });
    const kept = flags.filter((one) => !/^--(remote-debugging-|no-startup-window)/.test(one) && one !== 'about:blank');
    const child = spawn(binary, [...kept, '--remote-debugging-port=0', 'about:blank'], { stdio: 'ignore' });
    const gone = new Promise((done) => child.on('exit', done));
    let socket;
    try {
      await expect.poll(() => existsSync(portFile) && readFileSync(portFile, 'utf8').split('\n').length > 1, { timeout: minute }).toBe(true);
      const [port, where] = readFileSync(portFile, 'utf8').split('\n');
      socket = new WebSocket(`ws://127.0.0.1:${port}${where}`);
      await new Promise((done, fail) => { socket.onopen = done; socket.onerror = fail; });
      const waiting = new Map();
      let next = 0, events = 0, bytes = 0;
      socket.onmessage = ({ data }) => {
        const message = JSON.parse(data);
        if (message.method?.startsWith('Network.')) {
          events++;
          if (message.method === 'Network.dataReceived') bytes += message.params.dataLength;
        }
        const wait = waiting.get(message.id);
        if (!wait) return;
        waiting.delete(message.id);
        if (message.error) wait[1](new Error(message.error.message)); else wait[0](message.result);
      };
      const raw = (method, params = {}, sessionId = undefined) => new Promise((ok, no) => {
        const id = ++next; waiting.set(id, [ok, no]); socket.send(JSON.stringify({ id, method, params, sessionId }));
      });
      const target = (await raw('Target.getTargets')).targetInfos.find((one) => one.type === 'page');
      const { sessionId } = await raw('Target.attachToTarget', { targetId: target.targetId, flatten: true });
      const send = (method, params = {}) => raw(method, params, sessionId);
      if (recording) await send('Network.enable');
      const value = async (fn, argument = null, contextId = undefined) => {
        const out = await send('Runtime.evaluate', { expression: `(${fn})(${JSON.stringify(argument)})`, awaitPromise: true, returnByValue: true, contextId });
        if (out.exceptionDetails) throw new Error(JSON.stringify(out.exceptionDetails).slice(0, 400));
        return out.result.value;
      };
      const until = async (fn, argument, what) => {
        const end = performance.now() + minute;
        for (;;) {
          if (await value(fn, argument).catch(() => false)) return;
          if (performance.now() > end) throw new Error(`Never: ${what}`);
          await interval(100);
        }
      };
      const renderers = () => {
        const tree = [child.pid];
        const all = pids().map((pid) => { try { return [pid, Number(read(pid, 'stat').split(') ').at(-1).split(' ')[1])]; } catch { return [pid, 0]; } });
        for (const parent of tree) tree.push(...all.filter(([, one]) => one === parent).map(([pid]) => pid));
        return tree.filter((pid) => args(pid).includes('--type=renderer')).map((pid) => ({
          pid, mib: Math.round((Number(read(pid, 'smaps_rollup').match(/^Pss:\s+(\d+)/m)[1]) / 1024) * 10) / 10,
        }));
      };
      const memory = async (phase, extra = {}) => {
        expect(renderers().length).toBeGreaterThan(0);
        await send('HeapProfiler.collectGarbage');
        await interval(500);
        const heap = await send('Runtime.getHeapUsage');
        record({ phase, ...extra, renderers: renderers(), heap: Math.round(heap.usedSize / 104857.6) / 10,
          dom: await send('Memory.getDOMCounters'), events, received: Math.round(bytes / 104857.6) / 10,
          visible: await value(() => document.visibilityState) });
      };
      // The words of the HTML page are in a sandboxed frame: looked at twice only, as each look adds a world.
      const htmlShown = async () => {
        const frames = (node) => [node.frame.id, ...(node.childFrames ?? []).flatMap(frames)];
        const [, ...inner] = frames((await send('Page.getFrameTree')).frameTree);
        for (const frameId of inner) {
          const { executionContextId } = await send('Page.createIsolatedWorld', { frameId });
          if (await value(() => (document.querySelector('#measured')?.getBoundingClientRect().height ?? 0) > 0, null, executionContextId)) return true;
        }
        return false;
      };
      const check = async (name) => {
        await until((id) => document.querySelector('[data-document-tab][aria-selected="true"]')?.getAttribute('data-document-tab') === id, pages[name].id, `${name} chosen`);
        if (name === 'HTML') await until(() => [...document.querySelectorAll('iframe')].some((one) => one.getBoundingClientRect().height > 100 && one.checkVisibility()), null, 'HTML frame');
        else await until((prefix) => [...document.querySelectorAll('[data-block-id]')].some((one) => one.textContent?.startsWith(prefix) && one.getBoundingClientRect().height > 0), `${name} 0`, `${name} drawn`);
        await until(() => Boolean(document.querySelector('.status.live')), null, `${name} live`);
      };
      const visit = async (name) => {
        const [x, y] = await value((id) => {
          const box = document.querySelector(`[data-document-tab="${id}"]`).getBoundingClientRect();
          return [box.x + Math.min(30, box.width / 2), box.y + box.height / 2];
        }, pages[name].id);
        await send('Input.dispatchMouseEvent', { type: 'mouseMoved', x, y });
        await send('Input.dispatchMouseEvent', { type: 'mousePressed', x, y, button: 'left', clickCount: 1 });
        await send('Input.dispatchMouseEvent', { type: 'mouseReleased', x, y, button: 'left', clickCount: 1 });
        await check(name);
      };
      await send('Emulation.setDeviceMetricsOverride', { width: 1920, height: 1000, deviceScaleFactor: 1, mobile: false });
      const url = new URL(pages.Small1.path, door.origin);
      url.searchParams.set('tabs', ['-', ...names.slice(1).map((name) => pages[name].id)].join(','));
      await send('Page.navigate', { url: url.href });
      await until(() => document.querySelectorAll('[data-document-tab]').length === 8, null, 'eight tabs');
      await check('Small1');
      const cycle = [...names.slice(1), 'Small1'];
      for (const name of cycle) {
        await visit(name);
        await interval(2000);
        if (name === 'HTML') expect(await htmlShown()).toBe(true);
      }
      await memory('start', { recording, flags: kept.filter((one) => one.startsWith('--disable-features')), head: process.env.GITHUB_SHA });
      const began = performance.now();
      for (let at = 1; at <= cycles; at++) {
        for (const name of cycle) {
          const press = performance.now();
          await visit(name);
          record({ phase: 'visit', at, name, ready: Math.round(performance.now() - press) });
          await interval(Math.max(0, cadence - (performance.now() - press)));
        }
        await memory('memory', { switches: at * cycle.length, minutes: Math.round((performance.now() - began) / 6000) / 10 });
      }
      await visit('HTML');
      await interval(2000);
      expect(await htmlShown()).toBe(true);
      await visit('Small1');
      await memory('end');
      // What the recording held goes when it ends, in the same page.
      if (recording) {
        await send('Network.disable');
        await interval(3000);
        await memory('recording ended');
        expect(events).toBeGreaterThan(0);
      } else expect(events).toBe(0);
    } finally {
      socket?.close();
      child.kill();
      await gone;
      await expect.poll(() => roots(owner.profile).length, { timeout: minute }).toBe(0);
    }
  });
});
