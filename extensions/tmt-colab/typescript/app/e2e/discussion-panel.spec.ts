import { mkdirSync } from 'node:fs';
import { expect, test, type Page } from '@playwright/test';
import { chatRegion, commentsClose, commentsRegion, openCard } from '../test/comments-region.js';
import {
  chatAction,
  commentsAction,
  pageAction,
  chooseThreadFilter,
} from '../test/page-actions.js';

/** Pages of tests whose cases run as steps, each case with one load. */
const stepped = new WeakSet<Page>();
/** Loads the app, or in a stepped test after its first case, resets the loaded page for the next
 * fixture mount. */
async function load(page: Page) {
  // A test that runs its cases as steps loads the page once; each case's fixture mount then replaces the
  // fixture's root, router and Remote double in place, with what a new tab would have: no stored
  // records (local, session or device storage), no selection or hover, no explicit theme, at the
  // top. Fixture module state the remount does not replace is listed in the PR (#7705).
  if (stepped.has(page) && page.url() !== 'about:blank') {
    await page.mouse.move(0, 0);
    await page.evaluate(async () => {
      localStorage.clear();
      sessionStorage.clear();
      await new Promise<void>((resolve, reject) => {
        const request = indexedDB.deleteDatabase('tmt-colab');
        request.onsuccess = () => resolve();
        request.onerror = () => reject(request.error);
      });
      getSelection()?.removeAllRanges();
      window.scrollTo(0, 0);
      delete document.documentElement.dataset.theme;
    });
  } else await page.goto('/');
}
const fixture = '/test/ask-page-browser.tsx';
async function run(page: Page, method: string, argument?: unknown) {
  return page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
}

const sidePanel = (page: Page) =>
  page.locator('#ask-page-fixture .tmt-side-panel[aria-label="Page panel"]');

for (const width of [1440, 390])
  for (const structured of [false, true])
    test(`#7572 ${structured ? 'blocks' : 'HTML'} starts closed with Open and remembers choices at ${width}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      const visit = async () => {
        await page.goto('/');
        await run(page, 'mount', { creator: true, structured });
        const host = page.locator('#ask-page-fixture');
        await expect(
          structured
            ? host.locator('[data-block-id]').first()
            : host.frameLocator('iframe').locator('#selected'),
        ).toBeVisible();
      };
      const filter = commentsRegion(page).getByRole('button', {
        name: 'Thread filter',
        exact: true,
      });
      await visit();
      await expect(sidePanel(page)).toBeHidden();
      await commentsAction(page).click();
      await expect(filter).toHaveText('Open');
      await chooseThreadFilter(page, 'All');
      await visit();
      await expect(filter).toHaveText('All');
      await commentsClose(page, 'empty').click();
      await visit();
      await expect(sidePanel(page)).toBeHidden();
      await commentsAction(page).click();
      await expect(filter).toHaveText('All');
    });

/** Five numbered threads; the fifth is resolved. A marker opens the first one's Discussion view. */
async function openFirst(page: Page, width = 1440) {
  await page.setViewportSize({ width, height: 900 });
  await load(page);
  await run(page, 'mount', { creator: true });
  await run(page, 'annotationLook');
  const frame = page.frameLocator('#ask-page-fixture iframe');
  await frame.locator('[data-colab-thread]').filter({ hasText: /^1$/ }).click();
  const panel = commentsRegion(page);
  // Comments shows the thread's Discussion view in the side panel's tab (#7026).
  await expect(panel.getByTestId('comments-panel')).toHaveAttribute('data-view', 'discussion');
  return { frame, panel };
}
// A selection's window leads Comments over the selected thread, which stays mounted under it, and
// every composer shares the binding's one agent directory read (#7087): annotating passage after
// passage reads nothing more (the Resolve-all scale case, #5871).
test('new threads in Comments share the agent directory read', async ({ page }) => {
  const { frame, panel } = await openFirst(page);
  await expect(panel.getByRole('combobox', { name: 'Message', exact: true })).toBeVisible();
  const reads = async () => ((await run(page, 'directoryProof')) as { reads: number }).reads;
  const settled = () =>
    page.evaluate(
      () =>
        new Promise<void>((resolve) =>
          requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
        ),
    );
  await expect.poll(reads).toBeGreaterThan(0);
  const before = await reads();
  const window = page.getByRole('dialog', { name: 'Annotate selection' });
  for (let count = 1; count <= 6; count++) {
    await frame.locator('#selected').evaluate((node) => {
      const range = node.ownerDocument.createRange();
      range.selectNodeContents(node);
      const selection = node.ownerDocument.getSelection()!;
      selection.removeAllRanges();
      selection.addRange(range);
    });
    await page.getByTestId('selection-ask').click();
    await expect(window.getByRole('combobox', { name: 'Message', exact: true })).toBeFocused();
    // A mount starts its read in an effect: once two frames have drawn, any read has started.
    await settled();
    expect(await reads()).toBe(before);
    await page.keyboard.press('Escape');
    await expect(window).toHaveCount(0);
    // The selected thread shows again, the same mounted view.
    await expect(panel.getByTestId('comments-panel')).toHaveAttribute('data-view', 'discussion');
    await settled();
    expect(await reads()).toBe(before);
  }
});

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`Comments' arrows keep their icon box at ${width}px in ${theme}`, async ({
      page,
    }, info) => {
      await page.emulateMedia({ colorScheme: theme });
      const { panel } = await openFirst(page, width);
      for (const name of ['Previous', 'Next']) {
        const button = panel.getByRole('button', { name, exact: true });
        await expect(button).toBeVisible();
        await expect(button).toHaveCSS('width', '26px');
        await expect(button).toHaveCSS('height', '26px');
        const icon = await button.locator('svg').boundingBox();
        expect(icon).not.toBeNull();
        expect(icon!.width).toBe(16);
        expect(icon!.height).toBe(16);
      }
      await expect(panel.getByRole('button', { name: 'Previous', exact: true })).toBeDisabled();
      await panel.getByRole('button', { name: 'Next', exact: true }).click();
      await expect(panel.getByRole('button', { name: 'Previous', exact: true })).toBeEnabled();
      const captures = process.env.COLAB_CAPTURE_DIR ?? info.outputDir;
      mkdirSync(captures, { recursive: true });
      await page.screenshot({ path: `${captures}/discussion-${width}-${theme}.png` });
    });

