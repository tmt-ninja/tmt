import { expect, test, type Page } from '@playwright/test';
import { chatAction, commentsAction, toolAction } from '../test/page-actions.js';

// The side panel slides from its edge while the page column moves with it (#8816). The page takes
// its new width once, so a test can hold the movement still and compare it with the page at rest.
const fixture = '/test/ask-page-browser.tsx';
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
const moving = (page: Page) => page.locator('[data-side-panel-moving]');
const pagePanel = (page: Page) => page.locator('.tmt-side-panel[aria-label="Page panel"]');
const resources = (page: Page) => toolAction(page, /^Resources/);

async function open(page: Page, width: number, options: Record<string, unknown> = {}) {
  await page.setViewportSize({ width, height: 900 });
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await page.goto('/test/ask-page-browser.html');
  await run(page, 'mount', { structured: true, structuredOutline: true, ...options });
  await expect(chatAction(page)).toBeVisible();
  if (options.structured !== false) {
    await expect(page.locator('[data-block-id]').first()).toBeVisible();
    // The page's height is compared: its last blocks have come too (#9038).
    await expect(page.locator('.tmt-block-later')).toHaveCount(0);
  }
}
/** The base duration, long enough to look at a movement while it runs. */
const slow = (page: Page) =>
  page.evaluate(() =>
    document.documentElement.style.setProperty('--tmt-ui-motion-base', '600000ms'),
  );
/** Puts every movement at `part` of its time; 1 ends it. */
const seek = (page: Page, part: number) =>
  page.evaluate(async (part) => {
    // A movement that is turned round starts again in the next frame.
    await new Promise(requestAnimationFrame);
    for (const animation of document.getAnimations()) {
      const { duration } = animation.effect!.getTiming();
      if (Number(duration) < 60_000) continue;
      if (part === 1) animation.finish();
      else {
        // Close travels with Chat. Hold its on-screen position for a real pointer press.
        animation.pause();
        animation.currentTime = Number(duration) * part;
      }
    }
  }, part);
/** The layout gives a place as a float that can be a hair short of it, 899.99994 for 900 (#9412).
 * A tenth of a pixel is nothing that a person sees. */
const HAIR = 0.1;
const places = (page: Page) =>
  page.evaluate(() => {
    const box = (selector: string) => {
      const node = document.querySelector<HTMLElement>(selector);
      if (!node) return null;
      const { left, top } = node.getBoundingClientRect();
      return { left, top, width: node.offsetWidth, height: node.offsetHeight };
    };
    return {
      stage: box('.structured-page-stage')!,
      title: box('.page-mobile-title')!,
      panel: box('.tmt-side-panel[aria-label="Page panel"]')!,
      over: document.documentElement.scrollWidth - document.documentElement.clientWidth,
      scroll: scrollY,
    };
  });

test('the column takes its width once and moves with the panel both ways', async ({ page }) => {
  await open(page, 1440);
  const closed = await places(page);
  await slow(page);
  await chatAction(page).click();
  await expect(moving(page)).toHaveCount(1);
  await seek(page, 0);
  const start = await places(page);
  // The first frame: the column stands where it was, in the width it will keep.
  expect(start.stage.left).toBeCloseTo(closed.stage.left, 0);
  expect(start.panel.left).toBeGreaterThanOrEqual(1440 - HAIR);
  await seek(page, 0.5);
  const middle = await places(page);
  await seek(page, 1);
  await expect(moving(page)).toHaveCount(0);
  const opened = await places(page);
  expect(opened.panel.left).toBe(1440 - 12 - 48 - 384);
  expect(opened.stage.left).toBeLessThan(closed.stage.left);
  for (const part of [start, middle]) {
    expect(part.stage.width).toBe(opened.stage.width);
    expect(part.stage.height).toBe(opened.stage.height);
    expect(part.over).toBe(0);
  }
  expect(middle.stage.left).toBeLessThan(start.stage.left);
  expect(middle.stage.left).toBeGreaterThan(opened.stage.left);
  // The title goes with its column.
  expect(middle.title.left - opened.title.left).toBeCloseTo(
    middle.stage.left - opened.stage.left,
    0,
  );

  await chatAction(page).click();
  await seek(page, 0);
  const leaving = await places(page);
  expect(leaving.stage.left).toBeCloseTo(opened.stage.left, 0);
  expect(leaving.stage.width).toBe(closed.stage.width);
  expect(leaving.panel.left).toBeCloseTo(opened.panel.left, 0);
  // It is gone for the reader from the first moment, and keeps what it showed on its way out.
  await expect(pagePanel(page)).toHaveAttribute('hidden', '');
  await expect(pagePanel(page)).toHaveAttribute('inert', '');
  await expect(chatAction(page)).toBeFocused();
  await seek(page, 1);
  await expect(pagePanel(page)).toBeHidden();
  expect((await places(page)).stage).toEqual(closed.stage);
});

