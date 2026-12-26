import { expect, test, type Page } from '@playwright/test';
import { chatAction, commentsAction } from '../test/page-actions.js';
import { backToPageList } from '../test/home-list.js';
import { reviewScreenshot } from './captures.js';

// The tab bar belongs to the window (#8815): one bar in every frame, and no tab moves or changes its
// width because a page opens, loads slowly, is chosen or gets its title late. Pictures of the ends of
// a switch did not show either fault, so these tests read every frame between them.
const fixture = '/test/document-tabs-browser.tsx';
const id = (n: number) => `c01${String(n).padStart(5, '0')}-1111-4111-8111-000000000001`;
const TITLES: Record<number, string> = {
  1: 'GUI squad board',
  2: 'Chat panel follow-ups',
  3: 'Core decisions',
  4: 'Release plan',
  10: '專案討論與進度追蹤',
  15: 'Topic 15',
  20: 'Topic 20',
};
/** The pages of a window with this many tabs, the first one open: long, short, Chinese and equal
 * titles, and both kinds of page. */
const SETS: Record<number, number[]> = {
  2: [1, 3],
  4: [1, 10, 3, 5],
  8: [1, 10, 3, 5, 11, 13, 14, 4],
  20: [1, 10, 3, 5, 11, 13, 14, 4, 2, 6, 7, 8, 9, 12, 15, 16, 17, 18, 19, 20],
};
/** The pages of blocks (`crowd` in the fixture); the rest are HTML. */
const BLOCKS = [3, 11, 15];
const at = (count: number) =>
  `/colab/pages/${id(1)}?tabs=-,${SETS[count]!.slice(1).map(id).join(',')}`;

interface Frame {
  at: number;
  /** Tab bars in the document. */
  bars: number;
  /** Page headers in the shared bar. */
  headers: number;
  /** The left edge and width of the menu pill, and of each drawn tab or the phone's one button. */
  boxes: Record<string, [number, number]>;
  /** The mark in the pill: the pairing dot's place, or that the page's agent works. */
  mark: 'dot' | 'working';
  chosen?: string;
  /** The open side panel's left edge, and whether it is on its way. */
  panel?: number;
  sliding: boolean;
}
type Recording = Window & { tabFrames: Frame[] };

async function mount(page: Page, url: string, options: object = {}, unread?: string) {
  await page.goto('/');
  const origin = new URL(page.url()).origin;
  await page.unrouteAll({ behavior: 'wait' });
  await page.route('**/colab/renderer.html', async (route) =>
    route.fulfill({ response: await route.fetch({ url: `${origin}/renderer.html` }) }),
  );
  await page.evaluate(
    async ({ fixture, url, unread, options }) => {
      const { mountTabs } = await import(fixture);
      const recording = window as unknown as Recording;
      recording.tabFrames = [];
      const read = () => {
        // The preview's own app stays hidden in the same document.
        const view = document.getElementById('tabs-fixture')!;
        const bars = view.querySelectorAll('.tmt-ui-document-tabs');
        const pill = view.querySelector<HTMLElement>('.tmt-ui-shell-open');
        const drawn = [
          ...view.querySelectorAll<HTMLElement>(
            '[data-document-tab], .tmt-ui-document-tabs[data-compact] .tmt-ui-document-tabs-more',
          ),
        ];
        const frame: Frame = {
          at: Math.round(performance.now()),
          bars: bars.length,
          headers: view.querySelectorAll('.tmt-ui-topbar .colab-topbar-identity').length,
          boxes: Object.fromEntries(
            [...(pill ? [pill] : []), ...drawn].map((node) => {
              const { left, width } = node.getBoundingClientRect();
              return [
                node === pill ? 'pill' : (node.dataset.documentTab ?? 'button'),
                [left, width],
              ];
            }),
          ),
          mark: pill?.querySelector('.tmt-ui-busy-mark')?.checkVisibility() ? 'working' : 'dot',
          // While the opening frame is up React keeps the old page in the document, not drawn.
          panel: [...view.querySelectorAll('.tmt-side-panel:not([hidden])')]
            .find((node) => node.checkVisibility())
            ?.getBoundingClientRect().left,
          sliding: !!view.querySelector('[data-side-panel-moving], .tmt-side-panel[data-leaving]'),
          chosen: drawn.find((node) => node.ariaSelected === 'true')?.dataset.documentTab,
        };
        recording.tabFrames.push(frame);
        requestAnimationFrame(read);
      };
      mountTabs(url, unread, options);
      requestAnimationFrame(read);
    },
    { fixture, url, unread, options: { many: true, ...options } },
  );
}
const shown = async (page: Page, n: number) => {
  const view = page.locator('#tabs-fixture');
  const body = BLOCKS.includes(n) ? view : view.frameLocator('iframe');
  await expect(body.getByText(`Body of ${TITLES[n]}`).first()).toBeVisible();
};
const tab = (page: Page, n: number) => page.locator(`[data-document-tab="${id(n)}"]`);
/** What was drawn since the last call, up to a frame after it: a busy machine draws few. */
const frames = async (page: Page) => {
  await page.waitForFunction(() => (window as unknown as Recording).tabFrames.length > 2);
  return page.evaluate(() => (window as unknown as Recording).tabFrames.splice(0));
};

