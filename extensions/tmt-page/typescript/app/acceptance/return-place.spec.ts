import { execFile } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test, type BrowserContext, type Page } from '@playwright/test';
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
  /** Some blocks are still to come. */
  later: boolean;
  /** The held block's top in the window. */
  top: number | undefined;
}

/** A picture of 640 by 360. */
async function drawing(context: BrowserContext) {
  const page = await context.newPage();
  const data = await page.evaluate(() => {
    const canvas = document.createElement('canvas');
    canvas.width = 640;
    canvas.height = 360;
    canvas.getContext('2d')!.fillRect(0, 0, 640, 180);
    return canvas.toDataURL('image/png').split(',')[1]!;
  });
  await page.close();
  return Buffer.from(data, 'base64');
}

/** Pictures, frames and diagrams near the window have their size. */
async function settle(page: Page) {
  const height = () => page.evaluate(() => document.body.scrollHeight);
  let before = -1;
  let same = 0;
  await expect
    .poll(
      async () => {
        const now = await height();
        same = now === before ? same + 1 : 0;
        before = now;
        return same;
      },
      { intervals: [100], timeout: 20_000 },
    )
    .toBeGreaterThanOrEqual(8);
}

/** `come` brings a page whose pieces stop as soon as its first blocks stand, as if the person were
 * that quick. The rooms of the others, until `goOn`. */
async function holdPieces(page: Page, come: () => Promise<unknown>) {
  await page.evaluate(() => {
    const own = window.requestAnimationFrame;
    const held: FrameRequestCallback[] = [];
    Object.assign(window, {
      goOn() {
        window.requestAnimationFrame = own;
        held.forEach((step) => own(step));
      },
    });
    new MutationObserver((_, seen) => {
      if (!document.querySelector('.tmt-block-later')) return;
      seen.disconnect();
      window.requestAnimationFrame = (step) => held.push(step);
    }).observe(document, { childList: true, subtree: true });
  });
  await come();
  await page.mouse.move(400, 400);
  const later = page.locator('.tmt-block-later');
  await expect(later.first()).toBeAttached();
  return later;
}
const goOn = (page: Page) => page.evaluate(() => (window as unknown as { goOn(): void }).goOn());

/** Two open tabs of blocks, Plan and Notes; Plan shows. `every`: with each kind of block that draws
 * itself late or holds others. */
