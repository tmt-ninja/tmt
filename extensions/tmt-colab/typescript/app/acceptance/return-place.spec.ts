import { execFile } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test } from '@playwright/test';
import { backToComments, discussionThread, openCard } from '../test/comments-region.js';
import { annotationInput, freePort } from './harness/ask.js';
import { pairBrowser, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';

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

/** Two open tabs of blocks, Plan and Notes; Plan shows. */
async function twoTabs(world: AcceptanceWorld, width: number, height: number) {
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
  return { owner, page, colab, batch, press, whole, plan, notes, url };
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
      const { page, colab, batch, press, whole, plan, notes } = await twoTabs(world, width, height);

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

/** #9038: whoever goes to a far block while the page is still being drawn gets there, and stays. */
test('a jump right after the page comes ends where it ends on the whole page', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    // Wide enough for the pinned outline beside the page and the open panel.
    const { owner, page, press, whole, plan, notes, url } = await twoTabs(world, 1800, 900);
    const FAR = 170;
    const HEADING = 180;
    const block = (n: number) => page.locator(`[data-block-id="${plan.ids[n]}"]`);
    // The outline stays open beside the page, and a comment on a far block is open in the panel.
    await page.locator('.page-outline-strip').hover();
    await page.getByRole('button', { name: 'Pin outline', exact: true }).click();
    await block(FAR).hover();
    await block(FAR).getByRole('button', { name: 'Comment on block', exact: true }).click();
    const compose = page.getByRole('dialog', { name: 'Annotate selection' });
    await (await annotationInput(compose)).fill('About the far block');
    await compose.getByRole('button', { name: /^(Send|Comment)$/ }).click();
    await expect(discussionThread(page)).toContainText('About the far block');
    await backToComments(page).click();
    await openCard(page, 'About the far block');
    const heading = page
      .getByRole('navigation', { name: 'Page outline' })
      .getByRole('button', { name: `Part ${HEADING}`, exact: false });
    const quote = page.getByRole('button', { name: /^Show in the page: / });
    const cdp = await owner.context.newCDPSession(page);
    const top = (n: number) =>
      page.evaluate(
        (id) => document.querySelector(`[data-block-id="${id}"]`)!.getBoundingClientRect().top,
        plan.ids[n]!,
      );
    for (const [what, control, target] of [
      ['the outline', heading, HEADING],
      ['a comment', quote, FAR],
    ] as const)
      await test.step(what, async () => {
        const toTop = () => page.evaluate(() => scrollTo({ top: 0, behavior: 'instant' }));
        await toTop();
        const at = (await control.boundingBox())!;
        const click = () => page.mouse.click(at.x + at.width / 2, at.y + at.height / 2);
        await click();
        await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(1000);
        const settled = await top(target);
        await toTop();
        await press(notes);
        await whole(notes.ids.at(-1)!, SIZE);
        await cdp.send('Emulation.setCPUThrottlingRate', { rate: 6 });
        await page.evaluate(() =>
          addEventListener(
            'click',
            () => Object.assign(window, { waiting: !!document.querySelector('.tmt-block-later') }),
            { capture: true },
          ),
        );
        await press(plan);
        await expect(block(0)).toBeAttached();
        await click();
        expect(await page.evaluate(() => (window as { waiting?: boolean }).waiting)).toBe(true);
        await expect.poll(() => page.evaluate(() => scrollY)).toBeGreaterThan(1000);
        expect(Math.abs((await top(target)) - settled), 'where it lands').toBeLessThanOrEqual(1);
        await whole(plan.ids.at(-1)!, SIZE);
        expect(Math.abs((await top(target)) - settled), 'where it stays').toBeLessThanOrEqual(1);
        await cdp.send('Emulation.setCPUThrottlingRate', { rate: 1 });
      });
    for (const [what, act] of [
      ['the pointer leaves the page', () => page.mouse.move(400, -10)],
      ['the key for Find', () => page.keyboard.press('ControlOrMeta+f')],
    ] as const)
      await test.step(`${what}: all blocks are there to be found`, async () => {
        await page.mouse.move(400, 400);
        await press(notes);
        await whole(notes.ids.at(-1)!, SIZE);
        await cdp.send('Emulation.setCPUThrottlingRate', { rate: 6 });
        await press(plan);
        await page.mouse.move(400, 400);
        await expect(block(0)).toBeAttached();
        const later = page.locator('.tmt-block-later');
        expect(await later.count()).toBeGreaterThan(0);
        await act();
        expect(await later.count()).toBe(0);
        await cdp.send('Emulation.setCPUThrottlingRate', { rate: 1 });
      });
    for (const [what, go] of [
      ['a reload', () => page.reload()],
      [
        'Back',
        async () => {
          await press(notes);
          await whole(notes.ids.at(-1)!, SIZE);
          await page.goBack();
        },
      ],
    ] as const)
      await test.step(`${what} keeps the place`, async () => {
        await block(AT).evaluate((node) => node.scrollIntoView({ block: 'start' }));
        const before = await top(AT);
        await go();
        await whole(plan.ids.at(-1)!, SIZE);
        await expect.poll(async () => Math.abs((await top(AT)) - before)).toBeLessThanOrEqual(1);
      });
    await test.step('an address that names a block', async () => {
      const other = await owner.context.newPage();
      await other.setViewportSize({ width: 1800, height: 900 });
      await other.goto(`${url.href}#block-${plan.ids[FAR]}`);
      const far = other.locator(`[data-block-id="${plan.ids[FAR]}"]`);
      await expect(far).toBeInViewport();
      const landed = (await far.boundingBox())!.y;
      await expect(other.locator('.structured-page-stage [data-block-id]')).toHaveCount(SIZE);
      expect(Math.abs((await far.boundingBox())!.y - landed)).toBeLessThanOrEqual(1);
      expect(landed).toBeGreaterThan(0);
      expect(landed).toBeLessThan(300);
    });
  });
});

