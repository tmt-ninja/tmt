import { expect, test, type Page } from '@playwright/test';
import { capturePath, captureTurn, loadingCaptures } from './captures.js';

/**
 * A page that opens slowly shows the header and one spinner, never the old screen, and a fast open
 * shows nothing at all. The open has no deadline: only a real failure ends the spinner. The router's
 * pending timers run on the page's fake clock, so every window is exact.
 */
const START = new Date('2026-10-09T00:00:00Z');

async function mount(page: Page, listedType?: 'blocks') {
  await page.clock.install({ time: START });
  await page.goto('/');
  await page.evaluate(async (listedType) => {
    const path = '/test/page-reentry-browser.tsx';
    (await import(/* @vite-ignore */ path)).mount(undefined, listedType);
  }, listedType);
  await expect(app(page).getByRole('link', { name: 'Alpha plan' })).toBeVisible();
}
const app = (page: Page) => page.locator('#reentry-fixture');
const frame = (page: Page) => app(page).locator('[data-page-frame]');
/** The bar's name of the page: its tab (#8814), or the title beside a phone's tabs button. */
const barTitle = (page: Page, name: string) =>
  page.viewportSize()!.width > 900
    ? app(page).getByRole('tab', { name, exact: true })
    : app(page).getByRole('heading', { level: 1, name });
const spinner = (page: Page) => frame(page).getByRole('status', { name: 'Opening page' });
/** Holds the next page load until `release()`, and records whether a frame was ever on screen. */
async function holdNextOpen(page: Page) {
  await page.evaluate(() => {
    const seen = { frame: false };
    (window as unknown as { frameSeen: typeof seen }).frameSeen = seen;
    new MutationObserver(() => {
      if (document.querySelector('#reentry-fixture [data-page-frame]')) seen.frame = true;
    }).observe(document.body, { subtree: true, childList: true });
    window.holdPages = new Promise<void>((resolve) => {
      (window as unknown as { releasePages: () => void }).releasePages = resolve;
    });
  });
}
const release = (page: Page) =>
  page.evaluate(() => (window as unknown as { releasePages: () => void }).releasePages());
const frameSeen = (page: Page) =>
  page.evaluate(() => (window as unknown as { frameSeen: { frame: boolean } }).frameSeen.frame);
/** Opens Alpha from the list with the clock stopped, so the test decides how long the load takes. */
async function openAlpha(page: Page) {
  await holdNextOpen(page);
  await page.clock.pauseAt(new Date(START.getTime() + 60_000));
  await app(page).getByRole('link', { name: 'Alpha plan' }).click();
  await expect.poll(() => page.evaluate(() => window.pageOpens.length)).toBe(1);
}
/** Runs the clock until the frame has given way: at most the 300 ms React holds a waiting screen,
 * counted from its drawing just after the clock stood still, so one step more. */
async function gone(page: Page) {
  for (let ran = 0; ran <= 300 && (await frame(page).count()); ran += 50) {
    // What was released reaches the screen without the clock.
    await expect(frame(page))
      .toHaveCount(0, { timeout: 200 })
      .catch(() => {});
    await page.clock.runFor(50);
  }
  await expect(frame(page)).toHaveCount(0);
}
const body = (page: Page) =>
  page.frameLocator('#reentry-fixture iframe').getByText('Body of Alpha plan.');

test('a fast open shows no frame', async ({ page }) => {
  await mount(page);
  await openAlpha(page);
  await page.clock.runFor(380);
  await release(page);
  await page.clock.runFor(500);
  await expect(body(page)).toBeVisible();
  expect(await frameSeen(page)).toBe(false);
});