const moved = (from?: [number, number], to?: [number, number]) =>
  !!from && !!to && (Math.abs(from[0] - to[0]) > 0.5 || Math.abs(from[1] - to[1]) > 0.5);
/** One bar in every frame, and every tab where it was. `free` are tabs that may come and go. */
function steady(all: readonly Frame[], what: string) {
  expect(all.length, `${what}: frames`).toBeGreaterThan(2);
  const first = all[0]!;
  const faults = all.flatMap((frame) => [
    ...(frame.bars === 1 ? [] : [`${frame.at}: ${frame.bars} bars`]),
    ...(frame.headers <= 1 ? [] : [`${frame.at}: ${frame.headers} page headers`]),
    ...Object.entries(frame.boxes)
      .filter(([key, box]) => !first.boxes[key] || moved(first.boxes[key], box))
      .map(([key, box]) => `${frame.at}: ${key.slice(0, 8)} at ${box}, was ${first.boxes[key]}`),
    ...(Object.keys(frame.boxes).length === Object.keys(first.boxes).length
      ? []
      : [`${frame.at}: ${Object.keys(frame.boxes).length} tabs on the row`]),
  ]);
  expect(faults.slice(0, 6), `${what}: ${faults.length} faults in ${all.length} frames`).toEqual(
    [],
  );
}

for (const width of [1440, 980])
  for (const wait of [0, 2000])
    test(`switching pages moves nothing at ${width} when a load takes ${wait} ms (#8815)`, async ({
      page,
    }) => {
      test.setTimeout(90_000);
      await page.setViewportSize({ width, height: 900 });
      for (const count of wait ? [4, 20] : [2, 4, 8, 20])
        await test.step(`${count} tabs`, async () => {
          await mount(page, at(count), { wait });
          await shown(page, 1);
          await expect(tab(page, 1)).toHaveAttribute('aria-selected', 'true');
          await frames(page);
          // HTML to blocks, and back.
          const other = count === 2 ? 3 : 10;
          await tab(page, other).click();
          await shown(page, other);
          steady(await frames(page), 'to another page');
          if (other === 10)
            // Its chip and its "Shared" are in the bar, beside the tabs and not over them.
            await expect(page.locator('#tabs-fixture .template-badge')).toBeVisible();
          if (count > 2 && (await tab(page, 3).count())) {
            await tab(page, 3).click();
            await shown(page, 3);
            steady(await frames(page), 'to a page of blocks');
            await page.goBack();
            await shown(page, 10);
            steady(await frames(page), 'Back');
            await page.goForward();
            await shown(page, 3);
            steady(await frames(page), 'Forward');
          }
          await tab(page, 1).hover();
          await tab(page, 1).click();
          await shown(page, 1);
          steady(await frames(page), 'to the first page');
          // Work and the page list keep the bar where it is.
          await backToPageList(page);
          await expect(page.locator('section.home')).toBeVisible();
          steady(await frames(page), 'to the page list');
          await tab(page, 1).click();
          await shown(page, 1);
          steady(await frames(page), 'from the page list');
        });
    });

