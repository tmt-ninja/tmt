import { execFile } from 'node:child_process';
import { randomUUID } from 'node:crypto';
import { writeFileSync } from 'node:fs';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { expect, test, type Page } from '@playwright/test';
import { reviewScreenshot } from '../e2e/captures.js';
import { backToComments, commentsClose, discussionThread } from '../test/comments-region.js';
import { annotationInput, freePort } from './harness/ask.js';
import { pairBrowser, restartColab, startDoor } from './harness/browser.js';
import { disposeActiveWorlds, withWorld } from './harness/with-world.js';
import type { AcceptanceWorld } from './harness/world.js';

test.afterEach(disposeActiveWorlds);

/** Two pages of blocks and an HTML page in three tabs; Plan shows. */
async function threeTabs(world: AcceptanceWorld) {
  const door = await startDoor(world, await freePort());
  const owner = await pairBrowser(world, 'owner', { talk: true });
  const { TMT_AGENT: _, ...person } = world.env();
  const colab = async (...args: string[]) =>
    (await promisify(execFile)(world.binaries.colab, args, { env: person })).stdout;
  const make = async (title: string) => {
    const ids = [randomUUID(), randomUUID()];
    const file = join(world.root, `${title}.json`);
    writeFileSync(
      file,
      JSON.stringify(
        ids.map((id, n) => ({ op: 'insert', id, type: 'paragraph', text: `${title} ${n}.` })),
      ),
    );
    const args = ['page', 'create', '--title', title, '--no-open', '--structured', '--json'];
    const page = JSON.parse(await colab(...args)) as { pageId: string; path: string };
    await colab('block', 'batch', page.pageId, '--file', file);
    return { ...page, title, ids };
  };
  const plan = await make('Plan');
  const notes = await make('Notes');
  const file = join(world.root, 'article.html');
  writeFileSync(file, '<h1>Article</h1><p>A passage.</p>');
  const why = ['--html', '--reason', 'An HTML page', '--file', file];
  const article = {
    ...(JSON.parse(
      await colab('page', 'create', '--title', 'Article', '--no-open', ...why, '--json'),
    ) as { pageId: string }),
    title: 'Article',
  };

  // What a later serve's list says of a page of blocks; of the HTML page it says nothing.
  await owner.context.route(/\/api\/pages$/, async (route) => {
    const response = await route.fetch();
    if (!response.ok()) return route.fulfill({ response });
    const list = (await response.json()) as { pages: { pageId: string; pageType?: string }[] };
    for (const row of list.pages) if (row.pageId !== article.pageId) row.pageType = 'blocks';
    await route.fulfill({ response, json: list });
  });
  const page = await owner.context.newPage();
  page.setDefaultTimeout(20_000);
  const url = new URL(plan.path, door.origin);
  url.searchParams.set('tabs', `-,${notes.pageId},${article.pageId}`);
  await page.goto(url.href);
  /** Holds what an opening asks first, so that its page cannot come until `answer()`. */
  const hold = async () => {
    let answer = () => {};
    const answered = new Promise<void>((resolve) => (answer = resolve));
    const held = { count: 0, answer };
    await page.route(/\/api\/(pages|session)$/, async (route) => {
      held.count++;
      await answered;
      await route.fallback();
    });
    return held;
  };
  return { door, page, colab, plan, notes, article, hold };
}

/** #9038: the page on screen stays until the next one can take its place whole. What is typed in it
 * meanwhile is its own: it is stored there, and never reaches the page that comes. */
