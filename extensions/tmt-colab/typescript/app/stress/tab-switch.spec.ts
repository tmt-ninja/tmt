import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
import { expect, test, type Dialog, type Page } from '@playwright/test';
import { pairBrowser, restartColab, startDoor } from '../acceptance/harness/browser.js';
import {
  annotationInput,
  composerText,
  freePort,
  openChat,
  run,
} from '../acceptance/harness/ask.js';
import { disposeActiveWorlds, withWorld } from '../acceptance/harness/with-world.js';

/**
 * Switching between large pages in document tabs on a slow computer (#8858). It takes the released
 * files from TMT_ACCEPTANCE_BIN_DIR and writes what a person sees: how long until the page is there,
 * and how long the window stood still. Numbers are evidence, never an assertion. What must not be
 * lost or old is asserted.
 */
const output = process.env.COLAB_PERF_DIR;
test.skip(!output, 'Set COLAB_PERF_DIR to measure');
test.afterEach(disposeActiveWorlds);

const SLOWER = Number(process.env.COLAB_CPU ?? 4);
const COUNTS = (process.env.COLAB_TABS ?? '2,4,8').split(',').map(Number);
const BLOCKS = Number(process.env.COLAB_BLOCKS ?? 600);
const ROUNDS = 3;

type Op = Record<string, unknown>;