// The pages above have no owner. With one, its agent's state is the page's to say, and it used to
// widen the pill on every page that had it and push the tabs (#9242).
for (const [width, theme] of [
  [1440, 'light'],
  [1440, 'dark'],
  [390, 'light'],
  [390, 'dark'],
] as const)
  test(`the pill and the tabs stand still whatever a page's agent does at ${width} ${theme} (#9242)`, async ({
    page,
  }) => {
    test.setTimeout(60_000);
    await page.setViewportSize({ width, height: width === 390 ? 844 : 900 });
    await page.addInitScript((value) => {
      localStorage.setItem('tmt-ui-theme', value);
      // The owner's answer reached this browser: it is paired, so the pill has its dot.
      sessionStorage.setItem(
        'tmt-shell-answer-v1',
        JSON.stringify({
          version: 1,
          modules: [
            {
              extension: 'colab',
              rail: { label: 'Colab', icon: 'file-text', path: '/colab/', order: 1 },
              menu: [],
              settings: [],
            },
          ],
        }),
      );
    }, theme);
    await page.emulateMedia({ colorScheme: theme });
    const pages = [1, 2, 4, 3];
    await mount(page, `/colab/pages/${id(1)}?tabs=-,${pages.slice(1).map(id).join(',')}`, {
      wait: 200,
      agents: { 1: 'working', 2: 'idle', 4: 'working' },
    });
    const pill = page.locator('#tabs-fixture .tmt-ui-shell-open');
    const says = (words: string) => expect(pill).toHaveAccessibleName(new RegExp(`${words}$`));
    const show = async (n: number) => {
      if (width === 390) {
        await page.getByRole('button', { name: '4 tabs', exact: true }).click();
        const sheet = page.getByRole('dialog', { name: '4 tabs' });
        await sheet.getByRole('button', { name: TITLES[n]!, exact: true }).click();
      } else await tab(page, n).click();
      await shown(page, n);
    };
    const shot = (name: string) => reviewScreenshot(page, `9242-${name}-${width}-${theme}.png`);
    await shown(page, 1);
    await says('Agent 1 is working');
    await shot('working');
    const brandDir = process.env.COLAB_BRAND_CAPTURE_DIR;
    if (brandDir) await pill.screenshot({ path: `${brandDir}/pill-working-${width}-${theme}.png` });
    const opened = await frames(page);
    steady(opened.slice(opened.findIndex((frame) => frame.bars > 0)), 'opening the window');
    const marks = async (what: string) => {
      const all = await frames(page);
      steady(all, what);
      return all.map((frame) => frame.mark).filter((mark, at, list) => mark !== list[at - 1]);
    };
    // Between two working agents nothing blinks, while the page loads or while its agent is read.
    await show(4);
    await says('Agent 4 is working');
    expect(await marks('to another working agent')).toEqual(['working']);
    await show(2);
    await says('Agent 2 is idle');
    expect(await marks('to an idle agent')).toEqual(['working', 'dot']);
    await shot('idle');
    await show(1);
    await says('Agent 1 is working');
    expect(await marks('to a working agent')).toEqual(['dot', 'working']);
    // A page with no owner names no agent.
    await show(3);
    await expect(pill).not.toHaveAccessibleName(/Agent/);
    await expect(pill.locator('.tmt-ui-busy-mark')).toBeHidden();
    await expect(pill.locator('.tmt-ui-shell-open-dot')).toBeVisible();
    expect(await marks('to a page without an owner')).toEqual(['working', 'dot']);
    await shot('no-owner');
    await show(1);
    await says('Agent 1 is working');
    await frames(page);
    await backToPageList(page);
    await expect(page.locator('section.home')).toBeVisible();
    await expect(pill).not.toHaveAccessibleName(/Agent/);
    expect(await marks('to the page list')).toEqual(['working', 'dot']);
    await shot('list');
  });

test('a page from the +N list takes one place and the rest stay (#8815)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, at(20), { wait: 400 });
  await shown(page, 1);
  const more = page.getByRole('button', { name: /^\d+ more tabs/ });
  await more.click();
  await frames(page);
  await page
    .getByRole('list', { name: /more tabs/ })
    .getByRole('button', { name: 'Topic 20', exact: true })
    .click();
  await shown(page, 20);
  const all = await frames(page);
  expect([...new Set(all.map((frame) => frame.bars))]).toEqual([1]);
  const places = (frame: Frame) =>
    Object.values(frame.boxes)
      .map((box) => box.map(Math.round))
      .sort((a, b) => a[0]! - b[0]!);
  for (const frame of all) expect(places(frame)).toEqual(places(all[0]!));
  const kept = Object.keys(all[0]!.boxes).filter((key) => all.at(-1)!.boxes[key]);
  expect(kept).toHaveLength(Object.keys(all[0]!.boxes).length - 1);
  // The page stays on the row while the reader goes to another one there and back.
  await tab(page, 1).click();
  await shown(page, 1);
  await tab(page, 20).click();
  await shown(page, 20);
  steady(await frames(page), 'between tabs on the row');
});

test('opening and closing a tab moves only the tabs after it, once (#8815)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, at(4), { wait: 400 });
  await shown(page, 1);
  await frames(page);
  await tab(page, 10).hover();
  await tab(page, 10).locator('button').click();
  await expect(tab(page, 10)).toHaveCount(0);
  await page.waitForTimeout(500);
  const all = await frames(page);
  expect([...new Set(all.map((frame) => frame.bars))]).toEqual([1]);
  expect(new Set(all.map((frame) => JSON.stringify(frame.boxes))).size).toBe(2);
  expect(moved(all[0]!.boxes[id(1)], all.at(-1)!.boxes[id(1)])).toBe(false);
});

test('late titles and a slow first page move nothing (#8815)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, at(8), { wait: 900, listWait: 500 });
  await shown(page, 1);
  await expect(tab(page, 10)).toContainText('專案討論');
  const all = await frames(page);
  steady(all.slice(all.findIndex((frame) => frame.bars > 0)), 'opening the window');
});