test('a held open shows the frame by 400 ms and gives way as soon as the page is here', async ({
  page,
}) => {
  await mount(page);
  await openAlpha(page);
  await page.clock.runFor(390);
  await expect(frame(page)).toHaveCount(0);
  await page.clock.runFor(20);
  await expect(frame(page)).toBeVisible();

  // The real header with the title the list already held and one spinner, nothing of the page.
  await expect(barTitle(page, 'Alpha plan')).toBeVisible();
  await expect(spinner(page)).toBeVisible();
  await expect(frame(page).locator('[data-frame-line]')).toHaveCount(0);
  await expect(frame(page).getByText(/opening page/i)).toHaveCount(0);
  await expect(app(page).locator('iframe')).toHaveCount(0);
  await expect(
    frame(page).getByRole('button', {
      name: /files|share|export|manage/i,
    }),
  ).toHaveCount(0);
  // A first open reserves the outline and exposes only the window's Chat action.
  const tools = frame(page).getByRole('group', { name: 'Page tools' });
  await expect(tools.getByRole('button')).toHaveText(['Chat']);
  await expect(tools.getByRole('button', { name: 'Chat' })).toBeEnabled();
  await expect(tools.locator('.page-outline-slot[data-opening]')).toHaveCount(1);
  await expect(frame(page).getByText('More', { exact: true })).toHaveCount(0);
  // Reduced motion (this suite's default) shows the mark still.
  const animations = await frame(page).evaluate(
    (element) =>
      [element, ...element.querySelectorAll('*')].flatMap((node) => node.getAnimations()).length,
  );
  expect(animations).toBe(0);

  // The load ends just after the frame appeared: no minimum holds the page back (#9038). React
  // itself shows what replaces a waiting screen at most 300 ms after that screen came.
  await release(page);
  await gone(page);
  await expect(body(page)).toBeVisible();
  await expect(frame(page)).toHaveCount(0);
});

test('a slow open keeps spinning with no error until the page really opens', async ({ page }) => {
  await mount(page);
  await openAlpha(page);
  await page.clock.runFor(450);
  await expect(spinner(page)).toBeVisible();
  // There is no deadline on the open: a minute later the spinner still stands and nothing has failed.
  await page.clock.runFor(60_000);
  await expect(spinner(page)).toBeVisible();
  await expect(app(page).getByRole('alert')).toHaveCount(0);
  await expect(app(page).getByRole('link', { name: 'Return to space' })).toHaveCount(0);
  await release(page);
  await page.clock.runFor(100);
  await expect(body(page)).toBeVisible();
  await expect(frame(page)).toHaveCount(0);
});

test('a real open failure replaces the spinner with the existing error state', async ({ page }) => {
  await mount(page);
  await openAlpha(page);
  await page.clock.runFor(450);
  await expect(spinner(page)).toBeVisible();
  await page.evaluate(() => {
    window.failPages = 'Page unavailable · The open failed.';
  });
  await release(page);
  await gone(page);
  await expect(spinner(page)).toHaveCount(0);
  await expect(frame(page)).toHaveCount(0);
  await expect(app(page).getByText('Page unavailable · The open failed.')).toBeVisible();
  await expect(app(page).getByRole('link', { name: 'Return to space' })).toBeVisible();
  await expect(app(page).locator('iframe')).toHaveCount(0);
});

test('the spinner turns unless the reader prefers reduced motion', async ({ page }) => {
  await page.emulateMedia({ reducedMotion: 'no-preference' });
  await mount(page);
  await openAlpha(page);
  await page.clock.runFor(450);
  await expect(spinner(page)).toBeVisible();
  const ring = spinner(page).locator('.tmt-ui-busy-steps');
  const paint = () =>
    ring.evaluate((node) => {
      const style = getComputedStyle(node, '::before');
      return {
        animation: style.animationName,
        timing: style.animationTimingFunction,
        duration: style.animationDuration,
        cells: getComputedStyle(node).maskImage.match(/linear-gradient/g)?.length,
        visible: style.backgroundImage.includes('conic-gradient'),
        running: node.getAnimations({ subtree: true }).length,
      };
    });
  expect(await paint()).toEqual({
    animation: 'tmt-ui-busy',
    timing: 'steps(24)',
    duration: '1.44s',
    cells: 24,
    visible: true,
    running: 1,
  });
  await page.emulateMedia({ reducedMotion: 'reduce' });
  expect(await paint()).toMatchObject({ animation: 'none', running: 0, cells: 24, visible: true });
});