test('Discussion never offers page-level comment creation', async ({ page }) => {
  const { panel } = await openFirst(page);
  await expect(panel.getByRole('button', { name: '+ Comment on page' })).toHaveCount(0);
  await chooseThreadFilter(page, 'Needs you');
  await expect(panel.getByRole('button', { name: '+ Comment on page' })).toHaveCount(0);
});

for (const viewport of [
  { width: 1440, height: 900 },
  { width: 1280, height: 720 },
  { width: 390, height: 900 },
])
  test(`Comments fills the panel under its tabs at ${viewport.width}x${viewport.height}`, async ({
    page,
  }) => {
    const { panel } = await openFirst(page, viewport.width);
    await page.setViewportSize(viewport);
    const [frame, tabs, region] = await Promise.all([
      sidePanel(page).boundingBox(),
      sidePanel(page).locator('.tmt-ui-tabs-header').boundingBox(),
      panel.boundingBox(),
    ]);
    expect(region!.y).toBeCloseTo(tabs!.y + tabs!.height, 0);
    // Comments fills the floating panel up to its 1px border on desktop and phone.
    const edge = await sidePanel(page).evaluate((node) =>
      parseFloat(getComputedStyle(node).borderBottomWidth),
    );
    expect(edge).toBe(1);
    expect(region!.y + region!.height).toBeCloseTo(frame!.y + frame!.height - edge, 0);
    // The composer stays where it is while the thread scrolls.
    const composer = panel.locator('.conversation-composer');
    const before = (await composer.boundingBox())!;
    expect(before.y + before.height).toBeLessThanOrEqual(region!.y + region!.height + 0.5);
    await panel.locator('.discussion-region').evaluate((node) => {
      node.scrollTop = 0;
    });
    expect((await composer.boundingBox())!.y).toBe(before.y);
  });

test('Chat and Comments share the panel and the page stays interactive', async ({ page }) => {
  const { frame, panel } = await openFirst(page, 1440);
  const comments = (await panel.boundingBox())!;
  await chatAction(page).click();
  const chat = chatRegion(page);
  await expect(chat).toBeVisible();
  expect((await chat.boundingBox())!).toEqual(comments);
  await expect(page.locator('#ask-page-fixture .tmt-ui-drawer[open]')).toHaveCount(0);
  await frame.getByText('Keep the preview focused.', { exact: true }).click();
  await expect(chat).toBeVisible();
  await frame.locator('[data-colab-thread]').filter({ hasText: /^1$/ }).click();
  await expect(chat).toBeHidden();
  await expect(panel.getByTestId('comments-panel')).toHaveAttribute('data-view', 'discussion');
});