// One open page keeps its own tab in the bar (#8814): there from the first frame that has a bar, and
// as wide whatever the page is or is called.
for (const [width, theme] of [
  [1440, 'light'],
  [980, 'dark'],
] as const)
  test(`one page has its tab from the first frame at ${width} (#8814)`, async ({ page }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    const widths = new Set<number>();
    for (const [n, what] of [
      [5, 'long'],
      [10, 'chinese'],
      [13, 'untitled'],
      [15, 'blocks-icon'],
      [16, 'archived'],
    ] as const)
      await test.step(what, async () => {
        await mount(page, `/colab/pages/${id(n)}`, { wait: 600, listWait: 900 });
        const own = tab(page, n);
        await expect(own).toHaveAttribute('aria-selected', 'true');
        const body = page.locator('#tabs-fixture');
        await expect(
          (BLOCKS.includes(n) ? body : body.frameLocator('iframe')).getByText(/^Body of /).first(),
        ).toBeVisible();
        // The list's facts arrive last: the page's "needs you" dot is one of them.
        if (n === 10) await expect(own).toHaveAccessibleName(/needs you/);
        if (n === 15) await expect(own).toContainText('🧭');
        await page.waitForTimeout(500);
        const all = await frames(page);
        const drawn = all.slice(all.findIndex((frame) => frame.bars > 0));
        steady(drawn, what);
        widths.add(Math.round(drawn[0]!.boxes[id(n)]![1]));
        await expect(page.locator('#tabs-fixture [data-document-tab]')).toHaveCount(1);
        await own.hover();
        await expect(own.getByRole('button', { name: /^Close/ })).toHaveCount(0);
        // The page's name stands once in the bar, in its tab.
        await expect(page.locator('#tabs-fixture .tmt-ui-topbar-title-current')).toBeHidden();
        await reviewScreenshot(page, `8814-one-tab-${what}-${width}-${theme}.png`);
      });
    expect([...widths]).toHaveLength(1);
  });

// A side panel and an open thread stand beside a lone tab as beside several (#8814).
for (const [width, theme] of [
  [1440, 'light'],
  [980, 'dark'],
  [390, 'light'],
] as const)
  test(`a lone tab keeps its place beside a panel and a thread at ${width} (#8814)`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    await mount(page, `/colab/pages/${id(3)}`, { large: true });
    await shown(page, 3);
    const view = page.locator('#tabs-fixture');
    const own =
      width === 390 ? page.getByRole('button', { name: '1 tab', exact: true }) : tab(page, 3);
    await expect(own).toBeInViewport({ ratio: 1 });
    const rest = (await own.boundingBox())!;
    await (await commentsAction(view)).click();
    const panel = view.getByRole('complementary', { name: 'Page panel' });
    await expect(panel).toBeVisible();
    await reviewScreenshot(page, `8814-one-tab-panel-${width}-${theme}.png`);
    await panel.locator('.tmt-thread-card').first().click();
    await expect(view.getByTestId('comment-thread')).toBeVisible();
    await reviewScreenshot(page, `8814-one-tab-thread-${width}-${theme}.png`);
    // A phone's sheet lies over the page and its bar; beside a wide panel the tab is whole.
    if (width !== 390) {
      const beside = (await own.boundingBox())!;
      expect(beside.x).toBe(rest.x);
      expect(beside.x + beside.width).toBeLessThanOrEqual((await panel.boundingBox())!.x);
    }
    await panel
      .getByRole('button', { name: /^Close/ })
      .first()
      .click();
    await expect(panel).toHaveCount(0);
    expect(await own.boundingBox()).toEqual(rest);
  });

test('a tab let go while its page still loads keeps its new place and opens (#8819)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, at(4), { wait: 3000 });
  await shown(page, 1);
  const row = page.locator('#tabs-fixture [data-document-tab]');
  const names = () =>
    row.evaluateAll((all) => all.map((one) => (one as HTMLElement).dataset.documentTab!));
  const [first, second, third, fourth] = (await names()) as [string, string, string, string];
  const places = await row.evaluateAll((all) => all.map((one) => one.getBoundingClientRect().x));
  await page.mouse.move(places[1]! + 40, 30);
  await page.mouse.down();
  await page.mouse.move(places[2]! + 40, 30, { steps: 4 });
  await page.mouse.up();
  const after = [first, third, second, fourth];
  expect(await names()).toEqual(after);
  // Its page is still on its way, whether the page before or the loading mark stands there: the new
  // order neither stops it nor is lost with it.
  await expect(tab(page, 10).locator('[data-syncing]')).toHaveCount(1);
  await shown(page, 10);
  await expect(tab(page, 10).locator('[data-syncing]')).toHaveCount(0);
  await expect(tab(page, 10)).toHaveAttribute('aria-selected', 'true');
  expect(await names()).toEqual(after);
  // One visit: Back is the page before it.
  await page.goBack();
  await shown(page, 1);
});

