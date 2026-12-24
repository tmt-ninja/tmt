// @ts-nocheck: the seed of a measurement on a throwaway branch, never to merge (#9038).
import { execFile } from 'node:child_process';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, type Page } from '@playwright/test';
import { pairBrowser, startDoor } from './browser.js';
import { freePort } from './ask.js';

const WORDS = 'The words of a page that a team has kept for some weeks. '.repeat(80).slice(0, 3400);
const TEXT = 'A sentence of the plan that somebody wrote and somebody else changed later. '.repeat(40);

/** The page's own comment binding, found from the drawn tree: no other way in is this quick. */
async function seed(page: Page, threads: number, long: number, each: number) {
  return page.evaluate(
    async ({ threads, long, each, WORDS }) => {
      const find = (): any => {
        const seen = new Set<unknown>();
        const look = (value: any, depth: number): any => {
          if (!value || typeof value !== 'object' || seen.has(value) || depth > 4) return;
          if (value instanceof Node || value === window) return;
          seen.add(value);
          const own = value.discussion;
          if (own && typeof own.reply === 'function' && typeof own.create === 'function') return own;
          for (const key of Object.keys(value)) {
            if (key === '_owner' || key === 'return' || key === 'stateNode') continue;
            let next;
            try {
              next = value[key];
            } catch {
              continue;
            }
            const found = look(next, depth + 1);
            if (found) return found;
          }
        };
        for (const node of document.querySelectorAll('*')) {
          const key = Object.keys(node).find((name) => name.startsWith('__reactFiber$'));
          let fiber = key && (node as any)[key];
          while (fiber) {
            const found = look(fiber.memoizedProps, 0);
            if (found) return found;
            fiber = fiber.return;
          }
        }
      };
      const errors: string[] = [];
      let made = 0;
      // The walk through the tree is slow on a large page: once, and again only after an error.
      let held: any;
      const binding = () => (held ??= find());
      const until = performance.now() + 12 * 60_000;
      const tell = setInterval(
        () => console.log(`SEED ${made} in ${Math.round(performance.now() / 1000)} s, ${errors.length} errors ${errors.at(-1) ?? ''}`),
        15_000,
      );
      const retry = async <T>(run: () => Promise<T>): Promise<T> => {
        for (let turn = 0; ; turn++)
          try {
            const value = await run();
            made += 1;
            return value;
          } catch (error) {
            held = undefined;
            if (errors.length < 50) errors.push(String(error));
            if (turn > 8) throw error;
            await new Promise((done) => setTimeout(done, 300 * (turn + 1)));
          }
      };
      const started = performance.now();
      const refs: any[] = [];
      for (let at = 0; at < threads; at++)
        refs.push((await retry(() => binding().create(`Thread ${at}. ${WORDS}`, null))) as any);
      // The store takes about one a second: the long thread first, then the others side by side.
      for (let n = 1; n < long && performance.now() < until; n++)
        await retry(() => binding().reply(refs[0].thread, `Reply ${n}. ${WORDS}`));
      let next = 1;
      await Promise.all(
        Array.from({ length: 6 }, async () => {
          while (next < refs.length && performance.now() < until) {
            const at = next++;
            for (let n = 1; n < each && performance.now() < until; n++)
              await retry(() => binding().reply(refs[at].thread, `Reply ${n}. ${WORDS}`));
          }
        }),
      );
      clearInterval(tell);
      return { made, errors, seconds: (performance.now() - started) / 1000 };
    },
    { threads, long, each, WORDS },
  );
}


const card = (n) =>
  `<div style="padding:12px;border:1px solid #ccc;border-radius:8px;display:flex;gap:8px"><b>Row ${n}</b><span>Some words that describe the row</span><button>Open</button></div>`;