const highlights = (frame: ReturnType<Page['frameLocator']>) =>
  frame.locator('html').evaluate(() => ({
    quiet: CSS.highlights.has('colab-quiet'),
    selected: CSS.highlights.has('colab-selected'),
  }));

for (const width of [1440, 390])
  test(`the caption arrows walk numbered threads and the position stays static at ${width}px`, async ({
    page,
  }) => {
    const { panel } = await openFirst(page, width);
    // All includes the resolved fifth thread.
    await chooseThreadFilter(page, 'All');
    const position = panel.locator('.discussion-position');
    const previous = panel.getByRole('button', { name: 'Previous', exact: true });
    const next = panel.getByRole('button', { name: 'Next', exact: true });
    const title = panel.locator('.discussion-quote q');
    const quotes = [
      'Check the mobile layout before release.',
      'Make sure the Remote door restarts cleanly after the upgrade on every supported platform, including the slower CI runners.',
      'first range',
      'second range',
      'old decision text',
    ];
    await expect(position).toHaveText('1 / 5');
    await expect(previous).toBeDisabled();
    await expect(title).toHaveText(quotes[0]!);
    // The title is the passage and its number; the position shows the same number.
    await expect(panel.locator('.discussion-quote .annotation-number')).toHaveText('1');
    for (const [index, quote] of quotes.entries()) {
      if (index > 0) await next.click();
      await expect(position).toHaveText(`${index + 1} / 5`);
      await expect(title).toHaveText(quote);
      await expect(panel.locator('.discussion-quote .annotation-number')).toHaveText(
        String(index + 1),
      );
    }
    await expect(next).toBeDisabled();
    await previous.click();
    await expect(position).toHaveText('4 / 5');
    await expect(title).toHaveText(quotes[3]!);
    await expect(position).toHaveJSProperty('tagName', 'SPAN');
    await expect(panel.getByTestId('annotation-row')).toHaveCount(0);
  });

test('an open thread draws the selected look on its passage and a resolved one only a quiet dashed mark', async ({
  page,
}) => {
  const { frame, panel } = await openFirst(page);
  await chooseThreadFilter(page, 'All');
  await expect.poll(() => highlights(frame)).toEqual({ quiet: false, selected: true });
  // Walking to the resolved thread: its passage keeps only the dashed mark, no selected look.
  const next = panel.getByRole('button', { name: 'Next', exact: true });
  for (let index = 0; index < 4; index++) await next.click();
  await expect(panel.locator('.discussion-position')).toHaveText('5 / 5');
  await expect(panel.getByTestId('discussion-state')).toContainText('Resolved');
  await expect.poll(() => highlights(frame)).toEqual({ quiet: true, selected: false });
  // And back to an open thread: the dashed mark goes, the selected look returns.
  await panel.getByRole('button', { name: 'Previous', exact: true }).click();
  await expect.poll(() => highlights(frame)).toEqual({ quiet: false, selected: true });
});

test('the anchor title shows its passage in the page and an open thread has no state line or footer', async ({
  page,
}) => {
  const { panel } = await openFirst(page);
  await expect(panel.getByTestId('discussion-state')).toHaveCount(0);
  await expect(panel.locator('.discussion-footer')).toHaveCount(0);
  await expect(panel.locator('.discussion-title')).toHaveCount(0);
  // The title is one control: its name says what it does and which passage it is about.
  const anchor = panel.getByRole('button', { name: /^Show in the page: Check the mobile/ });
  await expect(anchor).toBeVisible();
  await expect(anchor).toHaveAttribute('title', 'Check the mobile layout before release.');
});