// A tab under the pointer (#8819): those it passes make room, nothing else moves, and what is let go,
// also over the page's own frame, stands in its place at once.
for (const [width, theme] of [
  [1440, 'light'],
  [980, 'dark'],
] as const)
  test(`a dragged tab moves only those it passes at ${width} (#8819)`, async ({ page }) => {
    test.setTimeout(90_000);
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme, reducedMotion: 'no-preference' });
    for (const count of [2, 8, 20])
      await test.step(`${count} tabs`, async () => {
        await mount(page, at(count));
        await shown(page, 1);
        await frames(page);
        await expect.poll(async () => (await frames(page)).length).toBeGreaterThan(1);
        const row = page.locator('#tabs-fixture [data-document-tab]');
        const names = () =>
          row.evaluateAll((all) => all.map((one) => (one as HTMLElement).dataset.documentTab!));
        const before = await names();
        const places = await row.evaluateAll((all) =>
          all.map((one) => one.getBoundingClientRect().x),
        );
        const step = places[1]! - places[0]!;
        const to = Math.min(2, before.length - 1);
        await page.mouse.move(places[0]! + 40, 30);
        await page.mouse.down();
        await page.mouse.move(places[0]! + 40 + to * step, 30, { steps: 12 });
        await page.waitForTimeout(200);
        await reviewScreenshot(page, `8819-drag-${count}-tabs-${width}-${theme}.png`);
        await page.mouse.move(places[0]! + 40 + to * step, 500, { steps: 4 });
        const during = await frames(page);
        await page.mouse.up();
        const after = [...before.slice(1, to + 1), before[0]!, ...before.slice(to + 1)];
        await expect.poll(names).toEqual(after);
        await expect(page.locator('#tabs-fixture [data-drag]')).toHaveCount(0);
        await page.waitForTimeout(200);
        const later = await frames(page);
        expect(during.length).toBeGreaterThan(5);
        const width0 = during[0]!.boxes[before[0]!]![1];
        for (const frame of [...during, ...later]) {
          expect(frame.bars).toBe(1);
          expect(Object.keys(frame.boxes).sort()).toEqual([...before, 'pill'].sort());
          expect(moved(during[0]!.boxes.pill, frame.boxes.pill)).toBe(false);
          for (const [at, key] of before.entries()) {
            const [x, w] = frame.boxes[key]!;
            expect(Math.abs(w - width0)).toBeLessThanOrEqual(0.5);
            const [low, high] =
              at === 0
                ? [places[0]!, places[to]!]
                : at <= to
                  ? [places[at - 1]!, places[at]!]
                  : [places[at]!, places[at]!];
            expect(x).toBeGreaterThanOrEqual(low - 0.5);
            expect(x).toBeLessThanOrEqual(high + 0.5);
          }
        }
        const last = later.at(-1)!;
        for (const [at, key] of after.entries())
          expect(Math.abs(last.boxes[key]![0] - places[at]!)).toBeLessThanOrEqual(0.5);
        // The page did not change; the order stays with another page and Back.
        await expect(tab(page, 1)).toHaveAttribute('aria-selected', 'true');
        const other = count === 2 ? 3 : 10;
        await tab(page, other).click();
        await shown(page, other);
        expect(await names()).toEqual(after);
        await page.goBack();
        await shown(page, 1);
        expect(await names()).toEqual(after);
      });
  });

test('the phone keeps one button in one place (#8815)', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mount(page, at(8), { wait: 600 });
  await shown(page, 1);
  await frames(page);
  await page.getByRole('button', { name: '8 tabs' }).click();
  await page
    .getByRole('dialog', { name: '8 tabs' })
    .getByRole('button', { name: 'Core decisions', exact: true })
    .click();
  await shown(page, 3);
  steady(await frames(page), 'on a phone');
  // With no name in the bar, the room kept for it leaves the page under it in reach.
  const count = (await page.getByRole('button', { name: '8 tabs' }).boundingBox())!;
  expect(
    await page.evaluate(
      ([x, y]) => !!document.elementFromPoint(x!, y!)?.closest('.tmt-ui-shell-bar'),
      [count.x + count.width + 40, count.y + count.height / 2],
    ),
  ).toBe(false);
});

test('pages with 131 threads move nothing either (#8815)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, at(4), { large: true });
  await shown(page, 1);
  await frames(page);
  for (const n of [3, 1]) {
    await tab(page, n).click();
    await shown(page, n);
    steady(await frames(page), `to page ${n}`);
  }
});