test('a second click turns the movement round from where it is', async ({ page }) => {
  await open(page, 1440);
  const closed = await places(page);
  await slow(page);
  await chatAction(page).click();
  // Close is at the far end of the sliding panel, so it must have entered the viewport.
  await seek(page, 0.7);
  await expect(chatAction(page)).toBeInViewport();
  const before = await places(page);
  expect(before.panel.left).toBeGreaterThan(1440 - 12 - 48 - 384);
  await chatAction(page).click();
  await seek(page, 0);
  const after = await places(page);
  expect(Math.abs(after.panel.left - before.panel.left)).toBeLessThan(2);
  expect(Math.abs(after.stage.left - before.stage.left)).toBeLessThan(2);
  expect(after.stage.width).toBe(closed.stage.width);
  await seek(page, 1);
  await expect(pagePanel(page)).toBeHidden();
  expect((await places(page)).stage).toEqual(closed.stage);
});

// What a person gets today: a click needs its press and its release on the same button. Early in
// the slide the button leaves the pointer in between, and the press does nothing.
test('a press on a travelling button counts only if the button is still under the pointer', async ({
  page,
}) => {
  await open(page, 1440);
  await slow(page);
  const close = chatAction(page);
  const press = async (from: number, to: number) => {
    await close.click();
    await seek(page, from);
    const at = (await close.boundingBox())!;
    const x = at.x + at.width / 2;
    await page.mouse.move(x, at.y + at.height / 2);
    await page.mouse.down();
    await seek(page, to);
    const then = (await close.boundingBox())!;
    expect(then.x).toBeLessThan(at.x - 2);
    await page.mouse.up();
    return x < then.x + then.width;
  };
  // Late in the slide it moves less than half its width.
  expect(await press(0.7, 0.9)).toBe(true);
  await expect(pagePanel(page)).toHaveAttribute('hidden', '');
  await seek(page, 1);
  await expect(pagePanel(page)).toBeHidden();
  await expect(moving(page)).toHaveCount(0);

  // Early it goes on without the pointer: the panel stays open, and the next press closes it.
  expect(await press(0.6, 0.9)).toBe(false);
  await seek(page, 1);
  await expect(moving(page)).toHaveCount(0);
  await expect(pagePanel(page)).toBeVisible();
  await close.click();
  await expect(pagePanel(page)).toHaveAttribute('hidden', '');
});

test('typing and Escape work while the panel is still on its way', async ({ page }) => {
  await open(page, 1440);
  await slow(page);
  await chatAction(page).click();
  await seek(page, 0.1);
  const message = pagePanel(page).getByRole('combobox', { name: 'Message', exact: true });
  await message.focus();
  await page.keyboard.type('Already here');
  await expect(message).toHaveText('Already here');
  await expect(moving(page)).toHaveCount(1);
  await page.keyboard.press('Escape');
  await expect(pagePanel(page)).toHaveAttribute('hidden', '');
  await seek(page, 1);
  await expect(pagePanel(page)).toBeHidden();
});

test('another panel or tab changes the content in place', async ({ page }) => {
  await open(page, 1440);
  await chatAction(page).click();
  await expect(moving(page)).toHaveCount(0);
  const opened = await places(page);
  await slow(page);
  await (await commentsAction(page)).click();
  await expect(pagePanel(page).locator('.discussion-region[data-panel="comments"]')).toBeVisible();
  expect((await places(page)).stage).toEqual(opened.stage);
  expect((await places(page)).panel.width).toBe(384);
  await expect(moving(page)).toHaveCount(0);
  await (await resources(page)).click();
  await expect(page.locator('.tmt-side-panel[aria-label="Resources"]')).toBeVisible();
  await expect(pagePanel(page)).toBeHidden();
  await expect(moving(page)).toHaveCount(0);
  expect((await places(page)).stage).toEqual(opened.stage);
  await (await resources(page)).click();
  // Resources keeps its list while it leaves.
  await seek(page, 0.5);
  await expect(
    page.locator('.tmt-side-panel[data-leaving] .tmt-side-panel-body > *'),
  ).not.toHaveCount(0);
  await seek(page, 1);
  await expect(page.locator('.tmt-side-panel[data-leaving]')).toHaveCount(0);
});