/** A page as people have them: mostly text, with tables, code, charts, diagrams and mockups. */
function large(n: number) {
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
  return { first, last: ops.findLast((op) => op.type)!.id as string, ops };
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
  addEventListener('pointerdown', (event) => (own.tabSwitch.at ||= event.timeStamp), true);
  const frame = (now: number) => {
    const seen = own.tabSwitch;
    if (seen.at) {
      if (now - last > 50) seen.still.push([Math.max(last, seen.at) - seen.at, now - last]);
      const box = document.querySelector(`[data-block-id="${block}"]`)?.getBoundingClientRect();
      if (seen.shown === undefined && box && box.height > 0) seen.shown = now - seen.at;
      if (seen.shown !== undefined && document.querySelector('.status.live'))
        seen.live ??= now - seen.at;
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

for (const count of COUNTS)
  test(`switch between ${count} large tabs`, async () => {
    test.setTimeout(600_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      if (process.env.COLAB_STORE) {
        // As on the owner's Mac: the page store is on, turned on with the files that run now.
        await restartColab(world, door, async () => {
          run(world, world.binaries.colab, ['settings', 'page-store', 'on', '--json']);
        });
        const { pageStore } = JSON.parse(run(world, world.binaries.colab, ['settings', '--json']));
        expect(pageStore.state).toBe('on');
        console.log('ok   the page store is on');
      }
      const browser = await pairBrowser(world, 'tab-switch');
      const colab = (args: string[], input?: string) =>
        run(world, world.binaries.colab, args, input);
      const pages = Array.from({ length: count }, (_, n) => {
        const { pageId, path: address } = JSON.parse(
          colab(['page', 'create', '--title', `Large ${n}`, '--no-open', '--json']),
        ) as { pageId: string; path: string };
        const made = large(n);
        for (let from = 0; from < made.ops.length; from += 250)
          colab(
            ['block', 'batch', pageId, '--file', '-'],
            JSON.stringify(made.ops.slice(from, from + 250)),
          );
        return { ...made, pageId, address };
      });
      const [a, b] = [pages[0]!, pages[1]!];

      const page = await browser.context.newPage();
      // A step that cannot work ends here, not with the whole test.
      page.setDefaultTimeout(30_000);
      await page.addInitScript(watch);
      await page.setViewportSize({ width: 1920, height: 1000 });
      const url = new URL(a.address, `${door.address}/`);
      url.searchParams.set('tabs', ['-', ...pages.slice(1).map((entry) => entry.pageId)].join(','));
      await page.goto(url.href);
      await expect(page.locator('.status.live')).toHaveCount(1);
      await expect(block(page, a.first)).toBeVisible();
      const cdp = await page.context().newCDPSession(page);
      await cdp.send('Emulation.setCPUThrottlingRate', { rate: SLOWER });

      const samples: (Reading & { visit: string; settled: number; stillMs: number })[] = [];
      for (let round = 0; round <= ROUNDS; round += 1)
        for (let turn = 1; turn <= count; turn += 1) {
          const to = pages[turn % count]!;
          await page.evaluate((id) => (window as unknown as Watched).tabSwitch.start(id), to.first);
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
                const end = Math.max(now.live ?? Infinity, ...now.still.map(([at, ms]) => at + ms));
                return now.quiet - end;
              },
              { timeout: 60_000, intervals: [250] },
            )
            .toBeGreaterThan(1_000);
          samples.push({
            visit: round === 0 && to !== a ? 'first' : 'again',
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
        path.join(output!, `tab-switch-${count}-${BLOCKS}-${SLOWER}x.json`),
        JSON.stringify({ count, blocks: BLOCKS, slower: SLOWER, table, samples }, null, 2),
      );

      if (process.env.COLAB_ONLY) return; // The times alone.

      // Typed right before the press: on a slow computer the switch itself can take many seconds.
      await tab(page, a.pageId).click();
      await expect(tab(page, a.pageId)).toHaveAttribute('aria-selected', 'true', {
        timeout: 60_000,
      });
      await expect(block(page, a.first)).toBeVisible({ timeout: 60_000 });
      await expect(page.locator('.status.live')).toHaveCount(1, { timeout: 60_000 });
      await block(page, a.first).click();
      await page.keyboard.press('End');
      await page.keyboard.type(' LAST WORDS');
      // Text that is still on its way: the page asks before it goes. Stay, and it must be stored.
      let asked = 0;
      const stay = (dialog: Dialog) => {
        asked += 1;
        void dialog.dismiss();
      };
      page.on('dialog', stay);
      await tab(page, b.pageId).click();
      await expect
        .poll(() => colab(['page', 'read', a.pageId, '--json']), { timeout: 60_000 })
        .toContain('LAST WORDS');
      page.off('dialog', stay);
      console.log(`asked ${asked} times before leaving text that is not stored yet`);
      if (asked) await tab(page, b.pageId).click();
      await expect(tab(page, b.pageId)).toHaveAttribute('aria-selected', 'true', {
        timeout: 60_000,
      });
      console.log('ok   what a person typed right before a switch is stored');

      if (count !== COUNTS[0]) return;

      // What must not be lost or old, once, with the slow processor still on. Every line is tried and
      // told, so that one fault does not hide the next.
      const faults: string[] = [];
      const told = async (what: string, step: () => Promise<void>) => {
        try {
          await step();
          console.log(`ok   ${what}`);
        } catch (error) {
          faults.push(what);
          await page.screenshot({ path: path.join(output!, `fault-${faults.length}.png`) });
          console.log(`FAIL ${what}\n     ${String(error).slice(0, 700)}`);
        }
      };
      const go = async (to: { pageId: string; first?: string }) => {
        await tab(page, to.pageId).click();
        await expect(tab(page, to.pageId)).toHaveAttribute('aria-selected', 'true', {
          timeout: 60_000,
        });
        if (to.first) await expect(block(page, to.first)).toBeAttached({ timeout: 60_000 });
        await expect(page.locator('.status.live')).toHaveCount(1, { timeout: 60_000 });
      };
      const place = () => page.evaluate(() => document.scrollingElement!.scrollTop);
      const batch = (pageId: string, ops: Op[]) =>
        colab(['block', 'batch', pageId, '--file', '-'], JSON.stringify(ops));

      await go(a);
      await told('a selected block stays selected', async () => {
        await block(page, a.first).focus();
        await expect(block(page, a.first)).toHaveAttribute('data-selected', '');
        await go(b);
        await go(a);
        await expect(block(page, a.first)).toHaveAttribute('data-selected', '');
      });
      await told('an open comment keeps its text', async () => {
        const last = block(page, a.first);
        await last.hover();
        await last.getByRole('button', { name: 'Comment on block', exact: true }).click();
        const input = page
          .getByRole('dialog', { name: 'Annotate selection' })
          .getByRole('combobox', { name: 'Message' });
        await input.fill('Comment not sent 留言');
        await go(b);
        await go(a);
        if (!(await input.isVisible())) {
          await last.hover();
          await last.getByRole('button', { name: 'Comment on block', exact: true }).click();
        }
        await expect.poll(() => composerText(input)).toContain('Comment not sent 留言');
      });
      await page.keyboard.press('Escape');
      await openChat(page);
      const panel = page.getByTestId('chat-panel');
      await told('Chat takes text', async () => {
        await (await annotationInput(panel)).fill('Not sent yet 還沒送出');
      });
      await page.evaluate(() => window.scrollTo(0, 4_000));
      await expect.poll(place).toBe(4_000);
      await go(b);
      await told('the side panel stays open on the other page', () => expect(panel).toBeVisible());
      await told('the other page has a scroll place of its own', async () =>
        expect(await place()).not.toBe(4_000),
      );

      // An agent changes the hidden page: other words, one block more, one less. It locks them first.
      const agent = await world.startAgent('tab-agent');
      const more = crypto.randomUUID();
      const asAgent = (args: string[]) =>
        run(world, world.binaries.colab, args, undefined, agent.pane);
      batch(a.pageId, [
        { op: 'insert', id: more, type: 'paragraph', text: 'Written while hidden', after: a.first },
        { op: 'delete', id: a.last },
      ]);
      asAgent(['block', 'lock', a.pageId, a.first]);
      asAgent([
        'block',
        'text',
        a.pageId,
        a.first,
        '--find',
        'First words',
        '--replace',
        'Changed words',
      ]);
      await go(a);
      await told("an agent's changes of the hidden page are there", async () => {
        await expect(block(page, a.first)).toContainText('Changed words of page 0');
        await expect(block(page, more)).toHaveText('Written while hidden');
        await expect(block(page, a.last)).toHaveCount(0);
      });
      await told('the unsent Chat text is there', async () => {
        await expect(panel).toBeVisible();
        await expect
          .poll(async () => composerText(await annotationInput(panel)))
          .toContain('Not sent yet 還沒送出');
      });
      // One more paragraph above moves the words, not the reader: allow its height.
      await told('the scroll place is there', async () =>
        expect(Math.abs((await place()) - 4_000)).toBeLessThan(120),
      );
      await page.screenshot({ path: path.join(output!, 'after-return.png') });

      await told('a page that is open shows a lock, takes typing and then the change', async () => {
        await page.evaluate(() => window.scrollTo(0, 0));
        const lock = page.locator('[data-testid="block-lock"]:not([data-updated])');
        asAgent(['block', 'lock', a.pageId, a.first]);
        await expect(lock).toHaveCount(1);
        await go(b);
        await go(a);
        await expect(lock, 'the lock shows again after a switch').toHaveCount(1);
        await block(page, more).click();
        await page.keyboard.press('End');
        await page.keyboard.type(' and mine');
        await expect(block(page, more)).toContainText('and mine');
        asAgent([
          'block',
          'text',
          a.pageId,
          a.first,
          '--find',
          'Changed words',
          '--replace',
          'Twice changed words',
        ]);
        await expect(block(page, a.first)).toContainText('Twice changed words of page 0');
        await expect(lock).toHaveCount(0);
      });

      // Colab before alpha.755 has no + button, and the last checks begin with it.
      if (!(await page.getByRole('button', { name: 'Open a page in a new tab' }).count())) {
        console.log('not tested: + button, HTML page, restart of the serve');
        expect(faults).toEqual([]);
        return;
      }
      const html = JSON.parse(
        colab(
          [
            'page',
            'create',
            '--title',
            'An HTML page',
            '--html',
            '--reason',
            'A test',
            '--file',
            '-',
            '--no-open',
            '--json',
          ],
          `<h1 id="there">HTML is there</h1>${'<p>Words</p>'.repeat(200)}`,
        ),
      ) as { pageId: string };
      await told('+ opens a page in a new tab, once', async () => {
        const tabs = page.getByRole('tablist', { name: 'Open pages' }).getByRole('tab');
        await page.getByRole('button', { name: 'Open a page in a new tab' }).click();
        await page.getByRole('option', { name: /An HTML page/ }).click();
        await expect(tabs).toHaveCount(count + 1);
        await expect(tab(page, html.pageId)).toHaveAttribute('aria-selected', 'true');
      });
      // While it opens, the page can have two frames: look in each.
      const drawn = () =>
        expect
          .poll(
            async () =>
              (
                await Promise.all(
                  page.frames().map((frame) =>
                    frame
                      .locator('#there')
                      .isVisible()
                      .catch(() => false),
                  ),
                )
              ).includes(true),
            { timeout: 20_000 },
          )
          .toBe(true);
      await told('an HTML page is drawn, also after a switch', async () => {
        await drawn();
        await go(b);
        await go(html);
        await drawn();
      });
      await told('the serve restarts while a page is hidden, and both pages go on', async () => {
        await go(b);
        await restartColab(world, door);
        batch(a.pageId, [
          { op: 'text', id: a.first, replace: { find: 'Twice', with: 'After the restart' } },
        ]);
        await expect(page.locator('.status.live')).toHaveCount(1, { timeout: 60_000 });
        await go(a);
        await expect(block(page, a.first)).toContainText('After the restart');
        await expect
          .poll(async () => composerText(await annotationInput(panel)))
          .toContain('Not sent yet 還沒送出');
      });
      expect(faults).toEqual([]);
    });
  });