test('what is typed after a tab press stays in the page it was typed in', async () => {
  test.setTimeout(120_000);
  await withWorld(async (world) => {
    const { page, colab, plan, notes, hold } = await threeTabs(world);
    const live = () =>
      expect(page.locator('.page-connection .status-label')).toHaveText('Live', {
        timeout: 20_000,
      });
    const block = (id: string) => page.locator(`[data-block-id="${id}"]`);
    const tab = ({ pageId }: { pageId: string }) => page.locator(`[data-document-tab="${pageId}"]`);
    await live();
    // Both have been open, so no loading frame may take Plan away while Notes is on its way.
    await tab(notes).click();
    await expect(block(notes.ids[0]!)).toBeVisible();
    await live();
    await tab(plan).click();
    await expect(block(plan.ids[0]!)).toBeVisible();
    await live();

    // Notes cannot come yet: what an opening asks first is not answered.
    const held = await hold();
    await tab(notes).click();
    await expect(tab(notes)).toHaveAttribute('aria-selected', 'true');
    await block(plan.ids[0]!).click();
    await page.keyboard.press('End');
    await page.keyboard.type(' Typed late.');
    await expect(block(plan.ids[0]!)).toHaveText('Plan 0. Typed late.');
    await page.keyboard.press('Enter');
    await page.keyboard.type('A new line.');
    await expect(page.getByText('A new line.')).toBeVisible();
    // The wait for a page that is new here is long over; this one was open before.
    await page.waitForFunction(
      (from) => performance.now() - from > 600,
      await page.evaluate(() => performance.now()),
    );
    await expect(page.locator('[data-page-frame]')).toHaveCount(0);
    await expect(block(plan.ids[0]!)).toBeVisible();
    expect(held.count).toBeGreaterThan(0);

    held.answer();
    await expect(block(notes.ids[0]!)).toBeVisible();
    await expect(block(plan.ids[0]!)).toHaveCount(0);
    // The caret was in a block of Plan: these keys belong to no block.
    await page.keyboard.type('stray');
    await live();
    await expect(page.locator('[data-block-id]')).toHaveText(['Notes 0.', 'Notes 1.']);

    await tab(plan).click();
    const typed = ['Plan 0. Typed late.', 'A new line.', 'Plan 1.'];
    await expect(page.locator('[data-block-id]')).toHaveText(typed);
    // Stored, not only shown.
    await expect.poll(() => colab('page', 'read', plan.pageId, '--json')).toContain('A new line.');
    expect(await colab('page', 'read', plan.pageId, '--json')).toContain('Plan 0. Typed late.');
    const other = await colab('page', 'read', notes.pageId, '--json');
    expect(other).toContain('Notes 1.');
    for (const text of ['stray', 'Typed late.', 'A new line.']) expect(other).not.toContain(text);
  });
});

/** The two ways a page that was open before does not come: nothing answers, or the service is away.
 * The page on screen must not go on under its name, and each page keeps its own text. */
for (const [why, says] of [
  ['nothing answers', '[data-page-frame]'],
  ['the service is away', '[data-testid="page-open-failure"]'],
] as const)
  test(`a page that was open before does not wait behind another one: ${why}`, async () => {
    test.setTimeout(120_000);
    await withWorld(async (world) => {
      const { door, page, colab, plan, notes, hold } = await threeTabs(world);
      const live = () =>
        expect(page.locator('.page-connection .status-label')).toHaveText('Live', {
          timeout: 45_000,
        });
      const block = (id: string) => page.locator(`[data-block-id="${id}"]`);
      const tab = ({ pageId }: { pageId: string }) =>
        page.locator(`[data-document-tab="${pageId}"]`);
      await live();
      for (const to of [notes, plan]) {
        await tab(to).click();
        await expect(block(to.ids[0]!)).toBeVisible();
        await live();
      }
      const leave = async () => {
        await block(plan.ids[0]!).click();
        await page.keyboard.press('End');
        await page.keyboard.type(' Typed before.');
        await expect(block(plan.ids[0]!)).toHaveText('Plan 0. Typed before.');
        await tab(notes).click();
        await expect(page.locator(says).first()).toBeVisible();
        await expect(block(plan.ids[0]!)).toBeHidden();
        await page.keyboard.type('stray');
      };
      if (why === 'nothing answers') {
        const held = await hold();
        await leave();
        held.answer();
      } else await restartColab(world, door, leave);
      // It comes by itself.
      await expect(block(notes.ids[0]!)).toBeVisible({ timeout: 45_000 });
      await live();
      await expect(page.locator('[data-block-id]')).toHaveText(['Notes 0.', 'Notes 1.']);
      await tab(plan).click();
      // What could not be stored before Plan was left is offered there.
      if (why === 'the service is away')
        await page.getByRole('button', { name: 'Keep and continue' }).click();
      await expect(page.locator('[data-block-id]')).toHaveText([
        'Plan 0. Typed before.',
        'Plan 1.',
      ]);
      // Stored, not only shown.
      await expect
        .poll(() => colab('page', 'read', plan.pageId, '--json'), { timeout: 30_000 })
        .toContain('Plan 0. Typed before.');
      const other = await colab('page', 'read', notes.pageId, '--json');
      for (const text of ['stray', 'Typed before.']) expect(other).not.toContain(text);
    });
  });