test('the line at the top of the window stays there', async ({ page }) => {
  await open(page, 1440, { outlineSections: 40 });
  await page.evaluate(() => scrollTo(0, 2400));
  const line = () =>
    page.evaluate(() => {
      const scope = window as unknown as { held?: Range };
      if (!scope.held) {
        const bar = document.querySelector('.tmt-ui-shell-bar')!.getBoundingClientRect().bottom;
        const stage = document.querySelector('.structured-page-stage')!.getBoundingClientRect();
        const caret = document.caretPositionFromPoint(stage.left + 70, bar + 1)!;
        scope.held = document.createRange();
        scope.held.setStart(caret.offsetNode, caret.offset);
      }
      return scope.held.getBoundingClientRect().top;
    });
  const before = await line();
  await chatAction(page).click();
  await expect(moving(page)).toHaveCount(0);
  expect(Math.abs((await line()) - before)).toBeLessThan(2);
  await chatAction(page).click();
  await expect(pagePanel(page)).toBeHidden();
  expect(Math.abs((await line()) - before)).toBeLessThan(2);
});

test('an HTML page keeps the line at the top of the window', async ({ page }) => {
  await open(page, 1440, { structured: false, structuredOutline: false, layout: 'column' });
  await run(page, 'largePage', { paragraphs: 120, threads: 0 });
  const frame = page.frameLocator('#ask-page-fixture iframe');
  await expect(frame.locator('#para-119')).toBeAttached();
  await page.evaluate(() => scrollTo(0, 2000));
  const bar = await page.evaluate(
    () => document.querySelector('.tmt-ui-shell-bar')!.getBoundingClientRect().bottom,
  );
  const tops = () =>
    frame.locator('p').evaluateAll((all) => all.map((node) => node.getBoundingClientRect().top));
  const frameTop = async () => (await page.locator('#ask-page-fixture iframe').boundingBox())!.y;
  await expect.poll(() => page.evaluate(() => scrollY)).toBe(2000);
  const before = await tops();
  const offset = await frameTop();
  const first = before.findIndex((top) => top + offset > bar);
  // Its width and the window's place change in the same painted frame, so no frame shows the page
  // elsewhere.
  const painted = await page.evaluateHandle(() => {
    const frame = document.querySelector('#ask-page-fixture iframe')!;
    const seen: { width: number; y: number }[] = [];
    const look = () => {
      seen.push({ width: frame.clientWidth, y: scrollY });
      requestAnimationFrame(look);
    };
    look();
    return seen;
  });
  await chatAction(page).click();
  // The frame takes its new width once it has measured it.
  await expect
    .poll(() => painted.evaluate((seen) => seen.at(-1)!.width < seen[0]!.width))
    .toBe(true);
  await expect
    .poll(async () =>
      Math.abs((await tops())[first]! + (await frameTop()) - (before[first]! + offset)),
    )
    // The line above it is held; it can take one more line in the narrower column.
    .toBeLessThan(60);
  const frames = await painted.jsonValue();
  const wide = frames[0]!;
  const narrow = frames.at(-1)!;
  expect(narrow.width).toBeLessThan(wide.width);
  expect(narrow.y).toBeGreaterThan(wide.y);
  expect(frames.filter(({ width, y }) => (width === wide.width) !== (y === wide.y))).toEqual([]);
  await chatAction(page).click();
  await expect(pagePanel(page)).toBeHidden();
  await expect.poll(() => page.evaluate(() => scrollY)).toBe(wide.y);
});

test('a phone gets full screen Chat from below', async ({ page }) => {
  await open(page, 390);
  const closed = await places(page);
  await slow(page);
  await chatAction(page).click();
  await seek(page, 0);
  const start = await places(page);
  expect(start.panel.top).toBeGreaterThanOrEqual(900 - HAIR);
  expect(start.panel.left).toBe(0);
  expect(start.stage).toEqual(closed.stage);
  await seek(page, 1);
  await expect(moving(page)).toHaveCount(0);
  const opened = await places(page);
  expect(opened.panel).toMatchObject({ top: 0, left: 0, height: 900, width: 390 });
  expect(opened.over).toBe(0);
});

test('nothing moves under reduced motion or on a page that opens with its panel', async ({
  page,
}) => {
  await page.addInitScript(() => {
    const scope = window as unknown as { moved: number };
    scope.moved = 0;
    const animate = Element.prototype.animate;
    Element.prototype.animate = function (...args) {
      if (this.closest('.tmt-side-panel, .workspace')) scope.moved++;
      return animate.apply(this, args);
    };
  });
  const moved = () => page.evaluate(() => (window as unknown as { moved: number }).moved);
  await open(page, 1440);
  await chatAction(page).click();
  await expect(moving(page)).toHaveCount(0);
  // The panel and, with it, the column.
  expect(await moved()).toBeGreaterThan(1);
  await open(page, 1440);
  await expect(pagePanel(page)).toBeVisible();
  expect((await places(page)).panel.left).toBe(1440 - 12 - 48 - 384);
  expect(await moved()).toBe(0);
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await chatAction(page).click();
  await expect(pagePanel(page)).toBeHidden();
  await chatAction(page).click();
  await expect(pagePanel(page)).toBeVisible();
  expect(await moved()).toBe(0);
});
