// @ts-nocheck: a measurement on a throwaway branch, never to merge (#9038, #9073).
import { execFile, execFileSync } from 'node:child_process';
import { appendFileSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { freePort } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

// What a kept page really holds, and whether a page that is thrown out is really released: the memory
// of the renderer process and the number of Workers while 30 pages are visited once each, then while
// the last two are visited in turns. Against the base, which keeps none, the difference is the cost.
test.skip(process.env.KEPT !== 'true', 'only when asked for');
test.afterEach(disposeActiveWorlds);
const out = process.env.SPEED_DIR!;
const PAGES = Number(process.env.KEPT_PAGES ?? 9);
const TURNS = PAGES;
const SENTENCE = 'A sentence of the plan that somebody wrote and somebody else changed later. '.repeat(40);
const KINDS = { small: [30, 40], big: [600, 2100] };

/** Proportional memory of all renderers of this profile, in MiB. */
function renderers(profile) {
  const list = execFileSync('ps', ['-A', '-ww', '-o', 'pid=,ppid=,args='], { encoding: 'utf8' }).trim().split('\n').map((line) => {
    const [, pid, parent, args] = line.match(/^\s*(\d+)\s+(\d+)\s+(.*)$/)!;
    return { pid: Number(pid), parent: Number(parent), args };
  });
  const tree = list.filter((one) => one.args.split(' ').includes(`--user-data-dir=${profile}`) && !one.args.includes('--type='));
  expect(tree).toHaveLength(1);
  for (const parent of tree) tree.push(...list.filter((one) => one.parent === parent.pid));
  let sum = 0;
  for (const { pid } of tree.filter((one) => one.args.includes('--type=renderer')))
    try {
      // A trial on a Mac: resident memory only shows that the test runs.
      if (process.platform === 'darwin') sum += Number(execFileSync('ps', ['-o', 'rss=', '-p', String(pid)], { encoding: 'utf8' }));
      else sum += Number(readFileSync(`/proc/${pid}/smaps_rollup`, 'utf8').match(/^Pss:\s+(\d+)/m)![1]);
    } catch (error) {
      if (error.code !== 'ENOENT') throw error;
    }
  return Math.round(sum / 102.4) / 10;
}

for (const [kind, [blocks, size]] of Object.entries(KINDS))
  test(`what a kept page holds: ${kind}`, async () => {
    test.setTimeout(30 * 60_000);
    mkdirSync(out, { recursive: true });
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const owner = await pairBrowser(world, 'owner');
      const { TMT_AGENT: _, ...person } = world.env();
      const colab = async (...args) =>
        JSON.parse((await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env: person, maxBuffer: 1 << 26 })).stdout);
      const pages = [];
      for (let at = 0; at < PAGES; at++) {
        const { pageId, path } = await colab('page', 'create', '--title', `Page ${at}`, '--no-open');
        const ops = Array.from({ length: blocks }, (_, n) => ({ op: 'insert', id: crypto.randomUUID(), type: 'paragraph', text: `Page ${at}: ${n}. ${SENTENCE.slice(0, size)}` }));
        // One update holds at most 256 KiB.
        for (let from = 0; from < ops.length; from += 40) {
          const file = join(world.root, `page-${at}-${from}.json`);
          writeFileSync(file, JSON.stringify(ops.slice(from, from + 40)));
          await colab('block', 'batch', pageId, '--file', file);
        }
        pages.push({ id: pageId, path, at });
      }
      const page = await owner.context.newPage();
      for (const other of owner.context.pages()) if (other !== page) await other.close();
      // So wide that each of the 30 tabs is drawn and can be pressed.
      await page.setViewportSize({ width: 5000, height: 1000 });
      const cdp = await owner.context.newCDPSession(page);
      const url = new URL(pages[0].path, door.origin);
      url.searchParams.set('tabs', ['-', ...pages.slice(1).map((one) => one.id)].join(','));
      await page.goto(url.href);
      const shown = async (to) => {
        await page.waitForFunction(({ id, start }) =>
          document.querySelector('[data-document-tab][aria-selected="true"]')?.getAttribute('data-document-tab') === id &&
          document.querySelector('[data-block-id]')?.textContent?.startsWith(start) && document.querySelector('.status.live'),
        { id: to.id, start: `Page ${to.at}: 0` }, { timeout: 60_000, polling: 100 });
        // The old page's connection and the new page's last work end before memory is read.
        await page.waitForTimeout(700);
      };
      const rows = [];
      const read = async (phase, step) => {
        await cdp.send('HeapProfiler.collectGarbage');
        const { usedSize } = await cdp.send('Runtime.getHeapUsage');
        rows.push({ kind, phase, step, renderer: renderers(owner.profile), heap: Math.round(usedSize / 104857.6) / 10, workers: page.workers().length });
      };
      await shown(pages[0]);
      await read('each once', 0);
      for (const to of pages.slice(1)) {
        await page.locator(`[data-document-tab="${to.id}"]`).click({ timeout: 60_000 });
        await shown(to);
        await read('each once', to.at);
      }
      for (let turn = 1; turn <= TURNS; turn++) {
        const to = pages.at(turn % 2 ? -2 : -1);
        await page.locator(`[data-document-tab="${to.id}"]`).click({ timeout: 60_000 });
        await shown(to);
        await read('two in turns', turn);
      }
      writeFileSync(join(out, `kept-${kind}.json`), JSON.stringify(rows));
      const summary = `Memory while pages are visited, ${kind}, ${blocks} blocks\n\n| Step | Renderer MiB | JS heap MiB | Workers |\n| --- | --- | --- | --- |\n${rows.filter((_, n) => n % 5 === 0 || n === PAGES - 1 || n === rows.length - 1).map((one) => `| ${one.phase} ${one.step} | ${one.renderer} | ${one.heap} | ${one.workers} |`).join('\n')}\n\n`;
      console.log(summary);
      if (process.env.GITHUB_STEP_SUMMARY) appendFileSync(process.env.GITHUB_STEP_SUMMARY, summary);
    });
  });