test('Resolve and Reopen are labelled actions that fit the caption at each width', async ({
  page,
}) => {
  test.setTimeout(3 * 30_000);
  stepped.add(page);
  for (const width of [1440, 800, 390])
    await test.step(`${width}px`, async () => {
      const { panel } = await openFirst(page, width);
      const caption = panel.locator('.discussion-caption');
      const resolve = caption.getByRole('button', { name: 'Resolve', exact: true });
      await expect(resolve).toBeVisible();
      await expect(resolve).toHaveText('Resolve');
      await expect(resolve).toHaveClass(/tmt-ui-action/);
      // Nothing is cut or covered: every control sits inside the caption and none overlaps another.
      const row = async () =>
        caption.evaluate((node) => {
          const box = node.getBoundingClientRect();
          // The outer caption spans from the tab rule to the scroll edge, even as that edge fades.
          const band = node.closest('.tmt-side-panel-caption')!.getBoundingClientRect();
          const items = [...node.querySelectorAll<HTMLElement>('.discussion-position, button')].map(
            (item) => {
              const rect = item.getBoundingClientRect();
              return { top: rect.top, bottom: rect.bottom, left: rect.left, right: rect.right };
            },
          );
          const overlap = (a: (typeof items)[number], b: (typeof items)[number]) =>
            a.left < b.right - 0.5 &&
            b.left < a.right - 0.5 &&
            a.top < b.bottom - 0.5 &&
            b.top < a.bottom - 0.5;
          return {
            centered: items.every(
              (item) => Math.abs((item.top + item.bottom - band.top - band.bottom) / 2) < 0.5,
            ),
            fits: node.scrollWidth <= node.clientWidth + 1,
            inside: items.every((item) => item.left >= box.left - 1 && item.right <= box.right + 1),
            apart: items.every((item, index) =>
              items.slice(index + 1).every((other) => !overlap(item, other)),
            ),
          };
        });
      expect(await row()).toEqual({ centered: true, fits: true, inside: true, apart: true });
      await chooseThreadFilter(page, 'All');
      await resolve.click();
      const reopen = caption.getByRole('button', { name: 'Reopen', exact: true });
      await expect(reopen).toHaveText('Reopen');
      expect(await row()).toEqual({ centered: true, fits: true, inside: true, apart: true });
      // Its turns' avatars are 24px.
      await expect(panel.locator('.tmt-ui-avatar').first()).toHaveCSS('width', '24px');
    });
});

for (const width of [1440, 800, 390])
  test(`a wider font overlaps nothing in the caption at ${width}px`, async ({ page }) => {
    const { panel } = await openFirst(page, width);
    await page.addStyleTag({
      content: '.discussion-caption * { letter-spacing: 1.5px !important; }',
    });
    const overlap = await panel.locator('.discussion-caption').evaluate((node) => {
      const box = node.getBoundingClientRect();
      const items = [...node.querySelectorAll<HTMLElement>('.discussion-position, button')].map(
        (item) => item.getBoundingClientRect(),
      );
      const crossed = items.some((a, index) =>
        items
          .slice(index + 1)
          .some(
            (b) =>
              a.left < b.right - 0.5 &&
              b.left < a.right - 0.5 &&
              a.top < b.bottom - 0.5 &&
              b.top < a.bottom - 0.5,
          ),
      );
      return {
        crossed,
        inside: items.every((rect) => rect.left >= box.left - 1 && rect.right <= box.right + 1),
      };
    });
    expect(overlap).toEqual({ crossed: false, inside: true });
  });

test("Comments has one rule under the tabs and its thread and composer inset on the panel's surface at each width", async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    await test.step(`${width}px`, async () => {
      const { panel } = await openFirst(page, width);
      // One horizontal rule between the tabs and the thread: the tabs' own. The caption draws none, the
      // last turn ends the thread and the composer starts without a rule above it.
      await expect(sidePanel(page).locator('.tmt-ui-tabs-header')).toHaveCSS(
        'border-bottom-width',
        '1px',
      );
      await expect(panel.locator('.tmt-side-panel-caption')).toHaveCSS(
        'border-bottom-width',
        '0px',
      );
      const composer = panel.locator('.conversation-composer');
      const turns = panel.locator('.conversation-turn');
      await expect(turns.last()).toHaveCSS('border-bottom-width', '0px');
      await expect(composer).toHaveCSS('border-top-width', '0px');
      // The composer is on the panel's sheet surface, never a band of another colour.
      const surface = await sidePanel(page).evaluate(
        (node) => getComputedStyle(node).backgroundColor,
      );
      await expect(composer).toHaveCSS('background-color', surface);
      // The thread and its composer keep Chat's 16px inset from the panel's edges.
      const region = (await panel.boundingBox())!;
      for (const part of [turns.first(), composer]) {
        const box = (await part.boundingBox())!;
        expect(box.x - region.x).toBeCloseTo(16, 0);
        expect(region.x + region.width - box.x - box.width).toBeCloseTo(16, 0);
      }
      // The field alone keeps its border: some box around the editor inside the composer draws it.
      const bordered = await composer.locator('.rich-input-field').evaluate((node) => {
        for (let box = node.parentElement; box; box = box.parentElement) {
          if (getComputedStyle(box).borderTopWidth === '1px') return true;
          if (box.classList.contains('conversation-composer')) return false;
        }
        return false;
      });
      expect(bordered).toBe(true);
    });
});