for (const wait of [0, 600])
  test(`an open panel and the tabs stand still from page to page, load ${wait} ms (#8815)`, async ({
    page,
  }) => {
    // The panel's own movement (#8816) is for opening and closing it, so it is on here.
    await page.emulateMedia({ reducedMotion: 'no-preference' });
    await page.setViewportSize({ width: 1440, height: 900 });
    // The window opens every page with the panel its reader keeps open.
    await page.addInitScript(() => sessionStorage.setItem('tmt:colab:side-panel', 'chat'));
    // The room beside a panel is small: both pages stand first.
    const url = `/colab/pages/${id(1)}?tabs=-,${[3, 10, 5, 11].map(id).join(',')}`;
    await mount(page, url, { wait, large: true });
    await shown(page, 1);
    const panel = page.locator('#tabs-fixture').getByRole('complementary', { name: 'Page panel' });
    await expect(panel).toBeVisible();
    await frames(page);
    for (const n of [3, 1]) {
      await tab(page, n).click();
      await shown(page, n);
      await expect(panel).toBeVisible();
      await page.waitForTimeout(400);
      const all = await frames(page);
      steady(all, `to page ${n}`);
      expect(all.filter((frame) => frame.sliding)).toEqual([]);
      const edges = all.flatMap((frame) => frame.panel ?? []);
      expect(edges.length).toBeGreaterThan(2);
      expect(Math.max(...edges) - Math.min(...edges)).toBeLessThanOrEqual(0.5);
    }
  });

for (const [width, wait] of [
  [1440, 0],
  [1440, 1500],
  [980, 1500],
  [390, 1500],
] as const)
  test(`an open panel and the page tools stay on screen at ${width} while a page loads for ${wait} ms (#8815)`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ reducedMotion: 'no-preference' });
    await page.addInitScript(() => sessionStorage.setItem('tmt:colab:side-panel', 'chat'));
    await mount(page, at(8), { wait });
    await shown(page, 1);
    const view = page.locator('#tabs-fixture');
    const panel = view.locator('.tmt-side-panel:not([hidden])');
    const close = panel.locator('.page-chat-back button:visible');
    await expect(panel).toBeVisible();
    await expect(close).toBeEnabled();
    if (width === 390) {
      // Full-screen Chat hides the tabs. Build a real history entry to switch pages with Back.
      await close.click();
      await expect(panel).toHaveCount(0);
      await view.getByRole('button', { name: '8 tabs' }).click();
      await page
        .getByRole('dialog', { name: '8 tabs' })
        .getByRole('button', { name: TITLES[3], exact: true })
        .click();
      await shown(page, 3);
      await chatAction(view).click();
      await expect(close).toBeVisible();
      await expect(page.locator('[data-side-panel-moving]')).toHaveCount(0);
      await expect(view.getByRole('button', { name: '8 tabs' })).toBeHidden();
    }
    // Every frame: where the panel and the tools are, and how their buttons look.
    await page.evaluate(() => {
      const seen: string[] = [];
      Object.assign(window, { sideSeen: seen });
      const place = (node: Element | null) => {
        if (!node) return 'absent';
        const { left, top, width, height } = node.getBoundingClientRect();
        return [left, top, width, height].map(Math.round).join(' ');
      };
      // While a page waits, the last one is still in the document and not drawn: only what is drawn
      // counts, and it is there once.
      const drawn = (selector: string) => {
        const nodes = [...document.querySelectorAll(`#tabs-fixture ${selector}`)].filter(
          (node) => node.getClientRects().length > 0,
        );
        return nodes.length === 1 ? nodes[0] : null;
      };
      const read = () => {
        const button = drawn('.tmt-side-panel:not([hidden]) .page-chat-back button');
        const look = button && getComputedStyle(button);
        const line = [
          `panel ${place(drawn('.tmt-side-panel:not([hidden])'))}`,
          `close ${place(button)} ${look?.color} ${look?.backgroundColor} ${look?.opacity}`,
          `old tools ${!!drawn('.tmt-side-rail [data-id="comments"]')}`,
        ].join(' | ');
        if (seen.at(-1) !== line) seen.push(line);
        requestAnimationFrame(read);
      };
      read();
    });
    if (width === 390) {
      await page.goBack();
    } else if (width === 980) {
      // The panel leaves this bar too little for a row of tabs: its count opens the list.
      await view.getByRole('button', { name: '8 tabs' }).click();
      await page
        .getByRole('dialog', { name: '8 tabs' })
        .getByRole('button', { name: TITLES[3], exact: true })
        .click();
    } else await tab(page, 3).click();
    if (wait) {
      await expect(view.locator('[data-page-frame]')).toBeVisible();
      await reviewScreenshot(page, `8815-panel-while-loading-${width}.png`);
    }
    await shown(page, width === 390 ? 1 : 3);
    await expect(close).toBeEnabled();
    const seen = await page.evaluate(() => (window as unknown as { sideSeen: string[] }).sideSeen);
    expect(seen).toHaveLength(1);
    expect(seen[0]).not.toContain('absent');
    expect(seen[0]).toContain('old tools false');
  });

