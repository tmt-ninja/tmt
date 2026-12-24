// @ts-nocheck: a diagnosis on a throwaway branch, never to merge (#9038).
import { execFile } from 'node:child_process';
import { appendFileSync, mkdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { freePort } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

// Why does the first opening of a page connect twice, each time from nothing? Every connection of each
// of 15 fresh worlds with its frames and errors. It counts and tells; it asserts nothing about the number.
test.skip(process.env.TWICE !== 'true', 'only when asked for');
test.afterEach(disposeActiveWorlds);
const out = process.env.SPEED_DIR!;
const counts = [];
for (let round = 0; round < 15; round++)
  test(`first opening, ${round}`, async () => {
    test.setTimeout(60_000);
    mkdirSync(out, { recursive: true });
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const owner = await pairBrowser(world, 'owner');
      const { TMT_AGENT: _, ...person } = world.env();
      const colab = async (...args) =>
        JSON.parse((await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env: person })).stdout);
      const plan = await colab('page', 'create', '--title', 'Plan', '--no-open');
      const notes = await colab('page', 'create', '--title', 'Notes', '--no-open');
      await colab('block', 'insert', plan.pageId, '--type', 'paragraph', '--text', 'The first plan');
      await colab('block', 'insert', notes.pageId, '--type', 'paragraph', '--text', 'The first note');
      const page = await owner.context.newPage();
      const began = Date.now();
      const seen = [];
      const say = (line) => seen.push(`${String(Date.now() - began).padStart(5)} ${line}`);
      let sockets = 0;
      let hellos = 0;
      page.on('console', (line) => say(`console ${line.type()} ${line.text().slice(0, 300)}`));
      page.on('pageerror', (error) => say(`PAGE ERROR ${String(error).slice(0, 300)}`));
      page.on('framenavigated', (frame) => frame === page.mainFrame() && say(`navigated ${new URL(frame.url()).pathname}${new URL(frame.url()).search ? '?…' : ''}`));
      page.on('websocket', (socket) => {
        const n = ++sockets;
        say(`#${n} open`);
        const tell = (way) => ({ payload }) => {
          let frame = { type: `binary ${payload.length}` };
          if (typeof payload === 'string')
            try {
              frame = JSON.parse(payload);
            } catch {}
          if (way === '>' && frame.type === 'hello' && frame.page === plan.pageId) hellos += 1;
          say(`#${n} ${way} ${frame.type} ${frame.page === plan.pageId ? 'plan' : ''} ${frame.code ?? ''} ${frame.cursors ? `cursors ${frame.cursors.length}` : ''} ${frame.reason ?? ''}`);
        };
        socket.on('framesent', tell('>'));
        socket.on('framereceived', tell('<'));
        socket.on('close', () => say(`#${n} closed`));
        socket.on('socketerror', (error) => say(`#${n} error ${error}`));
      });
      const url = new URL(plan.path, door.origin);
      url.searchParams.set('tabs', `-,${notes.pageId}`);
      await page.goto(url.href);
      await expect(page.locator('[data-block-id]').filter({ hasText: 'The first plan' })).toBeVisible();
      say('visible');
      await page.waitForTimeout(1500);
      counts.push(hellos);
      writeFileSync(join(out, `twice-${round}-${hellos}.txt`), seen.join('\n'));
      if (round < 4 || hellos !== counts[0]) console.log(`ROUND ${round} HELLOS ${hellos}\n${seen.join('\n')}`);
      if (round === 14 && process.env.GITHUB_STEP_SUMMARY)
        appendFileSync(process.env.GITHUB_STEP_SUMMARY, `First openings, connections to the page in each: ${counts.join(', ')}\n\n`);
      await page.close();
    });
  });
