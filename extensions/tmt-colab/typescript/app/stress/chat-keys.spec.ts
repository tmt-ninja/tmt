import { execFile } from 'node:child_process';
import { mkdirSync, writeFileSync } from 'node:fs';
import { expect, test, type Locator } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import { annotationInput, expectLive, freePort, openChat, run } from '../acceptance/harness/ask.js';
import { seed } from '../acceptance/harness/tab-world.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';

/**
 * #9243: one key in Chat, from the press to the first frame drawn with it, while an agent changes the
 * page. Independent of the page's own tests. Numbers are evidence; that no key is lost is asserted.
 */
const output = process.env.COLAB_CHAT_KEYS;
test.skip(!output, 'Set COLAB_CHAT_KEYS to a folder');
test.afterEach(disposeActiveWorlds);
const BLOCKS = Number(process.env.COLAB_BLOCKS ?? 600);
const CPU = (process.env.COLAB_CPU ?? '1,4').split(',').map(Number);
const THREADS = Number(process.env.COLAB_THREADS ?? 0);
const KEYS = Number(process.env.COLAB_KEYS_N ?? 50);
const EVERY = 120; // A quick writer.
type Way = 'quiet' | 'each second' | 'bursts';

/** In the page: when each key was pressed, and when the frame after its letter was over. */
function watch() {
  const own = window as any;
  if (own !== own.top) return;
  own.keys = { on: false, pressed: [], drawn: [], gaps: [], tasks: [], field: undefined, before: 0 };
  addEventListener('keydown', (event) => own.keys.on && own.keys.pressed.push(event.timeStamp), true);
  new PerformanceObserver((list) => {
    for (const { startTime, duration } of list.getEntries()) if (own.keys.on) own.keys.tasks.push([startTime, duration]);
  }).observe({ type: 'longtask' });
  let last = performance.now();
  const channel = new MessageChannel();
  let count = 0;
  channel.port1.onmessage = () => {
    // The frame with this many letters has been handed over.
    while (own.keys.on && own.keys.drawn.length < count) own.keys.drawn.push(performance.now());
  };
  const frame = (now: number) => {
    if (own.keys.on) {
      if (now - last > 50) own.keys.gaps.push([last, now - last]);
      count = (own.keys.field?.textContent.length ?? 0) - own.keys.before;
      if (count > own.keys.drawn.length) channel.port2.postMessage(0);
    }
    last = now;
    requestAnimationFrame(frame);
  };
  requestAnimationFrame(frame);
}
const at = (sorted: number[], part: number) => sorted[Math.min(sorted.length - 1, Math.ceil(sorted.length * part) - 1)]!;