/** #9038: nobody has measured the page yet. Its text stands still from the first frame, and the
 * page only grows while its blocks come, so the scrollbar goes one way. */
for (const { width, height } of [
  { width: 1440, height: 900 },
  { width: 390, height: 844 },
])
  test(`a first visit moves no text and only grows, ${width}px wide`, async () => {
    test.setTimeout(180_000);
    await withWorld(async (world) => {
      const { page, press, whole, notes } = await twoTabs(world, width, height);
      await page.evaluate((id) => {
        const frames: { drawn: number; top: number; height: number }[] = [];
        Object.assign(window, { frames });
        requestAnimationFrame(function read() {
          const channel = new MessageChannel();
          channel.port1.onmessage = () => {
            const node = document.querySelector(`[data-block-id="${id}"]`);
            const body = node?.closest<HTMLElement>('.tmt-block-doc-body');
            if (node && body)
              frames.push({
                drawn: body.querySelectorAll('[data-block-id]').length,
                top: node.getBoundingClientRect().top,
                height: body.offsetHeight,
              });
            requestAnimationFrame(read);
          };
          channel.port2.postMessage(0);
        });
      }, notes.ids[3]!);
      await press(notes);
      await whole(notes.ids.at(-1)!, SIZE);
      const frames = await page.evaluate(
        () =>
          new Promise<{ drawn: number; top: number; height: number }[]>((done) =>
            requestAnimationFrame(() =>
              requestAnimationFrame(() =>
                done(
                  (
                    window as unknown as {
                      frames: { drawn: number; top: number; height: number }[];
                    }
                  ).frames,
                ),
              ),
            ),
          ),
      );
      expect(frames[0]!.drawn).toBeLessThan(SIZE);
      const steps = frames.slice(1).map(({ height }, n) => height - frames[n]!.height);
      test.info().annotations.push({
        type: 'page height',
        description: `${frames[0]!.height} to ${frames.at(-1)!.height}, largest step ${Math.max(...steps)}`,
      });
      const heights = JSON.stringify(frames.map(({ drawn, height }) => [drawn, height]));
      console.log(`page height at ${width}: ${heights}`);
      expect(Math.min(...steps), heights).toBeGreaterThanOrEqual(0);
      const tops = frames.map(({ top }) => top);
      expect(Math.max(...tops) - Math.min(...tops)).toBeLessThanOrEqual(1);
    });
  });