for (const [action, after] of [
  ['close', null],
  ['Escape', null],
  ['Chat', 'Chat'],
] as const)
  test(`${action} works on the panel while a page loads, and the page keeps it (#8815)`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    if (!after)
      await page.addInitScript(() => sessionStorage.setItem('tmt:colab:side-panel', 'chat'));
    await mount(page, at(8), { wait: 2500 });
    await shown(page, 1);
    const view = page.locator('#tabs-fixture');
    const panel = view.getByRole('complementary', { name: 'Page panel' });
    if (after) await expect(panel).toBeHidden();
    else await expect(panel).toBeVisible();
    await tab(page, 3).click();
    await expect(view.locator('[data-page-frame]')).toBeVisible();
    // The empty panel takes no focus from the tab that was chosen.
    await expect(tab(page, 3)).toBeFocused();
    if (action === 'Escape') await page.keyboard.press('Escape');
    else if (action === 'Chat') await chatAction(view.locator('[data-page-frame]')).click();
    else await panel.getByRole('button', { name: 'Close' }).click();
    const settled = async () => {
      if (after) await expect(panel.locator('.page-chat-heading')).toBeVisible();
      else await expect(panel).toBeHidden();
    };
    await settled();
    await expect(view.locator('[data-page-frame]')).toBeVisible();
    await shown(page, 3);
    await expect(view.locator('[data-page-frame]')).toHaveCount(0);
    await settled();
  });

for (const panel of ['chat', 'comments', 'tidy', 'resources'])
  test(`the chosen tab keeps the focus when a slow page arrives beside ${panel} (#8815)`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.addInitScript(
      (panel) => sessionStorage.setItem('tmt:colab:side-panel', panel),
      panel,
    );
    await mount(page, at(8), { wait: 900 });
    await shown(page, 1);
    await tab(page, 3).click();
    await shown(page, 3);
    await expect(page.locator('#tabs-fixture [data-page-frame]')).toHaveCount(0);
    await expect(tab(page, 3)).toBeFocused();
    // Only Chat follows the window. Values written by the old rail must not reopen a tool.
    await expect(page.locator('#tabs-fixture .tmt-side-panel:not([hidden])')).toHaveCount(
      panel === 'chat' ? 1 : 0,
    );
  });

for (const width of [761, 980, 1279])
  for (const theme of ['light', 'dark'] as const)
    test(`an open panel covers no tab at ${width} in ${theme} (#8815)`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript(() => sessionStorage.setItem('tmt:colab:side-panel', 'chat'));
      await mount(page, at(8));
      await shown(page, 1);
      const view = page.locator('#tabs-fixture');
      const panel = view.locator('.tmt-side-panel:not([hidden])');
      await expect(panel).toBeVisible();
      await reviewScreenshot(page, `8815-panel-beside-tabs-${width}-${theme}.png`);
      const edge = (await panel.boundingBox())!.x;
      const ends = await view
        .locator('.tmt-ui-document-tabs')
        .evaluateAll((bars) =>
          bars.flatMap((bar) =>
            [bar, ...bar.querySelectorAll('[data-document-tab], .tmt-ui-document-tabs-more')]
              .filter((node) => node.getClientRects().length)
              .map((node) => node.getBoundingClientRect().right),
          ),
        );
      expect(ends.length).toBeGreaterThan(1);
      expect(Math.max(...ends)).toBeLessThanOrEqual(edge);
      // Every other page is still one list away, and the panel does not cover the list.
      await view.locator('.tmt-ui-document-tabs-more > button').click();
      await reviewScreenshot(page, `8815-panel-beside-list-${width}-${theme}.png`);
      await view
        .locator('.tmt-ui-document-tabs-list')
        .getByRole('button', { name: TITLES[4], exact: true })
        .click();
      await shown(page, 4);
      await expect(panel).toBeVisible();
    });

for (const width of [1440, 980])
  test(`a panel that opens, turns round and closes keeps one bar of tabs at ${width} (#8815)`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ reducedMotion: 'no-preference' });
    await mount(page, at(8));
    await shown(page, 1);
    const view = page.locator('#tabs-fixture');
    const chat = chatAction(view);
    const panel = view.locator('.tmt-side-panel[aria-label="Page panel"]');
    const settle = () => expect(page.locator('[data-side-panel-moving]')).toHaveCount(0);
    await settle();
    const before = (await frames(page)).at(-1)!;
    await chat.click();
    await expect(panel).toBeVisible();
    await chat.click();
    await chat.click();
    await settle();
    await expect(panel).toBeVisible();
    await chat.click();
    await settle();
    await expect(panel).toBeHidden();
    const seen = await frames(page);
    // The bar gives the panel its room, so its tabs can be fewer for a while: never a second bar,
    // and none is drawn past the one before it.
    expect(seen.filter((frame) => frame.bars !== 1)).toEqual([]);
    for (const frame of seen) {
      const boxes = Object.values(frame.boxes).sort((a, b) => a[0] - b[0]);
      for (const [n, [left]] of boxes.entries())
        if (n) expect(left).toBeGreaterThanOrEqual(boxes[n - 1]![0] + boxes[n - 1]![1]);
    }
    expect(seen.at(-1)!.boxes).toEqual(before.boxes);
    expect(seen.at(-1)!.chosen).toBe(before.chosen);
  });