test('a key in Chat while an agent changes the page', async () => {
  test.setTimeout(350_000);
  mkdirSync(output!, { recursive: true });
  await withWorld(async (world) => {
    const door = await startDoor(world, await freePort());
    await restartColab(world, door, async () => {
      run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']);
    });
    const colab = (args: string[], input?: string) => JSON.parse(run(world, world.binaries.colab, [...args, '--json'], input));
    expect(colab(['settings']).pageStore.state).toBe('on');
    const browser = await pairBrowser(world, 'keys', { talk: true });
    const made = colab(['page', 'create', '--title', 'Keys', '--no-open']);
    const ids = Array.from({ length: BLOCKS }, () => crypto.randomUUID());
    const words = (n: number) => `Line ${n}. ${'Some words to read, 也有中文. '.repeat(6)}`;
    for (let from = 0; from < BLOCKS; from += 200)
      colab(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify(ids.slice(from, from + 200).map((id, n) => ({ op: 'insert', type: 'paragraph', id, text: words(from + n) }))));
    const page = await browser.context.newPage();
    await page.addInitScript(watch);
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.goto(new URL(made.path, `${door.address}/`).href);
    await expectLive(page);
    if (THREADS) console.log(`seeded ${(await seed(page, THREADS, 1, 1)).made} threads`);
    const agent = await world.startAgent('writer');

    // The commands run beside the test, so that the keys keep their time.
    const { TMT_AGENT: _, ...person } = world.env();
    let failed = 0;
    let changes = 0;
    const change = (args: string[], input?: string) =>
      new Promise<void>((done) => {
        const child = execFile(world.binaries.colab, [...args, '--json'], { env: person, maxBuffer: 1 << 26 }, (error) => {
          if (error) {
            if (!failed) console.log(`the first change that failed: ${String(error).slice(0, 500)}`);
            failed += 1;
          }
          else changes += 1;
          done();
        });
        child.stdin!.end(input ?? '');
      });
    const batch = (ops: object[]) => change(['block', 'batch', made.pageId, '--file', '-'], JSON.stringify(ops));
    let turn = 0;
    const now = ids.map((_, n) => words(n));
    const set = (n: number, more: string) => {
      const base = now[n]!;
      now[n] = `${words(n)} ${more}`;
      return { op: 'text', id: ids[n], base, set: now[n] };
    };
    const one = () => {
      const n = (turn += 1);
      return batch([set(n % Math.min(20, BLOCKS), `change ${n}`)]);
    };
    const write = (way: Way) => {
      if (way === 'quiet') return async () => {};
      const running: Promise<void>[] = [];
      let on = true;
      let round = 0;
      const next = async () => {
        while (on) {
          if (way === 'each second') running.push(one());
          else {
            for (let n = 0; n < 20 && on; n++) {
              running.push(one());
              await new Promise((done) => setTimeout(done, 100));
            }
            await Promise.all(running);
            round += 1;
            await batch(ids.slice(0, 200).map((_, n) => set(n, `batch ${round}`)));
          }
          await new Promise((done) => setTimeout(done, 1000));
        }
      };
      const loop = next();
      return async () => {
        on = false;
        await loop;
        await Promise.all(running);
      };
    };
    const cdp = await page.context().newCDPSession(page);
    const rows: any[] = [];
    const type = async (where: string, field: Locator, way: Way, slower: number) => {
      await field.click();
      await page.keyboard.press('End');
      await cdp.send('Emulation.setCPUThrottlingRate', { rate: slower });
      const stop = write(way);
      await page.waitForTimeout(way === 'quiet' ? 300 : 1500);
      await field.evaluate((node) => {
        const own = (window as any).keys;
        Object.assign(own, { on: true, pressed: [], drawn: [], gaps: [], tasks: [], field: node, before: node.textContent!.length });
      });
      const began = Date.now();
      const sent: Promise<void>[] = [];
      for (let n = 0; n < KEYS; n++) {
        await new Promise((done) => setTimeout(done, Math.max(0, began + n * EVERY - Date.now())));
        sent.push(page.keyboard.press('abcdefghij'[n % 10]!));
      }
      await Promise.all(sent);
      const all = page.waitForFunction((keys) => (window as any).keys.drawn.length >= keys, KEYS, { timeout: 20_000 });
      const lost = await all.then(() => false, () => true);
      const seen = await page.evaluate(() => {
        const { pressed, drawn, gaps, tasks } = (window as any).keys;
        (window as any).keys.on = false;
        return { pressed, drawn, gaps, tasks };
      });
      await stop();
      await cdp.send('Emulation.setCPUThrottlingRate', { rate: 1 });
      const times = seen.pressed.map((press: number, n: number) => seen.drawn[n] - press).filter((ms: number) => ms === ms).sort((a: number, b: number) => a - b);
      const row = {
        where, way, cpu: slower,
        median: Math.round(at(times, 0.5)), p95: Math.round(at(times, 0.95)), worst: Math.round(at(times, 1)),
        stood: Math.round(Math.max(0, ...seen.gaps.map(([, ms]: number[]) => ms))),
        over100: seen.gaps.filter(([, ms]: number[]) => ms! > 100).length,
        task: Math.round(Math.max(0, ...seen.tasks.map(([, ms]: number[]) => ms))),
        drawn: `${seen.drawn.length}/${KEYS}`,
      };
      rows.push({ ...row, times, gaps: seen.gaps, tasks: seen.tasks });
      console.log(`keys ${JSON.stringify(row)}`);
      expect.soft(lost, `${where}, ${way}, ${slower}x: every key is drawn`).toBe(false);
      await expect.poll(() => field.evaluate((node) => node.textContent), { timeout: 10_000 }).toContain('abcdefghij'.repeat(KEYS / 10));
    };
    await openChat(page);
    const chat = await annotationInput(page.getByTestId('chat-panel'));
    const ways: Way[] = ['quiet', 'each second', 'bursts'];
    for (const slower of CPU)
      for (const way of ways) {
        await type('chat', chat, way, slower);
        await page.keyboard.press('ControlOrMeta+a');
        await page.keyboard.press('Backspace');
      }
    // The same keys in the page itself, in a block that the agent leaves alone.
    const own = page.locator(`[data-block-id="${ids[Math.min(25, BLOCKS - 1)]}"] [contenteditable="true"]`).first();
    await page.locator(`[data-block-id="${ids[Math.min(25, BLOCKS - 1)]}"]`).scrollIntoViewIfNeeded();
    if (BLOCKS > 25) await page.locator(`[data-block-id="${ids[25]}"]`).click();
    if (await own.count()) for (const way of ways) await type('page', own, way, 1);
    else console.log('NOT TESTED the page: no field to type in was found');
    expect(changes, `the agent's changes were taken; ${failed} failed`).toBeGreaterThan(10);
    console.log(`changes taken ${changes}, failed ${failed}; agent ${agent.name}`);
    writeFileSync(`${output}/keys-${BLOCKS}-${THREADS}.json`, JSON.stringify(rows));
  });
});
