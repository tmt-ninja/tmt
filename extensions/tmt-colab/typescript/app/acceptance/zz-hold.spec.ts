// @ts-nocheck
import { expect, test } from '@playwright/test';
import { appendFileSync, mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { execFile, execFileSync } from 'node:child_process';
import { promisify } from 'node:util';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import { startDoor, pairBrowser } from './harness/browser.js';
import { freePort } from './harness/ask.js';
test.afterEach(disposeActiveWorlds);
const out = process.env.SPEED_DIR;
const ROUNDS = Number(process.env.ROUNDS ?? 10);
const WORDS = 'The project has a long list of people who review these notes every week. '.repeat(4);
test('what holds while the rest is drawn', async () => {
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
      return { id: p.pageId, path: p.path, name, ids };
    };
    const size = Number(process.env.TABS);
    const a = make('LargeA', size);
    const b = make('LargeB', size);
    const owner = await pairBrowser(world, 'holds', { talk: true });
    const cpu = Number(process.env.CPU);
    const say = (what, value) => {
      console.log('HOLD ' + what + ' ' + JSON.stringify(value));
      appendFileSync(join(out, 'holds.jsonl'), JSON.stringify({ what, value }) + '\n');
    };
    const textOf = (d, id) => {
      const read = cli('block', 'ls', d.id);
      return JSON.stringify((read.blocks ?? read).find((block) => block.id === id)?.text ?? '');
    };
    /** A page left in its middle, come back to: `act` runs in the first frame that shows it. */
    const visit = async (name, act, after, first = false) => {
      const page = await owner.context.newPage();
      try {
        await page.setViewportSize({ width: 1440, height: 900 });
        const url = new URL(a.path, door.origin);
        url.searchParams.set('tabs', '-,' + b.id);
        await page.goto(url.href);
        const whole = (d) =>
          page.waitForFunction(
            ([n, size]) =>
              document.querySelector('[data-block-id]')?.textContent?.startsWith(n + ' 0.') &&
              document.querySelectorAll('[data-block-id]').length === size,
            [d.name, size],
            { timeout: 30_000 },
          );
        await whole(a);
        await expect(page.locator('.page-connection .status-label')).toHaveText('Live', {
          timeout: 60_000,
        });
        const cdp = await owner.context.newCDPSession(page);
        if (!first) {
          await page.evaluate(() => {
            const blocks = document.querySelectorAll('[data-block-id]');
            blocks[Math.floor(blocks.length / 2)].scrollIntoView({ block: 'center' });
          });
          await page.locator(`[data-document-tab="${b.id}"]`).click();
          await whole(b);
          await page.waitForTimeout(1500);
        }
        const target = first ? b : a;
        await cdp.send('Emulation.setCPUThrottlingRate', { rate: cpu });
        await page.evaluate(
          ({ name, act }) => {
            const log = (window.log = { frames: [], keys: 0 });
            let watched, seen;
            requestAnimationFrame(function read() {
              const blocks = document.querySelectorAll('[data-block-id]');
              if (blocks[0]?.textContent.startsWith(name + ' ')) {
                // After a jump the block that is in the window then is the one that must stay.
                if ((act === 'up' || act === 'down') && log.frames.length === 4) {
                  watched = undefined;
                  log.from = 4;
                }
                const mid = [...blocks].find(
                  (x) => x.getBoundingClientRect().top > innerHeight / 3,
                );
                watched ??= mid?.dataset.blockId;
                const at = watched && document.querySelector(`[data-block-id="${watched}"]`);
                const under = [150, 450, 800].map(
                  (y) =>
                    !!document.elementFromPoint(innerWidth / 2, y)?.closest('.tmt-block-later'),
                );
                log.frames.push([
                  Math.round(performance.now()),
                  blocks.length,
                  Math.round((at?.getBoundingClientRect().top ?? NaN) * 10) / 10,
                  document.scrollingElement.scrollHeight,
                  Math.round(scrollY),
                  under.some(Boolean),
                ]);
                if (!seen) {
                  seen = true;
                  if (act === 'up') scrollTo(0, 2000);
                  if (act === 'down') scrollTo(0, 30000);
                  if (act === 'find') {
                    dispatchEvent(new KeyboardEvent('keydown', { key: 'f', ctrlKey: true }));
                    log.found = document.querySelectorAll('[data-block-id]').length;
                  }
                }
              }
              requestAnimationFrame(read);
            });
          },
          { name: target.name, act },
        );
        const press = page.locator(`[data-document-tab="${target.id}"]`).click();
        const result = await after?.(page, target, whole, press);
        await press;
        await whole(target);
        await page.waitForTimeout(500);
        const frames = await page.evaluate(() => window.log.frames);
        const from = await page.evaluate(() => window.log.from ?? 0);
        const tops = frames
          .slice(from)
          .map((f) => f[2])
          .filter((t) => t !== null);
        const heights = frames.map((f) => f[3]);
        say(name, {
          firstBlocks: frames[0][1],
          completeAfter: frames.find((f) => f[1] === size)?.[0] - frames[0][0],
          moved: Math.max(...tops) - Math.min(...tops),
          heights: [heights[0], Math.min(...heights), Math.max(...heights), heights.at(-1)],
          blankFrames: frames.filter((f) => f[5]).length,
          longestGap: Math.max(...frames.slice(1).map((f, n) => f[0] - frames[n][0])),
          scrolls: [frames[0][4], frames.at(-1)[4]],
          result,
        });
      } catch (error) {
        say(name, { error: String(error).slice(0, 600) });
        await page.screenshot({ path: join(out, `hold-${name}.png`) }).catch(() => {});
      }
      await page.close();
    };
    for (let round = 0; round < 3; round++) {
      await visit(`return, nothing done ${round}`);
      await visit(`first visit, nothing done ${round}`, undefined, undefined, true);
      await visit(`return, jumps far up at once ${round}`, 'up');
      await visit(`first visit, jumps far down at once ${round}`, 'down', undefined, true);
      await visit(
        `return, wheel at once ${round}`,
        undefined,
        async (page, target, whole, press) => {
          await page.mouse.move(700, 500);
          await press;
          for (let n = 0; n < 12; n++) await page.mouse.wheel(0, 1500);
        },
      );
      await visit(`return, find key at once ${round}`, 'find', async (page, target, whole) => {
        await whole(target);
        return page.evaluate(() => window.log.found);
      });
      await visit(
        `return, select all at once ${round}`,
        undefined,
        async (page, target, whole, press) => {
          await press;
          await page.waitForFunction((n) => window.log.frames.length > 0, null);
          await page
            .locator('[data-block-id]')
            .nth(3)
            .click({ modifiers: ['Shift'] });
          await page.keyboard.press('Escape');
          await page.keyboard.press('ControlOrMeta+a');
          await page.keyboard.press('ControlOrMeta+a');
          await whole(target);
          return page.evaluate(() => [
            document.querySelectorAll('[data-block-id][data-selected]').length,
            String(getSelection()).length,
          ]);
        },
      );
      await visit(
        `return, types at once ${round}`,
        undefined,
        async (page, target, whole, press) => {
          await press;
          await page.waitForFunction(() => window.log.frames.length > 0);
          const id = await page.evaluate(() => {
            const block = [...document.querySelectorAll('[data-block-id]')].find(
              (x) => x.getBoundingClientRect().top > 300,
            );
            return block.dataset.blockId;
          });
          const mark = `Zq${round}`;
          const box = await page.locator(`[data-block-id="${id}"]`).boundingBox();
          await page.mouse.click(box.x + 200, box.y + 14);
          await page.keyboard.type(mark);
          await expect
            .poll(() => (textOf(target, id) ?? '').split(mark).length - 1, { timeout: 20_000 })
            .toBe(1);
          return 'the letters are stored once';
        },
      );
      await visit(
        `return, an agent changes a block that waits ${round}`,
        undefined,
        async (page, target, whole, press) => {
          const id = target.ids[20 + round];
          const mark = `agent ${round}`;
          const add = (text) =>
            cli('block', 'insert', target.id, '--type', 'paragraph', '--text', text, '--after', id);
          add(`${mark} new`);
          await press;
          add(`${mark} second`);
          let found;
          try {
            await expect(page.getByText(`${mark} second`)).toHaveCount(1, { timeout: 20_000 });
            await page.waitForFunction(
              (n) => document.querySelectorAll('[data-block-id]').length === n,
              size + 2,
              { timeout: 20_000 },
            );
            found = [
              await page.getByText(`${mark} new`).count(),
              await page.getByText(`${mark} second`).count(),
            ];
          } finally {
            // The other visits count the page's blocks.
            const rows = cli('block', 'ls', target.id);
            for (const block of (rows.blocks ?? rows).filter((x) =>
              JSON.stringify(x.text ?? '').includes(mark),
            ))
              cli('block', 'delete', target.id, block.id);
          }
          return found;
        },
      );
      await visit(
        `return, an agent writes while blocks wait ${round}`,
        undefined,
        async (page, target, whole, press) => {
          const later = (...args) =>
            promisify(execFile)(world.binaries.colab, [...args, '--json'], { env: person });
          const at = [30 + round, 298];
          const [far, close] = at.map((n) => target.ids[n]);
          await press;
          await page.waitForFunction(() => window.log.frames.length > 0);
          const mark = `late${round}x`;
          const writes = at.map((n) =>
            later(
              'block',
              'text',
              target.id,
              target.ids[n],
              '--find',
              `LargeA ${n}.`,
              '--replace',
              `LargeA ${n}. ${mark}`,
            ),
          );
          const waited = await page.evaluate(
            () => document.querySelectorAll('[data-block-id]').length,
          );
          await Promise.all(writes);
          const landed = await page.evaluate(
            () => document.querySelectorAll('[data-block-id]').length,
          );
          const seen = (id) =>
            page
              .locator(`[data-block-id="${id}"]`)
              .evaluate((node, mark) => node.textContent.split(mark).length - 1, mark);
          await expect.poll(() => seen(far), { timeout: 20_000 }).toBe(1);
          await expect.poll(() => seen(close), { timeout: 20_000 }).toBe(1);
          return { blocksWhenSent: waited, blocksWhenStored: landed };
        },
      );
    }
  });
});