test('the chosen tab turns a mark in place of its own while its page loads (#8815)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await mount(page, at(4), { wait: 2000 });
  await shown(page, 1);
  const title = tab(page, 3).locator('.tmt-ui-document-tab-title');
  const place = await title.boundingBox();
  await tab(page, 3).click();
  const mark = tab(page, 3).locator('.tmt-ui-document-tab-sync');
  await expect(mark).toBeVisible();
  const turn = () => mark.evaluate((node) => getComputedStyle(node).rotate);
  const from = await turn();
  await expect.poll(turn).not.toBe(from);
  expect(await title.boundingBox()).toEqual(place);
  await shown(page, 3);
  await expect(mark).toHaveCount(0);
  expect(await title.boundingBox()).toEqual(place);
});

for (const [width, theme] of [
  [1440, 'light'],
  [980, 'dark'],
] as const)
  test(`a template's chip, state and action are whole beside the tabs at ${width} (#8815)`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    await mount(page, at(8));
    await shown(page, 1);
    await frames(page);
    await tab(page, 10).click();
    const chip = page.locator('#tabs-fixture .template-badge');
    await expect(chip).toBeVisible();
    steady(await frames(page), 'to a template');
    const parts = await page
      .locator('#tabs-fixture .tmt-ui-topbar-controls')
      .evaluate((controls) => {
        const row = controls.parentElement!.getBoundingClientRect();
        const strip = controls.parentElement!.querySelector('.tmt-ui-topbar-lead')!;
        const start = strip.getBoundingClientRect().right;
        return [
          ...controls.querySelectorAll('.template-badge, .page-attention, button:not([hidden])'),
        ]
          .filter((node) => node.getClientRects().length)
          .map((node) => {
            const box = node.getBoundingClientRect();
            const whole =
              box.left >= start - 0.5 &&
              box.right <= row.right + 0.5 &&
              box.top >= row.top - 0.5 &&
              box.bottom <= row.bottom + 0.5 &&
              node.scrollWidth <= Math.ceil(box.width);
            return `${node.textContent}: ${whole ? 'whole' : JSON.stringify(box)}`;
          });
      });
    expect(parts.length).toBeGreaterThan(1);
    expect(parts.filter((part) => !part.endsWith(': whole'))).toEqual([]);
    await reviewScreenshot(page, `8815-template-${width}-${theme}.png`);
    // A wider face than any here: the chip then leaves the bar whole, and the tabs still stand.
    await page.addStyleTag({ content: '.template-badge { letter-spacing: 12px }' });
    const [place, wide] = await Promise.all(
      [page.locator('#tabs-fixture .colab-topbar-chips'), chip].map((one) => one.boundingBox()),
    );
    expect(wide!.width).toBeGreaterThan(place!.width);
    expect(wide!.y).toBeGreaterThanOrEqual(place!.y + place!.height);
    steady(await frames(page), 'with a chip too wide');
  });

test('a page chosen from "+N" by keyboard gives its tab the focus (#8815)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, at(20), { wait: 400 });
  await shown(page, 1);
  await page.getByRole('button', { name: /^\d+ more tabs/ }).focus();
  await page.keyboard.press('Enter');
  await page
    .getByRole('list', { name: /more tabs/ })
    .getByRole('button', { name: 'Topic 20', exact: true })
    .focus();
  await page.keyboard.press('Enter');
  await shown(page, 20);
  await expect(tab(page, 20)).toBeFocused();
});

test('the pointer leaves the focus on the strip: a close, "+N" and the phone list (#8815)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, at(20), { wait: 400 });
  await shown(page, 1);
  // The page on screen, closed by its button: its neighbour is chosen.
  await tab(page, 1).hover();
  await tab(page, 1)
    .getByRole('button', { name: /^Close/ })
    .click();
  await shown(page, 10);
  await expect(tab(page, 10)).toBeFocused();
  // One behind it: the chosen tab stays chosen.
  await tab(page, 3).hover();
  await tab(page, 3)
    .getByRole('button', { name: /^Close/ })
    .click();
  await expect(tab(page, 3)).toHaveCount(0);
  await expect(tab(page, 10)).toBeFocused();
  await page.getByRole('button', { name: /^\d+ more tabs/ }).click();
  await page
    .getByRole('list', { name: /more tabs/ })
    .getByRole('button', { name: 'Topic 20', exact: true })
    .click();
  await shown(page, 20);
  await expect(tab(page, 20)).toBeFocused();
  await page.setViewportSize({ width: 390, height: 844 });
  const count = page.locator('#tabs-fixture').getByRole('button', { name: /^\d+ tabs$/ });
  await count.click();
  await page.getByRole('dialog').getByRole('button', { name: 'Topic 15', exact: true }).click();
  await shown(page, 15);
  await expect(count).toBeFocused();
});