for (const width of [1440, 390])
  test(`Open excludes resolved threads and All walks them at ${width}px`, async ({ page }) => {
    const { panel } = await openFirst(page, width);
    const position = panel.locator('.discussion-position');
    await expect(position).toHaveText('1 / 4');
    await chooseThreadFilter(page, 'All');
    await expect(position).toHaveText('1 / 5');
    for (let index = 0; index < 4; index++)
      await panel.getByRole('button', { name: 'Next', exact: true }).click();
    await expect(panel.locator('.discussion-quote q')).toHaveText('old decision text');
    await expect(panel.getByTestId('discussion-state')).toContainText('Resolved');
    // The resolved fifth thread leaves Open, so Comments shows the four open cards (#7089).
    await chooseThreadFilter(page, 'Open');
    await expect(panel.getByTestId('comments-list').locator('.tmt-thread-card')).toHaveCount(4);
    await expect(commentsAction(page)).toHaveAccessibleName('Comments (4)');
  });

test('the All preference survives remount and does not depend on successful browser storage', async ({
  page,
}) => {
  await openFirst(page);
  await chooseThreadFilter(page, 'All');
  expect(await page.evaluate(() => localStorage.getItem('colab.comments.filter'))).toBe('all');
  await page.reload();
  await page.evaluate(async () => {
    const path = '/test/ask-page-browser.tsx';
    const fixture = await import(path);
    await fixture.mount({ creator: true });
    await fixture.annotationLook();
  });
  // Comments opens to its cards (#7089): All lists the resolved fifth thread too.
  await (await pageAction(page, 'Comments')).click();
  const cards = commentsRegion(page).getByTestId('comments-list').locator('.tmt-thread-card');
  await expect(cards).toHaveCount(5);
  await page.evaluate(() => {
    Storage.prototype.setItem = () => {
      throw new Error('quota');
    };
  });
  await chooseThreadFilter(page, 'Open');
  await expect(cards).toHaveCount(4);
});

test('resolving the final open thread removes it from Open immediately', async ({ page }) => {
  const { panel } = await openFirst(page);
  const resolve = panel.getByRole('button', { name: 'Resolve', exact: true });
  const cards = panel.getByTestId('comments-list').locator('.tmt-thread-card');
  for (let left = 4; left > 0; left--) {
    await resolve.click();
    await expect(commentsAction(page)).toHaveAccessibleName(`Comments (${left - 1})`);
    // A resolved thread leaves Open, so Comments shows the cards left (#7089).
    await expect(cards).toHaveCount(left - 1);
    if (left > 1) await openCard(page);
  }
  await expect(panel.getByTestId('comments-empty')).toContainText('Nothing waiting here.');
  await chooseThreadFilter(page, 'All');
  await expect(cards).toHaveCount(5);
});

test('closing Discussion clears its selected passage by button and Escape from the page', async ({
  page,
}) => {
  const { frame } = await openFirst(page);
  const selected = () => highlights(frame);
  await expect.poll(selected).toMatchObject({ selected: true });
  await commentsClose(page, 'discussion').click();
  await expect(commentsRegion(page)).toHaveCount(0);
  await expect.poll(selected).toMatchObject({ selected: false });

  await frame.locator('[data-colab-thread]').filter({ hasText: /^1$/ }).click();
  await expect.poll(selected).toMatchObject({ selected: true });
  // Escape must work with focus back in the page, not only inside the panel.
  await page.evaluate(() => {
    document.body.tabIndex = -1;
    document.body.focus();
  });
  await page.keyboard.press('Escape');
  await expect(commentsRegion(page)).toHaveCount(0);
  await expect.poll(selected).toMatchObject({ selected: false });
});