// Taken from the test of QA (stress/tab-switch.spec.ts), so that both measure the same page.
/** A page as people have them: mostly text, with tables, code, charts, diagrams and mockups. */
export function large(n, BLOCKS = 600) {
  const first = crypto.randomUUID();
  const ops = [];
  const add = (type, text?, props?, id = crypto.randomUUID()) => {
    ops.push({ op: 'insert', id, type, ...(text ? { text } : {}), ...(props ? { props } : {}) });
    return id;
  };
  add('paragraph', `Large${n} 0. First words of the page`, undefined, first);
  for (let i = 1; ops.length < BLOCKS; i += 1) {
    if (i % 60 === 7)
      add('chart', undefined, {
        kind: 'bar',
        title: `Chart ${i}`,
        categories: ['Mon', 'Tue', 'Wed'],
        series: [{ name: 'Runs', values: [i, 40, 90] }],
      });
    // NO_DIAGRAMS: a line of text stands in each diagram's place, so the count of blocks is the same.
    else if (i % 120 === 31 && process.env.NO_DIAGRAMS !== 'true')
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

/** Five kinds of page and three small ones, in a private world: `Text`, `Comments` (131 threads, 541
 * comments), `Pictures`, `Mockups`, `HTML`, `Small1` to `Small3`. Each page's first block starts with
 * `<name> 0`; the HTML page's heading is `#measured`. `fewComments` is for a quick trial. */
export async function buildTabWorld(world, { fewComments = false, large: onlyLarge = false } = {}) {
  const door = await startDoor(world, await freePort());
  const owner = await pairBrowser(world, 'owner', { talk: true });
  const { TMT_AGENT: _, ...person } = world.env();
  const colab = async (...args) =>
    JSON.parse((await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env: person, maxBuffer: 1 << 26 })).stdout);
  const pages = {};
  const create = async (name, ...more) => {
    const { pageId, path } = await colab('page', 'create', ...more, '--title', name, '--no-open');
    pages[name] = { id: pageId, path };
    return pageId;
  };
  const insert = (id, type, ...more) => colab('block', 'insert', id, '--type', type, ...more);
  const write = async (name, count, size, every = 0, extra = async (_n) => {}) => {
    const id = pages[name]?.id ?? (await create(name));
    for (let at = 0; at < count; at++) {
      if (at % 9 === 0) await insert(id, 'heading', '--props', '{"level":2}', '--text', `${name} ${at}. A part of the page`);
      else await insert(id, 'paragraph', '--text', `${name} ${at}. ${TEXT.slice(0, size)}`);
      if (every && at % every === 1) await extra((at - 1) / every);
    }
    pages[name].what = `${count} text blocks`;
  };
  if (onlyLarge) {
    if(process.env.FRAMES_ONLY==='yes')for (const n of [1, 2]) {
      const id = await create(`Large${n}`);
      const { ops } = large(n);
      for (let from = 0; from < ops.length; from += 250) {
        const file = join(world.root, `large-${n}-${from}.json`);
        writeFileSync(file, JSON.stringify(ops.slice(from, from + 250)));
        await colab('block', 'batch', id, '--file', file);
      }
      pages[`Large${n}`].what = process.env.NO_DIAGRAMS === 'true' ? '600 blocks, the page of QA without its diagrams' : '600 blocks of all kinds, the page of QA';
    }
    if(process.env.FRAMES_ONLY!=='yes')for (const n of [1,2]) await write('Small'+n,30,400);
    return { door, owner, pages };
  }
  await write('Text', 135, 2100);
  await write('Comments', 90, 1500);
  const id = await create('Pictures');
  const drawing = await owner.context.newPage();
  await drawing.setViewportSize({ width: 1600, height: 1000 });
  const pictures = [];
  for (let n = 0; n < 12; n++) {
    await drawing.setContent(`<body style="margin:0"><canvas width=1600 height=1000></canvas>`);
    await drawing.evaluate((n) => {
      const at = document.querySelector('canvas').getContext('2d');
      for (let k = 0; k < 4000; k++) {
        at.fillStyle = `hsl(${(k * 37 + n * 30) % 360} 60% ${30 + (k % 50)}%)`;
        at.fillRect((k * 131) % 1600, (k * 71) % 1000, 40 + (k % 90), 30 + (k % 60));
      }
    }, n);
    const file = join(world.root, `picture-${n}.png`);
    await drawing.screenshot({ path: file });
    pictures.push((await colab('attachment', 'attach', id, file)).attachment.attachmentId);
  }
  await drawing.close();
  await write('Pictures', 36, 400, 3, (n) =>
    insert(id, 'image', '--props', JSON.stringify({ images: [{ src: `colab-attachment:${pictures[n]}`, alt: `Picture ${n}` }] })));
  const mock = await create('Mockups');
  await write('Mockups', 40, 1200, 4, () =>
    insert(mock, 'mockup', '--props', JSON.stringify({ markup: Array.from({ length: 100 }, (_, n) => card(n)).join(''), preset: '390' })));
  const html = join(world.root, 'page.html');
  writeFileSync(html, `<h1 id="measured">HTML 0</h1>${Array.from({ length: 100 }, (_, n) => `<h2>Part ${n}</h2><p>${TEXT.slice(0, 2000)}</p>`).join('')}`);
  await create('HTML', '--html', '--reason', 'A measurement of an HTML page', '--file', html);
  for (let n = 1; n <= 3; n++) await write(`Small${n}`, 30, 400);
  const page = await owner.context.newPage();
  page.on('console', (line) => line.text().startsWith('SEED') && console.log(line.text()));
  await page.goto(new URL(pages.Comments.path, door.origin).href);
  await expect(page.locator('[data-block-id]').first()).toBeVisible({ timeout: 60_000 });
  await page.waitForTimeout(1500);
  const seeded = await (fewComments ? seed(page, 6, 4, 2) : seed(page, 131, 281, 2));
  console.log('SEEDED', JSON.stringify(seeded).slice(0, 300));
  expect(seeded.made).toBe(fewComments ? 6 + 3 + 5 : 131 + 280 + 130);
  await page.close();
  pages.Comments.what += `, ${fewComments ? 6 : 131} threads, ${seeded.made} comments of 3,400 characters`;
  pages.Pictures.what += ', 12 PNG pictures of 1600 x 1000';
  pages.Mockups.what += ', 10 mockups of 100 rows';
  pages.HTML.what = 'one HTML document of 100 parts, about 200 KB';
  return { door, owner, pages };
}