/** A first visit whose content is slow shows a ring, and the head of a page of blocks where it stays:
 * the text comes under it. Of another page the place is not known, so its head comes with it. */
for (const width of [1440, 390])
  test(`a slow first visit moves nothing when its text comes, ${width}px wide`, async () => {
    test.setTimeout(120_000);
    await withWorld(async (world) => {
      const { page, notes, article, hold } = await threeTabs(world);
      await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
      await page.setViewportSize({ width, height: 900 });
      for (const { pageId, title } of [notes, article]) {
        const held = await hold();
        const tab = page.locator(`[data-document-tab="${pageId}"]`);
        if (await tab.isVisible()) await tab.click();
        else {
          await page.getByRole('button', { name: '3 tabs', exact: true }).click();
          await page
            .getByRole('dialog', { name: '3 tabs' })
            .getByRole('button', { name: title, exact: true })
            .click();
        }
        const waiting = page.locator('[data-page-frame]');
        await expect(waiting.getByRole('status', { name: 'Opening page' })).toBeVisible();
        // The words themselves: the owner's title is a button, with room around its words.
        const place = () =>
          page.locator('.page-mobile-title h1').evaluateAll((all, title) => {
            const head = all.find((node) => node.getClientRects().length > 0)!;
            const words = document.createTreeWalker(head, NodeFilter.SHOW_TEXT);
            while (words.nextNode() && words.currentNode.textContent !== title);
            const range = document.createRange();
            range.selectNodeContents(words.currentNode);
            const { left, top } = range.getBoundingClientRect();
            return { left: Math.round(left), top: Math.round(top) };
          }, title);
        const head = waiting.locator('.page-mobile-title');
        await expect(head).toHaveCount(title === 'Notes' ? 1 : 0);
        const before = title === 'Notes' ? await place() : undefined;
        await reviewScreenshot(page, `9038-opening-${title}-${width}.png`);
        held.answer();
        await expect(waiting).toHaveCount(0);
        await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
        await reviewScreenshot(page, `9038-opened-${title}-${width}.png`);
        if (before) expect(await place(), title).toEqual(before);
        await page.unrouteAll({ behavior: 'wait' });
      }
    });
  });

/** Every word, icon and button on the screen, with its place. The tab row and its list show the press
 * itself, and the time since the last change goes on. */
const screen = (page: Page) => page.evaluate(() => window.onScreen());
declare global {
  interface Window {
    onScreen(): string[];
    /** The screen as the first frame with this block painted it. */
    firstFrame: Promise<string[]>;
  }
}
async function watchScreen(page: Page) {
  await page.evaluate(() => {
    window.onScreen = () => {
      const seen: string[] = [];
      for (const node of document.body.querySelectorAll('*')) {
        if (node.closest('.tmt-ui-document-tabs, [role="dialog"], .page-connection')) continue;
        if (node.parentElement?.closest('svg')) continue;
        const texts = [...node.childNodes].filter(
          (child) => child.nodeType === Node.TEXT_NODE && child.textContent!.trim(),
        );
        const words = texts.map((child) => child.textContent!.trim()).join(' ');
        if (!words && !node.matches('svg, img, button')) continue;
        if (words.startsWith('Updated')) continue;
        if (!node.checkVisibility({ opacityProperty: true, visibilityProperty: true })) continue;
        // The words themselves: a button around them has room of its own.
        const range = document.createRange();
        if (words) {
          range.setStartBefore(texts[0]!);
          range.setEndAfter(texts.at(-1)!);
        } else range.selectNode(node);
        const { left, top, width, height } = range.getBoundingClientRect();
        if (!width || !height || top >= innerHeight || top + height <= 0) continue;
        if (left >= innerWidth || left + width <= 0) continue;
        const name = words || node.getAttribute('aria-label') || node.tagName.toLowerCase();
        seen.push(`${name} | ${[left, top, width, height].map(Math.round).join(' ')}`);
      }
      return seen;
    };
  });
}