async function twoTabs(world: AcceptanceWorld, width: number, height: number, every = false) {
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
  const kind = (n: number, picture?: string) => {
    if (picture) {
      const markup = `<h1>Screen ${n}</h1>${'<p>One row of the screen</p>'.repeat(8)}`;
      switch (n % 20) {
        case 2:
          return { type: 'mockup', props: { markup } };
        case 4:
          return { type: 'image', props: { images: [{ src: picture, alt: `Picture ${n}` }] } };
        case 8:
          return { type: 'table', props: { columns: [{ id: 'state', name: 'State' }] } };
        case 10:
          return {
            type: 'question',
            text: `Question ${n}?`,
            props: { kind: 'single', choices: ['Yes', 'No'], description: 'Why it matters.' },
          };
        case 13:
          return {
            type: 'mockup',
            props: { system: 'tmt-gui', markup: '<tmt-ui-button>Go</tmt-ui-button>' },
          };
        case 16:
          return { type: 'diagram', text: `flowchart LR\n  a${n}[Start] --> b${n}[End]` };
        case 18:
          return { type: 'card', props: { title: `Card ${n}` } };
        case 19:
          return { type: 'callout', text: `Note ${n}. ${WORDS}` };
      }
    }
    if (n % 20 === 0) return { type: 'heading', props: { level: 2 }, text: `Part ${n}` };
    if (n % 20 === 5 || n % 20 === 6) return { type: 'todo', text: `Task ${n}` };
    if (n % 20 === 11 || n % 20 === 12)
      return { type: 'list', props: { style: 'bullet', indent: 0 }, text: `Item ${n}` };
    if (n % 20 === 15) return { type: 'code', text: `const n = ${n};\nreturn n;\n` };
    return { type: 'paragraph', text: `Block ${n}. ${WORDS.slice(0, 40 + ((n * 37) % 230))}` };
  };
  const make = async (title: string) => {
    const ids = Array.from({ length: SIZE }, () => randomUUID());
    const page = await colab('create', '--title', title, '--no-open', '--structured');
    let picture: string | undefined;
    if (every) {
      const file = join(world.root, `${title}.png`);
      writeFileSync(file, await drawing(owner.context));
      picture = `colab-attachment:${(await colab('attachment', 'attach', page.pageId, file)).attachment.attachmentId}`;
    }
    for (let from = 0; from < SIZE; from += 50)
      await batch(
        page.pageId,
        ids.slice(from, from + 50).flatMap((id, at) => {
          const n = from + at;
          const block = { op: 'insert', id, ...kind(n, picture) };
          if (block.type === 'table')
            return [
              block,
              ...['Ready', 'Done', 'Open'].map((state) => ({
                op: 'table',
                id,
                action: 'add-row',
                row: randomUUID(),
                cells: { state },
              })),
            ];
          if (block.type === 'card')
            return [
              block,
              { op: 'insert', id: randomUUID(), parent: id, type: 'paragraph', text: WORDS },
            ];
          return [block];
        }),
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
  const press = async ({ id, title }: { id: string; title: string }) => {
    const tab = page.locator(`[data-document-tab="${id}"]`);
    if (await tab.isVisible()) return tab.click();
    await page.getByRole('button', { name: '2 tabs', exact: true }).click();
    await page
      .getByRole('dialog', { name: '2 tabs' })
      .getByRole('button', { name: title, exact: true })
      .click();
  };
  const whole = async ({ ids }: { ids: string[] }) => {
    await expect(page.locator(`[data-block-id="${ids.at(-1)}"]`)).toBeAttached();
    await expect(page.locator('.tmt-block-later')).toHaveCount(0);
  };
  await whole(plan);
  return { owner, page, colab, batch, press, whole, plan, notes, url };
}

/** #9038: a tab goes back to the block that was in the window, also when the page changed above it
 * while another tab showed. No frame shows it anywhere else, from the first to the whole page. */
for (const { width, height, every } of [
  { width: 1440, height: 900, every: false },
  { width: 390, height: 844, every: false },
  { width: 1440, height: 900, every: true },
])
  test(`a return holds on to the block in the window while its page changed, ${width}px wide${every ? ', every kind of block' : ''}`, async () => {
    test.setTimeout(240_000);
    await withWorld(async (world) => {
      const { page, colab, batch, press, whole, plan, notes } = await twoTabs(
        world,
        width,
        height,
        every,
      );
      if (every) await settle(page);

      const added = (n: number, after: string) =>
        Array.from({ length: n }, (_, n) => ({
          op: 'insert',
          id: randomUUID(),
          after,
          type: 'paragraph',
          text: `Added ${n}. ${WORDS}`,
        }));
      const remove = async (...gone: number[]) => {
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
          await whole(notes);
          await change();
          await page.evaluate((id) => {
            const frames: Frame[] = [];
            Object.assign(window, { frames });
            requestAnimationFrame(function read() {
              // After this frame's own work, so what the person sees.
              const channel = new MessageChannel();
              channel.port1.onmessage = () => {
                const later = !!document.querySelector('.tmt-block-later');
                const node = document.querySelector(`[data-block-id="${id}"]`);
                if (node || frames.length)
                  frames.push({ later, top: node?.getBoundingClientRect().top });
                requestAnimationFrame(read);
              };
              channel.port2.postMessage(0);
            });
          }, plan.ids[held]!);
          await press(plan);
          await whole(plan);
          if (every) await settle(page);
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
          expect(frames[0]!.later, 'some come later').toBe(true);
          expect(frames.at(-1)!.later, 'all have come').toBe(false);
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
    await page.getByRole('button', { name: 'Open outline column', exact: true }).click();
    await expect(page.getByRole('button', { name: 'Collapse outline column' })).toBeVisible();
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
        await whole(notes);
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
        await whole(plan);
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
        await whole(notes);
        const later = await holdPieces(page, () => press(plan));
        // A finger leaves the page with every touch, and draws nothing for it.
        await page.evaluate(() =>
          document.documentElement.addEventListener(
            'pointerleave',
            ({ pointerType }) => Object.assign(window, { left: pointerType }),
            { once: true },
          ),
        );
        await cdp.send('Input.dispatchTouchEvent', {
          type: 'touchStart',
          touchPoints: [{ x: 1700, y: 880 }],
        });
        await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
        await expect
          .poll(() => page.evaluate(() => (window as { left?: string }).left))
          .toBe('touch');
        expect(await later.count()).toBeGreaterThan(0);
        await act();
        expect(await later.count()).toBe(0);
        await expect(block(plan.ids.length - 1)).toBeAttached();
        await goOn(page);
      });
    await test.step('Back keeps the place', async () => {
      await block(AT).evaluate((node) => node.scrollIntoView({ block: 'start' }));
      const before = await top(AT);
      await press(notes);
      await whole(notes);
      await page.goBack();
      await whole(plan);
      await expect.poll(async () => Math.abs((await top(AT)) - before)).toBeLessThanOrEqual(1);
    });
    await test.step('an address that names a block', async () => {
      const other = await owner.context.newPage();
      await other.setViewportSize({ width: 1800, height: 900 });
      const named = new URL(url);
      named.searchParams.set('anchor', `block-${plan.ids[FAR]}`);
      await other.goto(named.href);
      const far = other.locator(`[data-block-id="${plan.ids[FAR]}"]`);
      await expect(far).toBeInViewport();
      const landed = (await far.boundingBox())!.y;
      await expect(other.locator('.structured-page-stage [data-block-id]')).toHaveCount(SIZE);
      expect(Math.abs((await far.boundingBox())!.y - landed)).toBeLessThanOrEqual(1);
      expect(landed).toBeGreaterThan(0);
      expect(landed).toBeLessThan(300);
      // Back goes to where the person was, not to the block that the address names.
      await other.evaluate(() => scrollBy({ top: -1500, behavior: 'instant' }));
      const depth = await other.evaluate(() => scrollY);
      await other.locator(`[data-document-tab="${notes.id}"]`).click();
      await expect(other.locator(`[data-block-id="${notes.ids.at(-1)}"]`)).toBeAttached();
      await other.goBack();
      await expect(other.locator(`[data-block-id="${plan.ids.at(-1)}"]`)).toBeAttached();
      await expect.poll(() => other.evaluate(() => scrollY)).toBe(depth);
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
      await whole(notes);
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

test('the caret goes back into a block far from the window', async () => {
  test.setTimeout(180_000);
  await withWorld(async (world) => {
    const { page, press, whole, plan, notes } = await twoTabs(world, 1440, 900);
    const block = page.locator(`[data-block-id="${plan.ids[21]}"]`);
    const last = page.locator(`[data-block-id="${plan.ids.at(-1)}"]`);
    const typing = () =>
      page.evaluate(
        () =>
          (document.activeElement as HTMLElement | null)?.isContentEditable === true &&
          document.activeElement!.closest<HTMLElement>('[data-block-id]')?.dataset.blockId,
      );
    await block.click({ position: { x: 60, y: 14 } });
    await expect.poll(typing, 'typing before').toBe(plan.ids[21]);
    await page.evaluate(() => scrollTo({ top: 1e6, behavior: 'instant' }));
    const left = (await last.boundingBox())!.y;
    await press(notes);
    await whole(notes);
    await press(plan);
    await whole(plan);
    await expect.poll(typing, 'typing again').toBe(plan.ids[21]);
    expect(Math.abs((await last.boundingBox())!.y - left)).toBeLessThanOrEqual(1);
    await page.keyboard.press('Escape');
  });
});

/** #9038: the caret's block has its neighbours from the first moment: Backspace joins it to the one
 * before, and the keys have a place when somebody deletes it (#9191). */
test('the keys go on beside the caret while the other blocks are still to come', async () => {
  test.setTimeout(180_000);
  await withWorld(async (world) => {
    const { page, colab, press, whole, plan, notes } = await twoTabs(world, 1440, 900);
    const text = async (id: string) =>
      (await colab('block', 'get', plan.id, id)).block.base as string;
    /** Leaves with the caret at the start of a block far above the window, and comes back. */
    const comeBack = async (id: string) => {
      const block = page.locator(`[data-block-id="${id}"]`);
      await block.click({ position: { x: 60, y: 14 } });
      await page.evaluate(() => {
        const at = getSelection()!;
        const line = document.activeElement!;
        const first = document.createTreeWalker(line, NodeFilter.SHOW_TEXT).nextNode()!;
        at.collapse(first, 0);
      });
      await page.evaluate(() => scrollTo({ top: 1e6, behavior: 'instant' }));
      await press(notes);
      await whole(notes);
      const later = await holdPieces(page, () => press(plan));
      await expect(block.locator('[contenteditable=true]')).toBeFocused();
      expect(await later.count()).toBeGreaterThan(0);
    };
    await test.step('Backspace joins the block before', async () => {
      const [before, own] = [plan.ids[21]!, plan.ids[22]!];
      const joined = [await text(before), await text(own)].join('Zq');
      await comeBack(own);
      await page.keyboard.press('Backspace');
      await page.keyboard.type('Zq');
      await goOn(page);
      await whole(plan);
      await expect.poll(() => text(before)).toBe(joined);
    });
    await test.step('somebody deletes the block', async () => {
      const own = plan.ids[41]!;
      await comeBack(own);
      await colab('block', 'delete', plan.id, own);
      await expect(page.locator(`[data-block-id="${own}"]`)).toHaveCount(0);
      await page.keyboard.type('Zq');
      await expect(page.locator('[data-block-id]').filter({ hasText: /^Zq$/ })).toHaveCount(1);
      await goOn(page);
      await whole(plan);
    });
  });
});

/** #9038: what takes the whole page takes all of it, also while its blocks are still to come. */
test('selecting all, printing and the way to the browser’s menu find every block', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const { page, press, whole, plan, notes } = await twoTabs(world, 1440, 900);
    const quickly = async (act: (later: ReturnType<Page['locator']>) => Promise<unknown>) => {
      await press(notes);
      await whole(notes);
      const later = await holdPieces(page, () => press(plan));
      await act(later);
      expect(await later.count(), 'all blocks stand').toBe(0);
      await goOn(page);
      await whole(plan);
    };
    const paragraphs = () =>
      page.evaluate(
        () =>
          new Set(
            getSelection()!
              .toString()
              .match(/Block \d+\./g),
          ).size,
      );
    const sheets = async () =>
      (await page.pdf()).toString('latin1').match(/\/Type\s*\/Page\b/g)?.length ?? 0;

    await page.evaluate(() => scrollTo({ top: 0, behavior: 'instant' }));
    await page.keyboard.press('ControlOrMeta+a');
    const all = await paragraphs();
    expect(all).toBeGreaterThan(SIZE / 2);
    const paper = await sheets();
    expect(paper).toBeGreaterThan(5);

    await test.step('all text', () =>
      quickly(async () => {
        await page.keyboard.press('ControlOrMeta+a');
        expect(await paragraphs()).toBe(all);
      }));
    await test.step('all blocks', () =>
      quickly(async (later) => {
        await page
          .locator(`[data-block-id="${plan.ids[1]}"]`)
          .click({ position: { x: 60, y: 14 } });
        await page.keyboard.press('Escape');
        await expect(page.locator('[data-block-id][data-selected]')).toHaveCount(1);
        expect(await later.count()).toBeGreaterThan(0);
        await page.keyboard.press('ControlOrMeta+a');
        await expect(page.locator('[data-block-id][data-selected]')).toHaveCount(SIZE);
        await page.keyboard.press('Escape');
      }));
    await test.step('printing', () => quickly(async () => expect(await sheets()).toBe(paper)));
    // F3 searches on, and Alt and F10 open the browser's menu.
    for (const key of ['F3', 'Alt', 'F10'])
      await test.step(key, () => quickly(() => page.keyboard.press(key)));
    // A headless window keeps its focus for good, so a frame takes it: the page gets the same event.
    await test.step('the focus leaves the page', () =>
      quickly(async (later) => {
        expect(await later.count()).toBeGreaterThan(0);
        await page.evaluate(() => {
          const frame = document.body.appendChild(document.createElement('iframe'));
          frame.contentWindow!.focus();
        });
        await expect(later).toHaveCount(0);
        await page.evaluate(() => document.querySelector('body > iframe:last-child')!.remove());
      }));
  });
});

/** #9038: a drag that begins on the first blocks goes on over those that come during it. */
test('a drag in the first moment keeps its start and lands where it is let go', async () => {
  test.setTimeout(240_000);
  await withWorld(async (world) => {
    const { owner, page, colab, press, whole, plan, notes } = await twoTabs(world, 1440, 900);
    const block = (n: number) => page.locator(`[data-block-id="${plan.ids[n]}"]`);
    const selected = () =>
      page
        .locator('[data-block-id][data-selected]')
        .evaluateAll((all) => all.map((node) => (node as HTMLElement).dataset.blockId));
    /** A place in the text of a block, `up` pixels above its lower edge. */
    const inside = async (n: number, up = 12) => {
      const box = (await block(n).boundingBox())!;
      return [box.x + 80, box.y + box.height - up] as const;
    };
    const leave = async () => {
      await page.keyboard.press('Escape');
      await page.evaluate((id) => {
        const node = document.querySelector(`[data-block-id="${id}"]`)!;
        scrollBy({ top: node.getBoundingClientRect().top - 120, behavior: 'instant' });
      }, plan.ids[AT]!);
      await press(notes);
      await whole(notes);
    };
    await test.step('over blocks, while the others come', async () => {
      await leave();
      const later = await holdPieces(page, () => press(plan));
      await page.mouse.move(...(await inside(AT + 1)));
      await page.mouse.down();
      await page.mouse.move(...(await inside(AT + 2)), { steps: 4 });
      await expect.poll(selected).toEqual(plan.ids.slice(AT + 1, AT + 3));
      expect(await later.count()).toBeGreaterThan(0);
      await goOn(page);
      await whole(plan);
      expect(await selected()).toEqual(plan.ids.slice(AT + 1, AT + 3));
      await page.mouse.move(...(await inside(AT + 4)), { steps: 4 });
      await page.mouse.up();
      await expect.poll(selected).toEqual(plan.ids.slice(AT + 1, AT + 5));
    });
    await test.step('past the lower edge of the window', async () => {
      await leave();
      const cdp = await owner.context.newCDPSession(page);
      await cdp.send('Emulation.setCPUThrottlingRate', { rate: 6 });
      await press(plan);
      await expect(block(AT + 1)).toBeInViewport();
      await page.mouse.move(...(await inside(AT + 1)));
      await page.mouse.down();
      const waiting = await page.evaluate(() => {
        const empty: number[] = [];
        Object.assign(window, { empty });
        requestAnimationFrame(function read() {
          for (const room of document.querySelectorAll('.tmt-block-later')) {
            const { top, bottom } = room.getBoundingClientRect();
            if (bottom > 0 && top < innerHeight) empty.push(scrollY);
          }
          requestAnimationFrame(read);
        });
        return !!document.querySelector('.tmt-block-later');
      });
      expect(waiting, 'some blocks are still to come').toBe(true);
      const from = await page.evaluate(() => scrollY);
      await page.mouse.move(500, 895, { steps: 6 });
      await expect
        .poll(() => page.evaluate(() => scrollY), { timeout: 20_000 })
        .toBeGreaterThan(from + 1500);
      await page.mouse.up();
      await cdp.send('Emulation.setCPUThrottlingRate', { rate: 1 });
      await whole(plan);
      const ids = await selected();
      expect(ids.length).toBeGreaterThan(8);
      expect(ids).toEqual(plan.ids.slice(AT + 1, AT + 1 + ids.length));
      await expect(block(AT + ids.length)).toBeInViewport();
      expect(
        await page.evaluate(() => (window as unknown as { empty: number[] }).empty),
        'no empty room in the window',
      ).toEqual([]);
    });
    await test.step('a block by its grip', async () => {
      await leave();
      const later = await holdPieces(page, () => press(plan));
      await page.mouse.move(...(await inside(AT + 1)));
      const grip = (await block(AT + 1)
        .getByRole('button', { name: 'Block actions', exact: true })
        .boundingBox())!;
      await page.mouse.move(grip.x + grip.width / 2, grip.y + grip.height / 2, { steps: 4 });
      await page.mouse.down();
      await page.mouse.move(...(await inside(AT + 2)), { steps: 4 });
      expect(await later.count()).toBeGreaterThan(0);
      await goOn(page);
      await whole(plan);
      await page.mouse.move(...(await inside(AT + 4, 3)), { steps: 4 });
      await page.mouse.up();
      const moved = [
        ...plan.ids.slice(0, AT + 1),
        ...plan.ids.slice(AT + 2, AT + 5),
        plan.ids[AT + 1],
        ...plan.ids.slice(AT + 5),
      ];
      await expect
        .poll(async () =>
          (await colab('block', 'ls', plan.id)).blocks.map(({ id }: { id: string }) => id),
        )
        .toEqual(moved);
    });
  });
});

for (const width of [390, 1440]) test('QA9731 show block '+width, async () => {
  test.setTimeout(120_000);
  await withWorld(async world => {
    const {page,plan}=await twoTabs(world,width,844);
    const node=page.locator('[data-block-id="'+plan.ids[167]+'"]');
    const side=page.locator('.tmt-side-panel:visible');
    const shot=(name:string)=>page.screenshot({path:join(process.env.COLAB_CAPTURE_DIR!,width+'-'+name+'.png'),animations:'disabled'});
    try {
      await expect(node).toContainText('Block 167.');
      await node.evaluate(el=>el.scrollIntoView({block:'center',behavior:'instant'}));
      if(width===390){
        await node.click();
        await node.getByRole('button',{name:'Block actions',exact:true}).click();
        await page.getByRole('menuitem',{name:'Comment',exact:true}).click();
      }else{
        await node.hover();
        await node.getByRole('button',{name:'Comment on block',exact:true}).click();
      }
      const compose=page.getByRole('dialog',{name:'Annotate selection'});
      await (await annotationInput(compose)).fill('About the far block');
      await compose.getByRole('button',{name:/^(Send|Comment)$/}).click();
      await expect(discussionThread(page)).toContainText('About the far block');
      await backToComments(page).click();
      await openCard(page,'About the far block');
      const quote=page.getByRole('button',{name:/^Show in the page: /});
      await expect(quote).toBeVisible();
      await expect(side).toHaveCount(1);
      await page.evaluate(()=>scrollTo({top:0,behavior:'instant'}));
      await expect(node).not.toBeInViewport();
      await shot('before');
      await expect(node).not.toBeInViewport();
      await quote.click();
      await expect(side).toHaveCount(width===390?0:1);
      if(width===1440) await expect(discussionThread(page)).toContainText('About the far block');
      await expect(node).toBeInViewport();
      await expect.poll(()=>node.evaluate(el=>{
        const r=el.getBoundingClientRect();
        return el.contains(document.elementFromPoint(r.x+r.width/2,r.y+r.height/2));
      })).toBe(true);
      await shot('after');
    } catch(e){await shot('failure');throw e;}
  });
});