test('the Comments caption keeps control order and icon geometry', async ({ page }) => {
  const { panel } = await openFirst(page, 1440);
  // The rail's panel holds Chat, Comments and To-dos (#7157).
  await expect(sidePanel(page)).toHaveAccessibleName('Page panel');
  const caption = panel.locator('.discussion-caption');
  const position = caption.locator('.discussion-position');
  const filter = caption.getByRole('button', { name: 'Thread filter' });
  const previous = caption.getByRole('button', { name: 'Previous', exact: true });
  const next = caption.getByRole('button', { name: 'Next', exact: true });
  const resolve = caption.getByRole('button', { name: 'Resolve', exact: true });
  const all = caption.getByRole('button', { name: /Resolve all open/ });
  const items = [position, filter, previous, next, resolve, all];
  const boxes = await Promise.all(items.map((item) => item.boundingBox()));
  for (const box of boxes) expect(box).not.toBeNull();
  // One row, in order, centred on one line.
  const middle = boxes[0]!.y + boxes[0]!.height / 2;
  for (let i = 1; i < boxes.length; i++) {
    const current = boxes[i]!;
    expect(current.x).toBeGreaterThanOrEqual(boxes[i - 1]!.x + boxes[i - 1]!.width - 1);
    expect(current.y + current.height / 2).toBeCloseTo(middle, 0);
  }
  // The thread's actions end the row; the panel's Close ends the tabs' row above it.
  const row = (await caption.boundingBox())!;
  expect(boxes.at(-1)!.x + boxes.at(-1)!.width).toBeCloseTo(row.x + row.width, 0);
  const close = (await sidePanel(page)
    .getByRole('button', { name: 'Close (Esc)', exact: true })
    .boundingBox())!;
  expect(close.y + close.height).toBeLessThanOrEqual(row.y);
  await expect(position).toHaveCSS('font-size', '11px');
  await expect(filter).toHaveCSS('border-top-width', '1px');
  await expect(resolve).toHaveText('Resolve');
  for (const action of [previous, next, all]) {
    await expect(action).toHaveCSS('width', '26px');
    await expect(action).toHaveCSS('height', '26px');
    await expect(action.locator('svg')).toHaveCSS('width', '16px');
    await expect(action.locator('svg')).toHaveCSS('stroke-linecap', 'round');
  }
  await expect(caption.locator('.discussion-separator')).toHaveCount(1);
  await page.screenshot({ path: test.info().outputPath('discussion-mock1-1440-light.png') });
});

test('Escape returns focus to the marker that opened Discussion', async ({ page }) => {
  const { frame } = await openFirst(page);
  const marker = frame.locator('[data-colab-thread]').filter({ hasText: /^1$/ });
  await page.keyboard.press('Escape');
  await expect(commentsRegion(page)).toHaveCount(0);
  await expect(marker).toBeFocused();
  await marker.click();
  await expect(commentsRegion(page)).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(commentsRegion(page)).toHaveCount(0);
  await expect(marker).toBeFocused();
});

test('Escape returns focus to the grouped marker that opened Discussion', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await run(page, 'mount', { creator: true });
  await run(page, 'annotationLook');
  const group = page.frameLocator('#ask-page-fixture iframe').locator('[data-colab-group]');
  await group.click();
  await expect(commentsRegion(page)).toBeVisible();
  // A grouped marker opens Comments to its cards (#7089).
  await expect(commentsRegion(page).getByTestId('comments-list')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(commentsRegion(page)).toHaveCount(0);
  await expect(group).toBeFocused();
});

test('Resolve-all tooltip is below the Comments caption in each theme', async ({ page }, info) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const theme of ['light', 'dark'] as const) {
    await test.step(`${theme}`, async () => {
      await page.emulateMedia({ colorScheme: theme });
      const { panel } = await openFirst(page, 1440);
      const action = panel.getByRole('button', { name: 'Resolve all open (4)', exact: true });
      await action.hover();
      const tooltip = panel.locator('.tmt-ui-icon-action-tooltip:popover-open');
      await expect(tooltip).toBeVisible();
      await expect(tooltip).toHaveText('Resolve all open (4)');
      await expect(tooltip.locator('.tmt-ui-icon-action-tooltip-label')).toHaveCSS(
        'background-color',
        theme === 'light' ? 'rgb(255, 255, 255)' : 'rgb(35, 34, 31)',
      );
      const buttonBox = (await action.boundingBox())!;
      const tooltipBox = (await tooltip.boundingBox())!;
      expect(tooltipBox.y).toBeGreaterThanOrEqual(buttonBox.y + buttonBox.height);
      await page.screenshot({ path: info.outputPath(`mock1-tooltip-1440-${theme}.png`) });
    });
  }
});
