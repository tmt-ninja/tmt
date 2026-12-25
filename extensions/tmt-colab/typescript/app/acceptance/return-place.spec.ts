import { execFile } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { freePort } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';

test.afterEach(disposeActiveWorlds);

const WORDS = 'A sentence that fills the page a little more. '.repeat(6);
const SIZE = 200;
/** Where in the page the window stands. */
const AT = 100;

interface Frame {
  drawn: number;
  /** The held block's top in the window. */
  top: number | undefined;
}

/** #9038: a tab goes back to the block that was in the window, also when the page changed above it
 * while another tab showed. No frame shows it anywhere else, from the first to the whole page. */
for (const { width, height } of [
  { width: 1440, height: 900 },
  { width: 390, height: 844 },
])
  test(`a return holds on to the block in the window while its page changed, ${width}px wide`, async () => {
    test.setTimeout(180_000);
    await withWorld(async (world) => {
      const door = await startDoor(world, await freePort());
      const owner = await pairBrowser(world, 'owner', { talk: true });
      const { TMT_AGENT: _, ...person } = world.env();
      const colab = async (...args: string[]) =>
        JSON.parse(
          (await promisify(execFile)(world.binaries.colab, [...args, '--json'], { env: person }))
            .stdout,
        );
      const batch = async (id: string, ops: object[]) => {
        const file = join(world.root, `${randomUUID()}.json`);
        writeFileSync(file, JSON.stringify(ops));
        await colab('block', 'batch', id, '--file', file);
      };
      /** Paragraphs, with a heading, to-dos, a list and code among them. */
      const kind = (n: number) => {
        if (n % 20 === 0) return { type: 'heading', props: { level: 2 }, text: `Part ${n}` };
        if (n % 20 === 5 || n % 20 === 6) return { type: 'todo', text: `Task ${n}` };
        if (n % 20 === 11 || n % 20 === 12)
          return { type: 'list', props: { style: 'bullet', indent: 0 }, text: `Item ${n}` };
        if (n % 20 === 15) return { type: 'code', text: `const n = ${n};\nreturn n;\n` };
        return { type: 'paragraph', text: `Block ${n}. ${WORDS.slice(0, 40 + ((n * 37) % 230))}` };
      };
      const make = async (title: string) => {
        const ids = Array.from({ length: SIZE }, () => randomUUID());
        const page = await colab('page', 'create', '--title', title, '--no-open', '--structured');
        for (let from = 0; from < SIZE; from += 100)
          await batch(
            page.pageId,
            ids.slice(from, from + 100).map((id, n) => ({ op: 'insert', id, ...kind(from + n) })),
          );
        return { id: page.pageId as string, path: page.path as string, title, ids };
      };
      const plan = await make('Plan');
      const notes = await make('Notes');

      const page = await owner.context.newPage();
      page.setDefaultTimeout(20_000);
      await page.setViewportSize({ width, height });
      const url = new URL(plan.path, door.origin);
      url.searchParams.set('tabs', `-,${notes.id}`);
      await page.goto(url.href);
      const blocks = page.locator('.structured-page-stage [data-block-id]');
      const press = async ({ id, title }: { id: string; title: string }) => {
        const tab = page.locator(`[data-document-tab="${id}"]`);
        if (await tab.isVisible()) return tab.click();
        await page.getByRole('button', { name: '2 tabs', exact: true }).click();
        await page
          .getByRole('dialog', { name: '2 tabs' })
          .getByRole('button', { name: title, exact: true })
          .click();
      };
      const whole = async (last: string, count: number) => {
        await expect(page.locator(`[data-block-id="${last}"]`)).toBeAttached();
        await expect(blocks).toHaveCount(count);
      };
      await whole(plan.ids.at(-1)!, SIZE);

      let count = SIZE;
      const added = (n: number, after: string) => {
        count += n;
        return Array.from({ length: n }, (_, n) => ({
          op: 'insert',
          id: randomUUID(),
          after,
          type: 'paragraph',
          text: `Added ${n}. ${WORDS}`,
        }));
      };
      const remove = async (...gone: number[]) => {
        count -= gone.length;
        for (const n of gone) await colab('block', 'delete', plan.id, plan.ids[n]!);
      };
      /** What happens to the page meanwhile, and the block that is held: the one at the window's
       * top, or the next one, which takes its place when that one is gone. */
      const changes: [what: string, change: () => Promise<unknown>, held?: number][] = [
        ['nothing', async () => {}],
        ['blocks added far above', () => batch(plan.id, added(12, plan.ids[3]!))],
        ['blocks added just above', () => batch(plan.id, added(4, plan.ids[AT - 1]!))],
        ['blocks removed above', () => remove(10, 11, 13, AT - 2)],
        [
          'a heading above changed and a block moved up',
          () =>
            batch(plan.id, [
              { op: 'props', id: plan.ids[40], set: { level: 3 } },
              { op: 'move', id: plan.ids[150], after: plan.ids[20] },
            ]),
        ],
        ['the block itself removed', () => remove(AT), AT + 1],
      ];
      for (const [what, change, held = AT] of changes)
        await test.step(what, async () => {
          // The block starts above the window's top: the offset inside it counts too.
          const before = await page.evaluate((id) => {
            const node = document.querySelector(`[data-block-id="${id}"]`)!;
            scrollBy({ top: node.getBoundingClientRect().top + 9, behavior: 'instant' });
            return node.getBoundingClientRect().top;
          }, plan.ids[AT]!);
          const from = held === AT ? before : 0;
          await press(notes);
          await whole(notes.ids.at(-1)!, SIZE);
          await change();
          await page.evaluate((id) => {
            const frames: Frame[] = [];
            Object.assign(window, { frames });
            requestAnimationFrame(function read() {
              // After this frame's own work, so what the person sees.
              const channel = new MessageChannel();
              channel.port1.onmessage = () => {
                const drawn = document.querySelectorAll('.structured-page-stage [data-block-id]');
                const node = document.querySelector(`[data-block-id="${id}"]`);
                if (node || frames.length)
                  frames.push({ drawn: drawn.length, top: node?.getBoundingClientRect().top });
                requestAnimationFrame(read);
              };
              channel.port2.postMessage(0);
            });
          }, plan.ids[held]!);
          await press(plan);
          await whole(plan.ids.at(-1)!, count);
          await page.evaluate(
            () =>
              new Promise((done) =>
                requestAnimationFrame(() => requestAnimationFrame(() => done(0))),
              ),
          );
          const frames = await page.evaluate(
            () => (window as unknown as { frames: Frame[] }).frames,
          );
          // The page came in pieces, and stood still through all of them.
          expect(frames[0]!.drawn, 'drawn at first').toBeLessThan(count);
          expect(frames.at(-1)!.drawn, 'drawn at last').toBe(count);
          const off = frames.map(({ top }) =>
            top === undefined ? Infinity : Math.abs(top - from),
          );
          expect(Math.max(...off), JSON.stringify(frames.slice(0, 12))).toBeLessThanOrEqual(1);
        });
    });
  });