test('a page the list never held opens on the neutral word, not a guessed title', async ({
  page,
}) => {
  await mount(page);
  await holdNextOpen(page);
  await page.clock.pauseAt(new Date(START.getTime() + 60_000));
  await page.evaluate(() => {
    location.hash = '/pages/c0000009-1111-4111-8111-000000000001';
  });
  await page.clock.runFor(450);
  await expect(frame(page)).toBeVisible();
  await expect(barTitle(page, 'Opening page…')).toBeVisible();
  // Leave before the unknown page answers, so its refusal never reaches the log.
  await page.evaluate(() => {
    location.hash = '/';
  });
  await page.clock.runFor(400);
  await release(page);
});

test('going back to the list while the open is held works without an error', async ({ page }) => {
  const errors: string[] = [];
  page.on('pageerror', (error) => errors.push(error.message));
  await mount(page);
  await openAlpha(page);
  await page.clock.runFor(450);
  await expect(frame(page)).toBeVisible();
  await page.goBack();
  await page.clock.runFor(400);
  await expect(app(page).getByRole('link', { name: 'Alpha plan' })).toBeVisible();
  await expect(frame(page)).toHaveCount(0);
  await release(page);
  await page.clock.runFor(500);
  await expect(app(page).getByRole('link', { name: 'Alpha plan' })).toBeVisible();
  await expect(app(page).locator('iframe')).toHaveCount(0);
  expect(errors).toEqual([]);
});

for (const scheme of ['light', 'dark'] as const) {
  for (const width of [1440, 390]) {
    test(`the ring is centred where the page's text comes at ${width} px in ${scheme}`, async ({
      page,
    }) => {
      await page.emulateMedia({ colorScheme: scheme });
      await page.addInitScript((theme) => {
        document.documentElement.dataset.theme = theme;
      }, scheme);
      await page.setViewportSize({ width, height: 900 });
      await mount(page, 'blocks');
      await openAlpha(page);
      await page.clock.runFor(450);
      await expect(spinner(page)).toBeVisible();
      const overflow = await page.evaluate(
        () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
      );
      expect(overflow).toBeLessThanOrEqual(0);

      // The page's own head is there, and the ring is in the middle of its column below it.
      const title = await frame(page).locator('.page-mobile-title h1').boundingBox();
      const area = await frame(page).locator('.page-opening').boundingBox();
      const mark = await spinner(page).boundingBox();
      expect(title!.y + title!.height).toBeLessThanOrEqual(area!.y + 0.5);
      expect(area!.y + area!.height).toBeLessThanOrEqual(900);
      expect(mark!.width).toBeCloseTo(44, 0);
      expect(mark!.height).toBeCloseTo(44, 0);
      expect(mark!.x + mark!.width / 2).toBeCloseTo(area!.x + area!.width / 2, 0);
      expect(Math.abs(mark!.y + mark!.height / 2 - (area!.y + area!.height / 2))).toBeLessThan(12);

      // The body ink, with no words beside the mark.
      const [color, ink] = await spinner(page).evaluate((mark) => {
        const probe = document.createElement('span');
        probe.style.color = 'var(--tmt-ui-color-text)';
        mark.append(probe);
        const wanted = getComputedStyle(probe).color;
        probe.remove();
        return [getComputedStyle(mark).color, wanted];
      });
      expect(color).toBe(ink);
      expect((await spinner(page).innerText()).trim()).toBe('');
      const name = `page-opening-${width}-${scheme}`;
      await page.screenshot({
        path: loadingCaptures ? `${loadingCaptures}/${name}.png` : capturePath(name + '.png'),
      });
      await captureTurn(spinner(page).locator('.tmt-ui-busy-steps'), name);
    });
  }
}

test('a page the list says nothing of opens with the ring alone, in the middle', async ({
  page,
}) => {
  await mount(page);
  await openAlpha(page);
  await page.clock.runFor(450);
  const mark = (await spinner(page).boundingBox())!;
  await expect(frame(page).locator('.page-mobile-title')).toHaveCount(0);
  await expect(frame(page).locator('.page-outline')).toHaveCount(0);
  const area = (await frame(page).locator('.workspace').boundingBox())!;
  expect(mark.x + mark.width / 2).toBeCloseTo(area.x + area.width / 2, 0);
});