/** Keeps the screen as the first frame with this block painted it, before anything the next brings. */
const watchFirstFrame = (page: Page, block: string) =>
  page.evaluate((id) => {
    window.firstFrame = new Promise((resolve) => {
      const look = () => {
        if (!document.querySelector(`[data-block-id="${id}"]`)) return requestAnimationFrame(look);
        const { port1, port2 } = new MessageChannel();
        port1.onmessage = () => resolve(window.onScreen());
        port2.postMessage(null);
      };
      requestAnimationFrame(look);
    });
  }, block);

/** A page that was left comes back whole: its first frame is the one it settles in, with its comments,
 * their number, its status and its progress. */
for (const width of [1440, 390])
  test(`the first frame of a return is the page as it was left, ${width}px wide`, async () => {
    test.setTimeout(120_000);
    await withWorld(async (world) => {
      const { page, colab, plan, notes } = await threeTabs(world);
      const live = () =>
        expect(page.locator('.page-connection .status-label')).toHaveText('Live', {
          timeout: 20_000,
        });
      await live();
      const tasks = join(world.root, 'tasks.json');
      writeFileSync(
        tasks,
        JSON.stringify([
          { op: 'insert', id: randomUUID(), type: 'todo', text: 'Done.', props: { checked: true } },
          { op: 'insert', id: randomUUID(), type: 'todo', text: 'Open.' },
        ]),
      );
      await colab('block', 'batch', plan.pageId, '--file', tasks);
      await expect(page.getByText('Open.')).toBeVisible();
      const block = page.locator(`[data-block-id="${plan.ids[0]}"]`);
      await block.hover();
      await block.getByRole('button', { name: 'Comment on block', exact: true }).click();
      const compose = page.getByRole('dialog', { name: 'Annotate selection' });
      await (await annotationInput(compose)).fill('About the plan');
      await compose.getByRole('button', { name: /^(Send|Comment)$/ }).click();
      await expect(discussionThread(page)).toContainText('About the plan', { timeout: 20_000 });
      await backToComments(page).click();
      await commentsClose(page, 'discussion').click();
      await page.setViewportSize({ width, height: 900 });
      const show = async ({ pageId, title, ids }: typeof plan) => {
        const tab = page.locator(`[data-document-tab="${pageId}"]`);
        if (await tab.isVisible()) await tab.click();
        else {
          await page.getByRole('button', { name: '3 tabs', exact: true }).click();
          await page
            .getByRole('dialog', { name: '3 tabs' })
            .getByRole('button', { name: title, exact: true })
            .click();
        }
        await expect(page.locator(`[data-block-id="${ids[0]}"]`)).toBeVisible();
        await live();
      };
      /** The screen once it has been the same for two seconds. */
      const settled = async () => {
        let last: string[] = [];
        await expect
          .poll(
            async () => {
              const now = await screen(page);
              const same = JSON.stringify(now) === JSON.stringify(last);
              last = now;
              return same;
            },
            { intervals: [2000], timeout: 30_000 },
          )
          .toBe(true);
        return last;
      };
      await watchScreen(page);
      for (const round of [1, 2]) {
        await show(notes);
        await settled();
        await watchFirstFrame(page, plan.ids[0]!);
        await show(plan);
        const first = await page.evaluate(() => window.firstFrame);
        const last = await settled();
        await reviewScreenshot(page, `9038-return-${width}-${round}.png`);
        // The page did have something to lose.
        expect(last.filter((line) => /^(1|Discussing|1\/2) /.test(line)).length).toBeGreaterThan(0);
        expect(first, `return ${round}`).toEqual(last);
      }
    });
  });

