import { expect, test } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from './harness/browser.js';
import { freePort, run } from './harness/ask.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { textEnd } from './harness/structured-page.js';

test.afterEach(disposeActiveWorlds);
const ROUNDS = Number(process.env.ROUNDS ?? 8);

type Line = { at: number; what: string; text?: string; generation?: string };
/** `first` leaves at the first event, as the red test does; `whole` when the last key is kept.
 * `gap` is a pause of 40 ms after the first key, `slow` holds each save after the first event for 300 ms. */
for (const [wait, gap, slow] of [
  ['first', false, false],
  ['first', true, false],
  ['first', true, true],
  ['whole', true, true],
] as const)
  test(`kept text over a reload: ${wait}${gap ? ', a pause' : ''}${slow ? ', slow store' : ''}`, async () => {
    test.setTimeout(400_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const browser = await pairBrowser(world, 'kept-text');
      const colab = world.binaries.colab;
      world.linkExtensions();
      const cli = (...args: string[]) => JSON.parse(run(world, colab, [...args, '--json']));
      const bad: unknown[] = [];
      let cut = 0;
      for (let round = 0; round < ROUNDS; round++) {
        const { pageId, path } = cli('create', '--title', `K${round}`, '--structured', '--no-open');
        const [id] = cli('block', 'insert', pageId, '--type', 'paragraph', '--text', 'Half').blockIds;
        const now = () => cli('block', 'get', pageId, id).block.base as string;
        const page = await browser.context.newPage();
        await page.setViewportSize({ width: 390, height: 844 });
        let asked = 0;
        page.on('dialog', (dialog) => {
          asked++;
          void dialog.accept();
        });
        await page.addInitScript((slow) => {
          const log = (what: string, more = {}) => {
            const lines = JSON.parse(sessionStorage.getItem('probe') ?? '[]');
            lines.push({ at: performance.timeOrigin + performance.now(), what, ...more });
            sessionStorage.setItem('probe', JSON.stringify(lines));
          };
          log('load');
          let sealed: { generation: string; value: string }[] = [];
          const encrypt = crypto.subtle.encrypt.bind(crypto.subtle);
          crypto.subtle.encrypt = (how, key, data) => {
            try {
              const drafts = JSON.parse(new TextDecoder().decode(data as ArrayBuffer));
              if (Array.isArray(drafts) && drafts[0]?.generation) sealed = drafts;
            } catch {
              // Not the drafts.
            }
            return encrypt(how, key, data);
          };
          const put = IDBObjectStore.prototype.put;
          IDBObjectStore.prototype.put = function (value, name) {
            if (typeof name === 'string' && /^(owner-)?block-drafts:/.test(name)) {
              const of = sealed.at(-1);
              this.transaction.addEventListener('complete', () =>
                log('stored', { text: of?.value, generation: of?.generation }),
              );
            }
            return put.call(this, value, name);
          };
          const state = window as Window & { typedText?: string; first?: boolean };
          const locks = navigator.locks;
          const request = locks.request.bind(locks) as (...args: unknown[]) => Promise<unknown>;
          if (slow)
            Object.defineProperty(locks, 'request', {
              value: async (...args: unknown[]) => {
                if (state.first && /^(owner-)?block-drafts:/.test(String(args[0])))
                  await new Promise((resolve) => setTimeout(resolve, 300));
                return request(...args);
              },
            });
          addEventListener(
            'input',
            (event) => {
              state.typedText = (event.target as HTMLElement).textContent ?? '';
              log('typed', { text: state.typedText });
            },
            true,
          );
          addEventListener('colab:block-draft-durable', () => {
            state.first = true;
            log('durable');
          });
          addEventListener('beforeunload', () => log('leave', { text: state.typedText }));
        }, slow);
        await page.goto(new URL(path, `${door.address}/`).href);
        const block = page.locator(`[data-block-id="${id}"]`);
        await expect(block).toHaveText('Half', { timeout: 30_000 });
        const lines = (): Promise<Line[]> =>
          page.evaluate(() => JSON.parse(sessionStorage.getItem('probe') ?? '[]'));
        let before: Line[] = [];
        let askedAtLeave = 0;
        await restartColab(world, door, async () => {
          await expect(page.locator('.colab-topbar-phone-title')).toBeVisible({ timeout: 30_000 });
          await block.click();
          await block.locator('[contenteditable="true"]').press(textEnd);
          await page.keyboard.type(' ');
          if (gap) await new Promise((resolve) => setTimeout(resolve, 40));
          await page.keyboard.type('later');
          await page.waitForFunction((wait) => {
            const lines = JSON.parse(sessionStorage.getItem('probe') ?? '[]') as Line[];
            type Line = { what: string; text?: string };
            const at = lines.map(({ what }) => what).lastIndexOf('durable');
            if (at < 0) return false;
            if (wait === 'first') return true;
            const kept = lines.slice(0, at).filter(({ what }) => what === 'stored').at(-1);
            return kept?.text === 'Half later';
          }, wait);
          await page.reload();
          askedAtLeave = asked;
          const all = await lines();
          before = all.slice(0, all.map(({ what }) => what).indexOf('leave') + 1);
        });
        await page.reload();
        const notice = page
          .getByRole('status')
          .filter({ hasText: 'Your unsaved text was restored' });
        await expect
          .poll(async () => (await notice.count()) > 0 || now() !== 'Half', { timeout: 30_000 })
          .toBe(true);
        if (await notice.count())
          await notice.getByRole('button', { name: 'Keep and continue' }).click();
        await expect.poll(now, { timeout: 30_000 }).not.toBe('Half');
        const back = now();
        // What each event stood for: the text whose record was complete before it, and the last typed.
        const events = before.flatMap((line, at) => {
          if (line.what !== 'durable') return [];
          const earlier = before.slice(0, at);
          const last = (what: string) => earlier.filter((one) => one.what === what).at(-1);
          return [
            {
              stored: last('stored')?.text,
              generation: last('stored')?.generation?.slice(0, 8),
              typed: last('typed')?.text,
            },
          ];
        });
        const typed = before.filter(({ what }) => what === 'typed').at(-1)?.text;
        const stored = before.filter(({ what }) => what === 'stored').at(-1)?.text;
        const start = before.find(({ what }) => what === 'typed')?.at ?? 0;
        const row = {
          round, wait, gap, slow, typed, stored, asked: askedAtLeave, back, events,
          line: before
            .filter(({ at }) => at >= start)
            .map(({ at, what, text }) => `${Math.round(at - start)} ${what} ${text ?? ''}`),
        };
        // The page's own word: kept text comes back, and it asks before it leaves with less.
        const said = events.at(-1)?.stored;
        const fault =
          !said || !back.startsWith(said) || (typed !== stored && !askedAtLeave) ||
          events.some(({ stored, typed }) => stored !== typed);
        if (back !== 'Half later') cut++;
        console.log(`PROBE ${JSON.stringify({ ...row, fault })}`);
        if (fault) bad.push(row);
        await page.close();
      }
      console.log(`SUM ${wait} gap=${gap} slow=${slow}: ${ROUNDS} rounds, ${cut} cut, ${bad.length} to look at`);
    });
  });