/** What a page's parts drew or found out themselves is there in the first frame of a return: its
 * diagrams, as the same drawings, and its agent's state in the menu pill. What changed meanwhile is
 * drawn anew. */
test('a return starts from the diagrams and the agent state its page was left with', async () => {
  test.setTimeout(120_000);
  await withWorld(async (world) => {
    const { door, page, notes } = await threeTabs(world);
    const agent = await world.startAgent('gui-claude');
    const colab = async (...args: string[]) =>
      (await promisify(execFile)(world.binaries.colab, args, { env: world.env(agent.pane) }))
        .stdout;
    const [same, changing] = [randomUUID(), randomUUID()];
    const batch = async (ops: object[]) => {
      const file = join(world.root, 'diagrams.json');
      writeFileSync(file, JSON.stringify(ops));
      await colab('block', 'batch', drawn.pageId, '--file', file);
    };
    const create = ['page', 'create', '--title', 'Drawn', '--no-open', '--structured', '--json'];
    const drawn = JSON.parse(await colab(...create)) as { pageId: string; path: string };
    const source = 'flowchart LR\n  a[Before] --> b[End]';
    await batch(
      [same, changing].map((id) => ({ op: 'insert', id, type: 'diagram', text: source })),
    );

    await page.emulateMedia({ colorScheme: 'light' });
    const url = new URL(drawn.path, door.origin);
    url.searchParams.set('tabs', `-,${notes.pageId}`);
    await page.goto(url.href);
    const svg = (id: string) => page.locator(`[data-block-id="${id}"] [data-state="drawn"] svg`);
    const mark = page.locator('.tmt-ui-shell-open:visible .tmt-ui-shell-open-state');
    const settled = async () => {
      await expect(svg(same)).toBeVisible();
      await expect(svg(changing)).toBeVisible();
      await expect(mark).toHaveAttribute('title', /^gui-claude is /);
      await expect(page.locator('.page-connection .status-label')).toHaveText('Live');
    };
    await settled();
    // The drawings on the screen, each with its own id, size and words, and what the mark says.
    await page.evaluate(
      (ids) => {
        window.onScreen = () => [
          ...ids.map((id) => {
            const drawing = document.querySelector(
              `[data-block-id="${id}"] [data-state="drawn"] svg`,
            );
            const { width, height } = drawing?.getBoundingClientRect() ?? {};
            return [drawing?.id, width, height, drawing?.textContent].join(' | ');
          }),
          document
            .querySelector('.tmt-ui-shell-open .tmt-ui-shell-open-state')
            ?.getAttribute('title') ?? '',
        ];
      },
      [same, changing],
    );
    const tab = (id: string) => page.locator(`[data-document-tab="${id}"]`);
    const leave = async () => {
      await tab(notes.pageId).click();
      await expect(page.locator(`[data-block-id="${notes.ids[0]}"]`)).toBeVisible();
      await expect(mark).toHaveAttribute('title', '');
    };
    const back = async () => {
      await watchFirstFrame(page, same);
      await tab(drawn.pageId).click();
      return page.evaluate(() => window.firstFrame);
    };

    const left = await screen(page);
    await leave();
    expect(await back()).toEqual(left);
    await settled();
    expect(await screen(page), 'nothing is drawn again').toEqual(left);

    // One source changes while its page is away: only that one is drawn anew.
    await leave();
    await batch([
      { op: 'text', id: changing, base: source, set: source.replace('Before', 'After') },
    ]);
    await back();
    await expect(svg(changing)).toContainText('After');
    const changed = await screen(page);
    expect(changed[0]).toBe(left[0]);
    expect(changed[1]).not.toBe(left[1]);

    // Another theme has other colours, so both are.
    await leave();
    await page.emulateMedia({ colorScheme: 'dark' });
    await back();
    await expect
      .poll(async () => (await screen(page))[0]!.split(' | ')[0])
      .not.toBe(left[0]!.split(' | ')[0]);
    await expect
      .poll(async () => (await screen(page))[1]!.split(' | ')[0])
      .not.toBe(changed[1]!.split(' | ')[0]);
    await settled();
  });
});
