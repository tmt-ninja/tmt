import { expect, test, type Locator, type Page } from '@playwright/test';
import { text } from '../src/strings.js';
import { moreAction } from '../test/page-actions.js';
import { capturePath, reviewScreenshot } from './captures.js';

/** The fixture's page IDs (`test/work-page-browser.tsx`): this page sits under Remote launch,
 * beside Remote copy deck, and has four sub-pages. */
const id = (n: number) => `20000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
const PAGE = { remote: id(1), launch: id(53), elsewhere: id(54) };

/** Pages of tests whose cases run as steps, each case with one mount. */
const stepped = new WeakSet<Page>();

async function expectStateInHeading(chip: Locator, width: number) {
  if (width > 900) return expect(chip).toHaveCount(0);
  // The phone sizes its bar from the chip, but only the page heading announces the state.
  await expect(chip).toHaveCSS('visibility', 'hidden');
  await expect(chip).toBeHidden();
}
async function mount(
  page: Page,
  scenario: 'tree' | 'empty' | 'filled' | 'work-fields' = 'tree',
  owner = true,
  tall = false,
) {
  // A test that runs its cases as steps loads the page once; each case's mount then replaces the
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
  await page.evaluate(
    async ([owner, scenario, tall]) => {
      const path = '/test/work-page-browser.tsx';
      (await import(path)).mountWorkPage(owner, scenario, tall);
    },
    [owner, scenario, tall] as const,
  );
  const bar = page.locator('.tmt-ui-topbar:visible');
  await expect(page.locator('.page-mobile-title:visible h1')).toHaveText(
    /^(?:COLAB-128\s+)?Release plan/,
  );
  return bar;
}

test('Work owner assignment and clear under the title at each width and theme', async ({
  page,
}) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width} ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
        await mount(page, 'work-fields');
        const owner = page.locator('.page-mobile-title:visible .page-meta-owner');
        const panel = page.getByRole('dialog', { name: 'Change owner' });
        const done = panel.getByRole('button', { name: 'Done', exact: true });
        const calls = () => page.evaluate(() => window.__workPage!.calls);
        await expect(owner).toHaveText('Owner gui-3');
        await owner.click();
        const search = panel.getByRole('searchbox');
        await search.fill('agy');
        await panel.getByRole('button', { name: 'gui-agy', exact: true }).click();
        await search.clear();
        await expect(panel.getByRole('button', { name: 'gui-agy', exact: true })).toHaveAttribute(
          'aria-pressed',
          'true',
        );
        expect(await calls()).toEqual([]);
        await expect(search).toBeInViewport({ ratio: 1 });
        await expect(done).toBeInViewport({ ratio: 1 });
        if (process.env.COLAB_CAPTURE_DIR)
          await reviewScreenshot(page, `meta-owner-${width}-${theme}.png`);
        await done.click();
        await expect(owner).toHaveText('Owner gui-agy');
        await expect(owner).toBeFocused();
        if (process.env.COLAB_CAPTURE_DIR)
          await reviewScreenshot(page, `meta-done-${width}-${theme}.png`);
        await owner.click();
        await panel.getByRole('button', { name: 'Unassigned' }).click();
        await done.click();
        await expect(owner).toHaveText('Owner Unassigned');
        expect(await calls()).toEqual([
          { page: 'notes', action: 'page.set', body: { owner: id(89) } },
          { page: 'notes', action: 'page.set', body: { owner: null } },
        ]);
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(
          true,
        );
      });
});

test('an owner change on another device refuses the stale choice', async ({ page }) => {
  await mount(page, 'work-fields');
  const owner = page.locator('.page-mobile-title:visible .page-meta-owner');
  await owner.click();
  const panel = page.getByRole('dialog', { name: 'Change owner' });
  await panel.getByRole('button', { name: 'gui-agy', exact: true }).click();
  await page.evaluate(() => window.__workPage!.changeWorkOwner!());
  await expect(owner).toHaveText('Owner Unassigned');
  await panel.getByRole('button', { name: 'Done', exact: true }).click();
  await expect(panel.getByRole('alert')).toHaveText('Page metadata changed.');
  expect(await page.evaluate(() => window.__workPage!.calls)).toEqual([]);
});

/** The bar's status chip opens the page's details: a popover, or a sheet up to 900px (#6652). */
async function openDetails(page: Page) {
  await page
    .locator('.tmt-ui-topbar:visible .page-bar-status, .page-mobile-title:visible .page-meta-state')
    .click();
  const details = page.locator('.page-status-details:visible');
  await expect(details).toBeVisible();
  return details;
}
const field = (details: import('@playwright/test').Locator, name: string) =>
  details
    .locator('.page-status-fields dt')
    .filter({ hasText: new RegExp(`^${name}$`) })
    .locator('xpath=following-sibling::dd[1]');

for (const width of [1440, 1100, 800, 390])
  test(`work fields remain readable at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await mount(page, 'work-fields');
    // The number shows in the page's title and again in the top bar (#6611).
    await expect(page.locator('.page-mobile-title h1 .colab-work-number')).toHaveText('COLAB-128');
    await expect(page.locator('.tmt-ui-topbar:visible .colab-work-number')).toHaveText('COLAB-128');
    // The metadata state opens details without adding a separate work section.
    await expect(page.getByRole('region', { name: 'Work on this page' })).toHaveCount(0);
    await expect(page.locator('.page-section-totals')).toHaveCount(0);
    const status = page.locator('.page-mobile-title:visible .page-meta-state');
    await expect(status).toHaveAccessibleName('Blocked, show status details');
    await expect(status).toHaveText('Blocked');
    if (width === 1440) {
      // Not computed yet: the bar uses the page's own word for it, never the list's.
      await page.evaluate(async () => {
        const path = '/test/work-page-browser.tsx';
        (await import(path)).mountWorkPage(true, 'work-fields', false, 'unknown');
      });
      await expect(status).toHaveText('Status unknown');
      // An activity never observed has no observed age beside it (#6675).
      await expect(field(await openDetails(page), 'Owner activity')).toHaveText('Unknown');
      await page.keyboard.press('Escape');
      await page.evaluate(async () => {
        const path = '/test/work-page-browser.tsx';
        (await import(path)).mountWorkPage(true, 'work-fields', false, 'waiting-ci');
      });
      await expect(status).toHaveAccessibleName('Waiting to merge, show status details');
      await expect(status).toHaveAttribute('data-state', 'waiting-ci');
      await expect((await openDetails(page)).locator('.page-status-headline')).toContainText(
        'PR #42 is open and its checks passed.',
      );
      await page.keyboard.press('Escape');
      // A waiting question alone makes the serve's state Needs you; the page's own status names the
      // rest of its work, since the outline marks the question (#6997).
      await page.evaluate(async () => {
        const path = '/test/work-page-browser.tsx';
        (await import(path)).mountWorkPage(true, 'work-fields', false, 'needs-you');
      });
      await expect(status).toHaveAttribute('data-state', 'working');
      await expect(status).not.toHaveText(/Needs you/);
      await expect((await openDetails(page)).locator('.page-status-headline')).not.toContainText(
        'needs your attention',
      );
      await page.keyboard.press('Escape');
      await mount(page, 'work-fields');
    }
    // The real count follows the heading on one line, outside the editor.
    const sections = page.locator('.structured-section-heading');
    const counts = sections.locator('.structured-section-count');
    await expect(counts).toHaveText(['2/3', '0/1 · Needs you']);
    await expect(counts.first()).toHaveCSS('font-size', '12px');
    await expect(counts.last()).not.toHaveAttribute('data-tone');
    await expect(sections.locator('.tmt-ui-progress-bar, .tmt-ui-segments')).toHaveCount(0);
    const { baselineOffset, gap } = await sections.first().evaluate((node) => {
      function measureText(element: Element) {
        const walker = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
        const text = walker.nextNode() as Text;
        const range = document.createRange();
        range.selectNodeContents(text);
        const textRight = range.getClientRects()[0]!.right;
        // A zero-height inline block's bottom sits on the surrounding text baseline.
        const probe = document.createElement('span');
        probe.style.cssText = 'display:inline-block;width:0;height:0;vertical-align:baseline';
        text.before(probe);
        try {
          return { baseline: probe.getBoundingClientRect().bottom, textRight };
        } finally {
          probe.remove();
        }
      }
      const heading = measureText(node.querySelector('h2, h3')!);
      const count = node.querySelector('.structured-section-count')!;
      const gap = count.getBoundingClientRect().left - heading.textRight;
      return {
        baselineOffset: Math.abs(measureText(count).baseline - heading.baseline),
        gap,
      };
    });
    expect(baselineOffset).toBeLessThanOrEqual(1);
    expect(Math.abs(gap - 8)).toBeLessThanOrEqual(1);
    const title = page.locator('.page-mobile-title:visible h1');
    expect((await title.boundingBox())!.width).toBeGreaterThan(40);
    const details = await openDetails(page);
    await expect(details.locator('.page-status-headline')).toHaveText(
      /^Blocked\s*Waiting for Core$/,
    );
    await expect(field(details, 'Owner')).toHaveText(/gui-3$/);
    await expect(field(details, 'Priority')).toHaveText('↑ High');
    await expect(field(details, 'Next')).toHaveText('Review the mockup');
    await expect(field(details, 'Sections')).toHaveText('0/2 sections done');
    await expect(field(details, 'Last activity')).toHaveText('2 minutes ago');
    await expect(details.locator('.page-status-pulls .work-pull-details')).toHaveText([
      /^PR #42 · Released in v1\.2\.3 · CI passed · Observed/,
    ]);
    await expect(details.getByRole('link', { name: 'PR #42' })).toHaveAttribute(
      'href',
      'https://github.com/example/project/pull/42',
    );
    // The observed age wraps whole: "Observed 2 hours ago" stays on one line.
    const age = details.locator('.work-pull-age');
    await expect(age).toHaveText(/^Observed .+ ago$/);
    expect(await age.evaluate((node) => node.getClientRects().length)).toBe(1);
    // Nothing in the details is cut at any width.
    const box = await details.boundingBox();
    expect(box!.x).toBeGreaterThanOrEqual(0);
    expect(box!.x + box!.width).toBeLessThanOrEqual(width);
    await details.getByRole('button', { name: '4 sub-pages' }).click();
    const child = page.locator('.work-row-line').filter({ hasText: 'Remote pages v2' });
    await expect(child).toContainText('COLAB-129');
    await expect(child).toContainText('gui-3');
    await expect(child).toContainText('Next · Review the mockup');
    await expect(child).toContainText('Blocked · Waiting for Core');
  });

test('#7677 a work number short link opens its page; an unknown number reads as an unknown ID', async ({
  page,
}) => {
  await mount(page, 'work-fields');
  const heading = page.getByRole('heading', { name: 'Release plan', level: 1 });
  await expect(heading).toBeVisible();
  await page.evaluate(() => (location.hash = '#/short/colab-128'));
  await expect(page).toHaveURL(/#\/pages\/notes$/);
  await expect(heading).toBeVisible();
  for (const unknown of ['COLAB-999', 'ABCDEF12'])
    await test.step(unknown, async () => {
      await page.evaluate((selector) => (location.hash = `#/short/${selector}`), unknown);
      await expect(
        page.getByRole('banner').getByRole('heading', { name: 'Page unavailable', level: 1 }),
      ).toBeVisible();
      await expect(heading).toHaveCount(0);
    });
});

test('the parent chip menu goes up or across', async ({ page }) => {
  await mount(page);
  const details = await openDetails(page);
  const parent = details.locator('.page-hierarchy-parent');
  await expect(parent.locator('.page-hierarchy-icon')).toBeVisible();
  const trigger = page.getByRole('button', { name: 'Parent · Remote launch' });
  await expect(trigger).not.toContainText('sub-pages');
  await expect(parent).toContainText('Parent ·');
  await trigger.click();
  const menu = page.locator('.page-hierarchy-menu');
  await expect(menu.getByRole('menuitem').first()).toHaveText('Back to Remote launch');
  await expect(menu.getByText('Remote launch · 2 sub-pages')).toBeVisible();
  await expect(menu.getByRole('menuitem', { name: /Release plan \(this page\)/ })).toHaveAttribute(
    'aria-current',
    'page',
  );
  await expect(menu.getByRole('menuitem', { name: /Remote copy deck/ })).toContainText('To do');
  await menu.getByRole('menuitem', { name: 'Back to Remote launch' }).click();
  await expect(page).toHaveURL(new RegExp(PAGE.launch));
});

test('Mock P1: "N sub-pages" in the status details lists the direct sub-pages with their states', async ({
  page,
}) => {
  await mount(page);
  const chip = (await openDetails(page)).getByRole('button', { name: '4 sub-pages' });
  await expect(chip).toBeVisible();
  await chip.click();
  const rows = page.locator('.work-row-line');
  await expect(rows).toHaveCount(4);
  await expect(rows.first()).toContainText('Remote pages v2');
  await expect(rows.first()).toContainText('In progress');
  await rows.first().getByRole('link', { name: 'Remote pages v2' }).click();
  await expect(page).toHaveURL(new RegExp(PAGE.remote));
});

test('parts that do not apply are absent', async ({ page }) => {
  await mount(page, 'empty');
  const details = await openDetails(page);
  await expect(details.locator('.work-toggle')).toHaveCount(0);
  // This page still has its parent.
  await expect(details.locator('.page-hierarchy-parent')).toHaveCount(1);
});

// A long title leaves the metadata state and its details available on phones.
for (const width of [390, 320])
  test(`a shared page with a long title keeps its metadata state at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await page.goto('/');
    await page.evaluate(async () => {
      const path = '/test/work-page-browser.tsx';
      (await import(path)).mountWorkPage(true, 'work-fields', true, undefined, 'long');
    });
    const bar = page.locator('.tmt-ui-topbar:visible');
    const status = page.locator('.page-mobile-title:visible .page-meta-state');
    await expect(status).toBeVisible();
    // The long title stays in the page at rest and ellipsizes in the bar after scrolling.
    await expect(bar.locator('.tmt-ui-topbar-title-current')).toBeHidden();
    await expect(page.locator('.page-mobile-title:visible h1')).toContainText(
      'Release plan for the hosted reader and pairing',
    );
    const state = (await status.boundingBox())!;
    expect(state.width).toBeGreaterThan(0);
    expect(state.x + state.width).toBeLessThanOrEqual(width);
    expect(await bar.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
    const sheet = await openDetails(page);
    await expect(sheet.locator('.page-status-projects')).toContainText('Colab');
    await sheet.locator('.page-status-projects').getByRole('button', { name: 'Edit' }).click();
    await expect(page.getByRole('menuitemcheckbox', { name: 'Core' })).toBeVisible();
    await page.keyboard.press('Escape');
    if (!(await page.locator('.page-status-details:visible').count())) await openDetails(page);
    await reviewScreenshot(page, `shared-long-title-sheet-${width}.png`);
    await page.keyboard.press('Escape');
    await page.evaluate(() => window.scrollTo(0, 600));
    const title = bar.locator('.tmt-ui-topbar-title-current');
    await expect(title).toContainText('Release plan for the hosted reader and pairing');
    await expect(title).toBeVisible();
    await expect(title).toHaveCSS('text-overflow', 'ellipsis');
    expect(await title.evaluate((node) => node.scrollWidth > node.clientWidth)).toBe(true);
    await page.keyboard.press('Escape');
    await moreAction(page).click();
    await expect(
      page.getByRole('menuitem', { name: /^(Pin to Home|Unpin from Home)$/ }),
    ).toBeVisible();
    await page.keyboard.press('Escape');
    await reviewScreenshot(page, `shared-long-title-bar-${width}.png`);
    await page.evaluate(() => window.scrollTo(0, document.documentElement.scrollHeight));
    const joined = bar.locator('.tmt-ui-topbar-title-current');
    await expect(joined).toBeVisible();
    expect((await joined.boundingBox())!.width).toBeGreaterThanOrEqual(16);
    expect(await joined.evaluate((node) => node.scrollWidth > node.clientWidth)).toBe(true);
    await expect(joined).toHaveCSS('text-overflow', 'ellipsis');
    const count = bar.locator('.page-state-chip .page-bar-status-count');
    await expect(count).toBeVisible();
    const titleBounds = (await joined.boundingBox())!;
    const countBounds = (await count.boundingBox())!;
    expect(countBounds.x).toBeGreaterThanOrEqual(titleBounds.x + titleBounds.width);
    expect(countBounds.x + countBounds.width).toBeLessThanOrEqual(width);
    expect(await bar.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
    await page.screenshot({
      path: capturePath(`7112-long-title-${width}.png`),
      animations: 'disabled',
    });
  });

test('phone keeps the state and sub-page count, with parent navigation in More', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mount(page);
  const title = page.locator('.page-mobile-title:visible h1');
  expect((await title.boundingBox())!.width).toBeGreaterThan(40);
  const sheet = await openDetails(page);
  await expect(sheet.locator('.page-hierarchy-parent')).toBeVisible();
  await expect(sheet.getByRole('button', { name: '4 sub-pages' })).toBeVisible();
  await page.keyboard.press('Escape');
  await moreAction(page).click();
  await expect(page.getByRole('menuitem', { name: 'Back to Remote launch' })).toBeVisible();
});

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`captures filled work fields at ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await mount(page, 'work-fields');
      const details = await openDetails(page);
      await expect(page.locator('.page-mobile-title:visible .page-meta-label')).toHaveText(
        '#Colab',
      );
      if (width === 390)
        await expect(details.locator('.page-status-projects')).toContainText('Colab');
      await reviewScreenshot(page, `work-fields-${width}-${theme}.png`);
    });

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`captures P1/P2 at ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await mount(page);
      await reviewScreenshot(page, `top-bar-p1-${width}-${theme}.png`);
      if (width === 390) await moreAction(page).click();
      else await (await openDetails(page)).locator('.page-hierarchy-parent').click();
      await reviewScreenshot(page, `top-bar-parent-menu-${width}-${theme}.png`);
      await page.keyboard.press('Escape');
      if (width === 390 || !(await page.locator('.page-status-details:visible').count()))
        await openDetails(page);
      await page.locator('.page-status-details:visible .work-toggle').click();
      await reviewScreenshot(page, `top-bar-subpages-menu-${width}-${theme}.png`);
    });

// Filled states: long titles, a parent two levels below the top, and an archived sub-page, which
// neither the sub-pages menu nor the work panel lists (#5506, #5867).
for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`captures filled states at ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      const bar = await mount(page, 'filled');
      // The long titles end in an ellipsis and stay on one line; the bar keeps its height.
      const title = page.locator('.page-mobile-title:visible h1');
      expect(await title.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
      expect((await bar.boundingBox())!.height).toBeLessThan(80);
      await reviewScreenshot(page, `top-bar-filled-${width}-${theme}.png`);
      if (width === 390) await moreAction(page).click();
      else await (await openDetails(page)).locator('.page-hierarchy-parent').click();
      await reviewScreenshot(page, `top-bar-filled-parent-menu-${width}-${theme}.png`);
      await page.keyboard.press('Escape');
      if (!(await page.locator('.page-status-details:visible').count())) await openDetails(page);
      const subpages = page.locator('.page-status-details:visible .work-toggle');
      await expect(subpages).toHaveAccessibleName('3 sub-pages');
      await subpages.click();
      const menu = page.locator('.work-body');
      await expect(menu.locator('.work-row-line')).toHaveCount(3);
      await expect(menu).not.toContainText('Release notes draft');
      await reviewScreenshot(page, `top-bar-filled-subpages-menu-${width}-${theme}.png`);
    });

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`the page work number copies and the pill keeps to its module at ${width} ${theme}`, async ({
      page,
      context,
    }) => {
      await context.grantPermissions(['clipboard-read', 'clipboard-write']);
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      const bar = await mount(page, 'work-fields', true, true);
      const title = page.locator('.page-mobile-title:visible h1');
      const topNumber = bar.getByRole('button', { name: 'COLAB-128', exact: true });
      const pageNumber = title.getByRole('button', { name: 'COLAB-128', exact: true });
      const feedback = page.locator('.colab-work-number-feedback');
      // The structured stage gives the title its desktop inset before any Copy action.
      await expect(page.locator('#work-page-fixture .structured-page-stage')).toBeVisible();
      await page.evaluate(() => document.fonts.ready);
      // The page heading owns the visible copy control on both wide and compact screens.
      await expect(topNumber).toHaveCount(0);
      await expect(pageNumber).toBeVisible();
      await expect(pageNumber).toHaveAccessibleDescription('Copy work number');
      await page.evaluate(() => navigator.clipboard.writeText('before menu'));
      await page.evaluate(() => window.scrollTo(0, 600));
      // The tab names the page on a wide bar (#8814); beside a phone's tabs button only the title fits.
      const capsule = bar.locator('.tmt-ui-shell-open');
      await expect(bar.locator('.page-state-chip')).toBeVisible();
      await expect(topNumber).toHaveCount(0);
      if (width === 390) await expect(bar.locator('.tmt-ui-topbar-title-current')).toBeVisible();
      await capsule.click();
      await expect(capsule).toHaveAttribute('aria-expanded', 'true');
      expect(await page.evaluate(() => navigator.clipboard.readText())).toBe('before menu');
      await page.keyboard.press('Escape');
      await expect(capsule).toHaveAttribute('aria-expanded', 'false');
      await page.evaluate(() => window.scrollTo(0, 0));
      await expectStateInHeading(bar.locator('.page-state-chip'), width);
      await expect(topNumber).toHaveCount(0);
      await expect(pageNumber).toBeVisible();

      const before = await title.boundingBox();
      await pageNumber.click();
      await expect(title.getByRole('status')).toHaveText('Copied');
      await expect(feedback).toHaveText('Copied');
      expect(await page.evaluate(() => navigator.clipboard.readText())).toBe('COLAB-128');
      expect(await title.boundingBox()).toEqual(before);
      await expect(feedback).toHaveCount(0, { timeout: 2000 });

      await page.evaluate(() => navigator.clipboard.writeText('reset'));
      await page.keyboard.press('Shift+Tab');
      for (let step = 0; step < 30; step++) {
        await page.keyboard.press('Tab');
        if (await pageNumber.evaluate((button) => button === document.activeElement)) break;
      }
      await expect(pageNumber).toBeFocused();
      // Focus brings a heading scrolled under the bar back into view; the copy then moves nothing.
      const focused = await title.boundingBox();
      if (process.env.COLAB_CAPTURE_DIR)
        await reviewScreenshot(page, `work-number-focus-${width}-${theme}.png`);
      await page.keyboard.press('Enter');
      await expect(title.getByRole('status')).toHaveText('Copied');
      await expect(feedback).toHaveText('Copied');
      expect(await page.evaluate(() => navigator.clipboard.readText())).toBe('COLAB-128');
      expect(await title.boundingBox()).toEqual(focused);
      if (process.env.COLAB_CAPTURE_DIR)
        await reviewScreenshot(page, `work-number-copied-${width}-${theme}.png`);
    });

// Ben's C1 and D3 (#6997): the ticket chip above the title, the page icon as a 64px tile beside both
// lines, the meta line, and a bar whose status carries the page's to-dos.
test('the title row carries the ticket chip, the page icon and the meta line', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, 'work-fields', true, true);
  const row = page
    .locator('.page-mobile-title .page-title-row')
    .filter({ hasText: 'Release plan' });
  const h1 = row.locator('h1');
  const chip = h1.locator('.page-title-number .colab-work-number');
  await expect(
    page.getByText('Review the release and confirm the remaining work.', { exact: true }),
  ).toBeVisible();
  // The heading still names the page by its number.
  await expect(h1).toHaveText(/^COLAB-128\s+Release plan$/);
  const titleLine = () =>
    h1.locator('.page-title-rename, .page-title-text').evaluate((node) => {
      const range = document.createRange();
      range.selectNodeContents(node);
      const lines = [...range.getClientRects()];
      return { top: lines[0]!.top, bottom: lines[0]!.bottom };
    });
  const chipBox = (await chip.boundingBox())!;
  await expect(h1.locator('.page-title-number')).toBeVisible();
  const line = await titleLine();
  expect(line.top).toBeGreaterThan(chipBox.y + chipBox.height);
  const titleBounds = await h1.boundingBox();
  await expect(chip).toHaveCSS('border-radius', '999px');
  const headingSize = await h1.evaluate((node) =>
    getComputedStyle(node).getPropertyValue('--tmt-ui-type-h1-size').trim(),
  );
  await expect(h1).toHaveCSS('font-size', headingSize);
  await expect(
    page
      .locator('.page-mobile-title')
      .filter({ hasText: 'Release plan' })
      .locator('.page-meta-line'),
  ).toHaveText(/Owner\s*gui-3\s*·\s*Updated /);
  const tile = row.getByRole('button', { name: 'Add page icon', exact: true });
  await tile.press('Enter');
  const picker = page.getByRole('dialog', { name: 'Page icon', exact: true });
  await expect(picker).toBeVisible();
  await picker
    .getByRole('grid', { name: 'Suggested' })
    .getByRole('button', { name: /^🚀(?: |$)/ })
    .click();
  await expect(picker).toBeHidden();
  const calls = () => page.evaluate(() => window.__workPage!.calls);
  expect((await calls()).filter((call) => call.action === 'page.icon')).toEqual([
    expect.objectContaining({ body: { icon: '🚀' } }),
  ]);
  // The tile is 64px beside both lines: its top at the chip's, its bottom at the title's first line.
  const changedTile = row.getByRole('button', { name: 'Change page icon', exact: true });
  await expect(changedTile).toHaveText('🚀');
  await expect(changedTile).toBeFocused();
  expect(await h1.boundingBox()).toEqual(titleBounds);
  const tileBox = (await changedTile.boundingBox())!;
  expect([tileBox.width, tileBox.height]).toEqual([64, 64]);
  const placed = (await chip.boundingBox())!;
  expect(Math.abs(tileBox.y - placed.y)).toBeLessThanOrEqual(1);
  expect(Math.abs(tileBox.y + tileBox.height - (await titleLine()).bottom)).toBeLessThanOrEqual(
    1.5,
  );
  // Search can only select catalogue entries.
  await changedTile.click();
  const search = picker.getByRole('searchbox', { name: 'Search emoji', exact: true });
  await expect(search).toBeFocused();
  await expect(picker.getByRole('textbox', { name: 'Any emoji' })).toHaveCount(0);
  await search.fill('xyz-invalid-emoji');
  await expect(picker.getByText('No emoji found.')).toBeVisible();
  await search.press('Enter');
  expect((await calls()).filter((call) => call.action === 'page.icon')).toHaveLength(1);
  await search.fill('火箭');
  const results = picker.getByRole('grid', { name: 'Emoji results' });
  await expect(results.getByRole('button').first()).toHaveAccessibleName('🚀 rocket');
  await search.fill('compass');
  const compass = picker.getByRole('button', { name: /^🧭 compass$/i });
  await expect(compass).toBeVisible();
  await search.press('ArrowDown');
  await expect(compass).toBeFocused();
  await compass.press('Enter');
  await expect(changedTile).toBeFocused();
  await expect(changedTile).toHaveText('🧭');
  expect((await calls()).filter((call) => call.action === 'page.icon').at(-1)).toMatchObject({
    body: { icon: '🧭' },
  });
  await changedTile.click();
  await picker.getByRole('button', { name: 'Recent', exact: true }).click();
  await expect(
    picker
      .getByRole('grid', { name: 'Recent', exact: true })
      .getByRole('button', { name: /^🚀 rocket$/i }),
  ).toBeVisible();
  await picker.getByRole('button', { name: 'Flags', exact: true }).click();
  const flags = picker.getByRole('grid', { name: 'Flags', exact: true });
  await expect(flags).toBeVisible();
  const flagRow = (row: number) => flags.locator(`[aria-rowindex="${row}"]`);
  const last = Number(await flags.getAttribute('aria-rowcount'));
  expect(last).toBeGreaterThan(20);
  await expect(flagRow(1)).toBeInViewport();
  await expect(flagRow(last)).toHaveCount(0);
  await search.press('ArrowDown');
  await expect(flagRow(1).getByRole('button').first()).toBeFocused();
  const scroller = picker.locator('.tmt-emoji-picker-scroll');
  const height = await scroller.evaluate((node) => {
    node.scrollTop = node.scrollHeight;
    return node.scrollHeight;
  });
  await expect(flagRow(last)).toBeInViewport();
  await expect(flagRow(2)).toHaveCount(0);
  await expect(flagRow(1).getByRole('button').first()).toBeFocused();
  expect(await picker.getByRole('row').count()).toBeLessThan(24);
  // The focused row is kept, but its neighbour must be mounted before focus can move.
  await page.keyboard.press('ArrowDown');
  await expect(flagRow(2).getByRole('button').first()).toBeFocused();
  await expect(flagRow(2)).toBeInViewport();
  await page.keyboard.press('End');
  await expect(flagRow(2).getByRole('button').nth(7)).toBeFocused();
  await page.keyboard.press('Home');
  await page.keyboard.press('ArrowUp');
  await expect(flagRow(1).getByRole('button').first()).toBeFocused();
  expect(await scroller.evaluate((node) => node.scrollHeight)).toBe(height);
  await search.fill('waving hand');
  await picker.getByRole('combobox', { name: /^Skin tone:/ }).click();
  await page.getByRole('option', { name: /Medium-dark/ }).click();
  await expect(picker.getByRole('button', { name: /^👋🏾 waving hand$/i })).toBeVisible();
  await search.press('Escape');
  await expect(changedTile).toBeFocused();
  await changedTile.click();
  await picker.getByRole('button', { name: 'Remove icon', exact: true }).click();
  await expect(tile).toHaveCSS('border-top-style', 'dashed');
  await expect(tile).toBeFocused();
  expect(await h1.boundingBox()).toEqual(titleBounds);
  expect((await calls()).filter((call) => call.action === 'page.icon').at(-1)).toMatchObject({
    body: { icon: null },
  });
  await tile.click();
  await expect(picker).toBeVisible();
  await picker
    .getByRole('grid', { name: 'Suggested' })
    .getByRole('button', { name: /^🧭(?: |$)/ })
    .click();
  await expect(changedTile).toHaveText('🧭');
  await expect(changedTile).toBeFocused();

  const bar = page.locator('.tmt-ui-topbar:visible');
  const status = page.locator('.page-mobile-title:visible .page-meta-state');
  await expect(page.locator('.page-mobile-title:visible .page-meta-count')).toHaveText('2/4');
  await expect(status).toHaveAccessibleName('Blocked, show status details');
  await expect(status).toHaveAccessibleDescription('2 of 4 to-dos done');
  await expect(bar.locator('.page-bar-status, .page-bar-edge, .page-bar-labels')).toHaveCount(0);
  const current = bar.locator('.tmt-ui-topbar-title-current');
  // The pill names the module, and the bar has no project crumb (Ben, 12-02): the meta row's label
  // chip names the project. The page's tab carries its icon and title (#8814).
  const crumb = bar.locator('.colab-crumb-group, .colab-path-project');
  await expect(bar.getByRole('link', { name: 'Work', exact: true })).toHaveCount(0);
  await expect(crumb).toHaveCount(0);
  await expect(current).toBeHidden();
  // The state's place is as wide before its chip comes as after, so the chip moves nothing.
  const place = () => bar.locator('.tmt-ui-topbar-status').boundingBox();
  const kept = await place();
  await page.evaluate(() => window.scrollTo(0, 600));
  const own = bar.getByRole('tab', { name: /Release plan/ });
  await expect(own.locator('.tmt-ui-document-tab-icon')).toHaveText('🧭');
  await expect(bar.locator('.page-state-chip')).toContainText('Blocked');
  await expect(crumb).toHaveCount(0);
  expect(await place()).toEqual(kept);
  await expect(bar.locator('.page-icon-bar:visible')).toHaveCount(0);
  await page.evaluate(() => window.scrollTo(0, 0));
  await expect(bar.locator('.page-state-chip')).toHaveCount(0);
  await expect(own.locator('.tmt-ui-document-tab-icon')).toHaveText('🧭');
  await expect(crumb).toHaveCount(0);
});

for (const width of [1440, 390])
  for (const colorScheme of ['light', 'dark'] as const)
    test(`the page icon placeholder is visible at rest at ${width}px ${colorScheme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme });
      await mount(page, 'work-fields');
      const row = page.locator('.page-title-row').filter({
        has: page.getByRole('button', { name: /^(Add|Change) page icon$/ }),
      });
      const tile = row.getByRole('button', { name: 'Add page icon' });
      await expect(tile).toBeVisible();
      await expect(tile).toHaveCSS('opacity', '1');
      await expect(tile).toHaveCSS('border-top-style', 'dashed');
      const edge = await tile.evaluate((node) => {
        const probe = document.createElement('span');
        probe.style.color = 'var(--tmt-ui-color-edge)';
        node.append(probe);
        const color = getComputedStyle(probe).color;
        probe.remove();
        return color;
      });
      await expect(tile).toHaveCSS('border-top-color', edge);
      const size = width === 390 ? '48px' : '64px';
      await expect(tile).toHaveCSS('width', size);
      await expect(tile).toHaveCSS('height', size);
      const title = row.locator('h1');
      const gap = () =>
        title.evaluate((node) => {
          const icon = node.parentElement!.querySelector('.page-icon-tile')!;
          return node.getBoundingClientRect().left - icon.getBoundingClientRect().right;
        });
      await expect.poll(gap).toBeCloseTo(16, 0);
      await expect(tile.locator('svg')).toBeVisible();
      await expect(
        page.getByText('Review the release and confirm the remaining work.', { exact: true }),
      ).toBeVisible();
      await reviewScreenshot(page, `7065-page-icon-${width}-${colorScheme}.png`);
      const rail = page.locator('#work-page-fixture .tmt-side-rail');
      if (width === 390) await expect(rail).toBeVisible();
      await tile.click();
      const picker = page.getByRole('dialog', { name: 'Page icon', exact: true });
      const search = picker.getByRole('searchbox', { name: 'Search emoji' });
      await expect(search).toBeFocused();
      await expect(picker.getByRole('button', { name: 'Recent', exact: true })).toHaveCount(0);
      await expect(picker.getByRole('region', { name: 'Recent', exact: true })).toHaveCount(0);
      const flagsGrid = picker.getByRole('grid', { name: 'Flags', exact: true });
      await expect(flagsGrid).toBeAttached();
      await expect(flagsGrid.getByRole('row')).toHaveCount(0);
      expect(await picker.getByRole('row').count()).toBeLessThan(24);
      await expect(
        picker
          .getByRole('grid', { name: 'Suggested' })
          .getByRole('button', { name: /^🚀 rocket$/i }),
      ).toBeVisible();
      if (width === 390) {
        await expect(picker).toHaveAttribute('data-side', 'bottom');
        await expect(rail).toBeHidden();
        await expect(picker.getByText('Default', { exact: true })).toBeHidden();
      }
      await page.screenshot({
        path: await capturePath(`7106-emoji-picker-${width}-${colorScheme}.png`),
        animations: 'disabled',
      });
      const capture = (state: string) =>
        page.screenshot({
          path: capturePath(`7106-emoji-picker-${state}-${width}-${colorScheme}.png`),
          animations: 'disabled',
        });
      await search.fill('火箭');
      const results = picker.getByRole('grid', { name: 'Emoji results' });
      await expect(results.getByRole('button').first()).toHaveAccessibleName('🚀 rocket');
      await expect(picker.getByRole('button', { name: 'Clear search' })).toBeVisible();
      await capture('search');
      await picker.getByRole('button', { name: 'Flags', exact: true }).click();
      const flags = picker.getByRole('button', { name: 'Flags', exact: true });
      await expect(flags).toHaveAttribute('aria-current', 'true');
      const ink = await flags.evaluate((button) => {
        const probe = document.createElement('span');
        probe.style.backgroundColor = 'var(--tmt-ui-color-accent-fill)';
        probe.style.color = 'var(--tmt-ui-color-on-accent)';
        button.append(probe);
        const { backgroundColor, color } = getComputedStyle(probe);
        probe.remove();
        return { backgroundColor, color };
      });
      await expect(flags).toHaveCSS('background-color', ink.backgroundColor);
      await expect(flags).toHaveCSS('color', ink.color);
      await expect(
        picker
          .getByRole('region', { name: 'Flags', exact: true })
          .locator('.tmt-emoji-picker-heading'),
      ).toBeInViewport();
      await expect(flagsGrid.getByRole('row').first()).toBeInViewport();
      await expect(flagsGrid.getByRole('row').nth(5)).toBeInViewport();
      await capture('category');
      await picker.getByRole('button', { name: 'Suggested', exact: true }).click();
      await picker
        .getByRole('grid', { name: 'Suggested' })
        .getByRole('button', { name: /^🚀 rocket$/i })
        .click();
      const changedTile = row.getByRole('button', { name: 'Change page icon', exact: true });
      await expect(changedTile).toBeFocused();
      await changedTile.click();
      await picker.getByRole('button', { name: 'Recent', exact: true }).click();
      await expect(
        picker.getByRole('grid', { name: 'Recent' }).getByRole('button', { name: /^🚀 rocket$/i }),
      ).toBeVisible();
      await capture('recents');
      await picker.getByRole('combobox', { name: /^Skin tone:/ }).click();
      await expect(page.getByRole('option', { name: /Medium-dark/ })).toBeVisible();
      await capture('skin-tone');
      await page.getByRole('option', { name: /Medium-dark/ }).click();
      await search.press('Escape');
      await expect(changedTile).toBeFocused();
      if (width === 390) {
        await expect(changedTile).toHaveText('🚀');
        await expect(changedTile).toHaveCSS('width', size);
        await expect(changedTile).toHaveCSS('height', size);
        await expect(changedTile).toHaveCSS('font-size', '28px');
        await expect.poll(gap).toBeCloseTo(16, 0);
        await reviewScreenshot(page, `7065-page-icon-filled-${width}-${colorScheme}.png`);
      }
    });

for (const width of [1440, 390])
  test(`More keeps keyboard focus in both directions at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 });
    await mount(page, 'work-fields', true, true);
    const more = moreAction(page);
    await more.focus();
    for (const depth of [600, 0]) {
      await page.evaluate((y) => window.scrollTo(0, y), depth);
      await expect(
        page
          .locator(depth ? '.page-more-sticky' : '.page-title-row')
          .getByRole('button', { name: 'More', exact: true }),
      ).toBeFocused();
      expect(await page.evaluate(() => scrollY)).toBe(depth);
      await page.keyboard.press('Enter');
      await expect(page.getByRole('menuitem', { name: /^Comments/ })).toBeVisible();
      await page.keyboard.press('Escape');
      await expect(more).toBeFocused();
    }
  });

test('the scrolled page keeps its tab and shows its state at each width and color scheme', async ({
  page,
}) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    for (const colorScheme of ['light', 'dark'] as const)
      await test.step(`${width}px ${colorScheme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme });
        const bar = await mount(page, 'work-fields', true, true);
        const h1 = page.locator('.page-mobile-title:visible h1');
        const pill = bar.locator('.tmt-ui-shell-open');
        // The page's name, in its tab or beside a phone's button, and its state (#8814).
        const chip = bar.locator('.page-state-chip');
        const label =
          width === 390
            ? bar.locator('.tmt-ui-topbar-title-current')
            : bar.locator('[data-document-tab] .tmt-ui-document-tab-title');
        const crumb = bar.locator('.colab-crumb-group, .colab-path-project');
        await page.locator('.page-mobile-title .page-icon-tile').click();
        await page
          .getByRole('dialog', { name: 'Page icon', exact: true })
          .getByRole('grid', { name: 'Suggested', exact: true })
          .getByRole('button', { name: '🚀 rocket', exact: true })
          .click();
        await expect(page.locator('.page-mobile-title .page-icon-tile')).toHaveText('🚀');
        const frame = (state: string) =>
          page.screenshot({
            path: capturePath(`7112-${state}-${width}-${colorScheme}.png`),
            animations: 'disabled',
          });

        await expectStateInHeading(chip, width);
        await expect(crumb).toHaveCount(0);
        await expect(bar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
        await frame('top');

        const shell = page.locator('.tmt-ui-shell').filter({ has: bar });
        const shellBar = shell.locator('.tmt-ui-shell-bar').filter({ has: bar });
        const phoneRow = shell.locator('.structured-layout > .page-outline');
        const paper = await shell.evaluate((node) => getComputedStyle(node).backgroundColor);
        expect(paper).toMatch(/^rgb\(/u);
        // Scrolled, the bar reserves no background (Ben, 12-02): the page passes under the bare bar
        // area, and only the pill keeps its own fill. The phone's outline row stays opaque (#7134).
        const expectBareChrome = async () => {
          await expect(bar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
          await expect(shellBar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
          await expect(bar).toHaveCSS('box-shadow', 'none');
          expect(await shellBar.evaluate((node) => getComputedStyle(node, '::after').content)).toBe(
            'none',
          );
          await expect(pill).toHaveCSS('background-color', /^rgb\(/u);
          if (width !== 390) return;
          await expect(phoneRow).toBeVisible();
          await expect(phoneRow).toHaveCSS('background-color', paper);
          await expect(phoneRow).toHaveCSS('box-shadow', 'none');
          // Text can scroll behind the opaque outline row. Check whether any intersecting text shows.
          const exposed = await shell.evaluate((root) => {
            const surface = root.querySelector('.structured-layout > .page-outline')!;
            const bounds = surface.getBoundingClientRect();
            const range = document.createRange();
            const exposed = [];
            for (const content of root.querySelectorAll(
              '.page-mobile-title, .structured-page-stage',
            )) {
              const walker = document.createTreeWalker(content, NodeFilter.SHOW_TEXT);
              for (let text = walker.nextNode(); text; text = walker.nextNode()) {
                if (!text.textContent?.trim() || !text.parentElement) continue;
                range.selectNodeContents(text);
                for (const line of range.getClientRects()) {
                  const left = Math.max(0, line.left, bounds.left);
                  const right = Math.min(innerWidth, line.right, bounds.right);
                  const top = Math.max(0, line.top, bounds.top);
                  const bottom = Math.min(innerHeight, line.bottom, bounds.bottom);
                  if (left >= right || top >= bottom) continue;
                  const hit = document.elementFromPoint((left + right) / 2, (top + bottom) / 2);
                  if (hit && content.contains(hit)) exposed.push(text.textContent);
                }
              }
            }
            return exposed;
          });
          expect(exposed).toEqual([]);
        };
        await page.evaluate(() => window.scrollTo(0, 1));
        await expectBareChrome();
        await expectStateInHeading(chip, width);

        const mid = await h1.evaluate((node) => {
          const bar = node.closest('.tmt-ui-shell')?.querySelector('.tmt-ui-shell-bar');
          const titleBottom = window.scrollY + node.getBoundingClientRect().bottom;
          const barBottom = bar?.getBoundingClientRect().bottom ?? 0;
          return Math.max(1, Math.floor((titleBottom - barBottom) / 2));
        });
        await page.evaluate((y) => window.scrollTo(0, y), mid);
        await expectStateInHeading(chip, width);
        await expectBareChrome();
        await frame('mid');

        // The pill keeps to its module, and its focus, at every position.
        await pill.focus();
        await expect(pill).toBeFocused();
        await page.evaluate(() => window.scrollTo(0, 600));
        await expect(label).toContainText('Release plan');
        await expect(label).toBeVisible();
        if (width === 390) await expect(label).toContainText('COLAB-128');
        else await expect(bar.locator('.tmt-ui-document-tab-emoji')).toHaveText('🚀');
        await expect(pill.locator('.tmt-ui-shell-pill-identity')).toHaveCount(0);
        const state = chip.locator('.page-bar-status-label');
        const count = chip.locator('.page-bar-status-count');
        const meter = chip.locator('.tmt-ui-progress-bar');
        await expect(chip.locator('.tmt-ui-state-mark')).toHaveAttribute('data-tone', 'blocked');
        await expect(count).toHaveText('2/4');
        await expect(count).toBeVisible();
        await expect(state).toHaveText('Blocked');
        if (width === 390) {
          expect((await state.boundingBox())!.width).toBeLessThanOrEqual(1);
          await expect(meter).toBeHidden();
        } else {
          await expect(state).toBeVisible();
          await expect(meter).toBeVisible();
          expect(
            await meter.evaluate(
              (element) =>
                element.firstElementChild!.getBoundingClientRect().width /
                element.getBoundingClientRect().width,
            ),
          ).toBeCloseTo(0.5);
        }

        await expect(crumb).toHaveCount(0);
        await expectBareChrome();
        const fill = await pill.evaluate((node) => getComputedStyle(node).backgroundColor);
        expect(fill).not.toBe('rgba(0, 0, 0, 0)');
        const bounds = (await pill.boundingBox())!;
        const text = (await label.boundingBox())!;
        expect(text.width).toBeGreaterThan(0);
        expect(text.x).toBeGreaterThan(bounds.x + bounds.width);
        // On a phone the name has a surface as high as the pill, so the words themselves are measured.
        const words = await label.evaluate((node) => {
          const range = document.createRange();
          range.selectNodeContents(node);
          const box = range.getBoundingClientRect();
          return { top: box.top, bottom: box.bottom };
        });
        expect(words.top).toBeGreaterThan(bounds.y);
        expect(words.bottom).toBeLessThan(bounds.y + bounds.height);
        expect(text.y).toBeGreaterThanOrEqual(bounds.y);
        expect(text.y + text.height).toBeLessThanOrEqual(bounds.y + bounds.height);
        // The state stands at the bar's other end, clear of the name.
        const end = (await chip.boundingBox())!;
        expect(end.x).toBeGreaterThanOrEqual(text.x + text.width);
        expect(end.x + end.width).toBeLessThanOrEqual(width);
        await frame('scrolled');
        await expect(pill).toBeFocused();

        await pill.press('Enter');
        await expect(pill).toHaveAttribute('aria-expanded', 'true');
        await page.keyboard.press('Escape');
        await expect(pill).toHaveAttribute('aria-expanded', 'false');
        await page.evaluate(() => window.scrollTo(0, 0));
        await expectStateInHeading(chip, width);
        await expect(crumb).toHaveCount(0);
        await expect(bar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
        if (width === 1440 && colorScheme === 'light') {
          await page.evaluate(async () => {
            const path = '/test/work-page-browser.tsx';
            (await import(path)).mountWorkPage(true, 'work-fields', true, undefined, 'long');
          });
          await expect(h1).toBeVisible();
          await page.evaluate(() => window.scrollTo(0, 600));
          await expect(label).toBeVisible();
          expect(await label.evaluate((node) => node.scrollWidth > node.clientWidth)).toBe(true);
          await expect(label).toHaveCSS('text-overflow', 'ellipsis');
          await expect(state).toBeVisible();
          await expect(count).toHaveText('2/4');
          await expect(meter).toBeVisible();
          await frame('long-title');
        }
      });
});

test('a reader has no page icon picker entry point', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, 'work-fields', false, true);
  await expect(page.getByRole('button', { name: /^(Add|Change) page icon$/ })).toHaveCount(0);
  await page.getByText('Plan paragraph.', { exact: true }).last().scrollIntoViewIfNeeded();
  await expect(page.locator('[data-document-tab][title="Release plan"]')).toBeVisible();
  await expect(page.getByRole('button', { name: /^(Add|Change) page icon$/ })).toHaveCount(0);
});

test('a phone keeps the status under the title and projects in More', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const bar = await mount(page, 'work-fields');
  const meta = page.locator('.page-mobile-title:visible .page-meta-line');
  await expect(meta.locator('.page-meta-state')).toHaveText('Blocked');
  await expect(meta.locator('.page-meta-count')).toHaveText('2/4');
  await expect(meta.locator('.page-meta-label')).toHaveText('#Colab');
  await expect(page.locator('.page-bar-subrow, .page-bar-edge, .page-bar-labels')).toHaveCount(0);
  await expect(bar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  const shellBar = page.locator('.tmt-ui-shell-bar').filter({ has: bar });
  await expect(shellBar).toHaveCSS('background-color', 'rgba(0, 0, 0, 0)');
  expect(await shellBar.evaluate((node) => getComputedStyle(node, '::after').content)).toBe('none');
  await moreAction(page).click();
  await page.getByRole('menuitem', { name: 'Projects…' }).click();
  await expect(page.getByRole('menuitemcheckbox', { name: 'Colab' })).toHaveAttribute(
    'aria-checked',
    'true',
  );
});

test('a phone draws no gap after the status, and no status word moves another line (#9406)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mount(page, 'work-fields');
  const meta = page.locator('.page-mobile-title:visible .page-meta-line');
  await expect(meta.locator('.page-meta-count')).toHaveText('2/4');
  const words = [text.workBand.checkingStatus, ...Object.values(text.workBand.computedState)];
  for (const width of [390, 360, 500, 640])
    for (const owner of ['gui-3', 'a-planning-agent-with-a-very-long-name-of-its-own-2']) {
      await page.setViewportSize({ width, height: 844 });
      await meta.locator('.page-meta-owner strong').evaluate((node, name) => {
        node.textContent = name;
      }, owner);
      const places = [];
      for (const word of words)
        places.push(
          await meta.evaluate((line, word) => {
            line.querySelector('.page-meta-state-label')!.textContent = word;
            const box = (node: Element) => {
              const { x, y, width, height } = node.getBoundingClientRect();
              return { x, y, width, height };
            };
            const state = line.querySelector('.page-meta-state')!;
            const others = [...line.children].filter((item) => !item.contains(state));
            const owner = line.querySelector('.page-meta-owner')!;
            const count = line.querySelector('.page-meta-count')!;
            return {
              line: box(line),
              others: others.map(box),
              below: others.every((item) => box(item).y >= box(state).y + box(state).height),
              owner: box(owner),
              beside:
                box(count).y > box(owner).y && box(count).y < box(owner).y + box(owner).height,
            };
          }, word),
        );
      expect(places[0]!.below).toBe(true);
      expect(places[0]!.others.length).toBeGreaterThanOrEqual(3);
      for (const place of places) expect(place).toEqual(places[0]);
      // An owner of any length is one line, beside the count.
      expect(places[0]!.owner.height).toBe(width <= 500 ? 36 : 24);
      expect(places[0]!.beside).toBe(true);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBe(width);
    }
});

test('#7570 Related keeps its ordered full list and keyboard navigation at each width', async ({
  page,
}) => {
  test.setTimeout(3 * 30_000);
  stepped.add(page);
  for (const width of [1440, 901, 390])
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: 900 });
      await mount(page, 'tree', true, true);
      const bar = page.getByRole('region', { name: 'Related' });
      const count = width === 390 ? 2 : 4;
      const titles = [
        'Remote pages v2',
        'Invites tab',
        'Machines list',
        'Release notes draft',
        'Remote launch',
      ];
      await expect(bar.getByRole('heading')).toContainText('5 pages');
      await expect(bar.locator('.page-hierarchy-title')).toHaveText(titles.slice(0, count));
      const more = bar.getByRole('button', { name: 'All 5 related pages' });
      await expect(more).toHaveText('+' + (5 - count));
      const menu = page.locator('.related-menu');
      for (const theme of ['light', 'dark'] as const) {
        await page.emulateMedia({ colorScheme: theme });
        await page.evaluate((value) => (document.documentElement.dataset.theme = value), theme);
        await reviewScreenshot(page, `7570-bar-${width}-${theme}.png`);
        await more.focus();
        await page.keyboard.press('Enter');
        await expect(menu.locator('.page-hierarchy-title')).toHaveText(titles);
        await expect(menu.locator('.related-kind')).toHaveText([
          'Sub-page',
          'Sub-page',
          'Sub-page',
          'Sub-page',
          'Parent',
        ]);
        expect(
          await menu.evaluate(
            (node) =>
              node.getBoundingClientRect().right <= innerWidth &&
              node.getBoundingClientRect().left >= 0,
          ),
        ).toBe(true);
        await reviewScreenshot(page, `7570-list-${width}-${theme}.png`);
        await page.keyboard.press('Escape');
        await expect(more).toBeFocused();
      }
      const original = page.url();
      await page.evaluate(() => window.scrollTo(0, 48));
      await expect.poll(() => page.evaluate(() => scrollY)).toBe(48);
      await bar.getByRole('link').first().click();
      await expect(page).toHaveURL(new RegExp(PAGE.remote));
      await page.goBack();
      await expect(page).toHaveURL(original);
      await expect(bar.getByRole('heading')).toContainText('5 pages');
      await expect.poll(() => page.evaluate(() => scrollY)).toBe(48);
      await more.click();
      await menu.getByRole('menuitem').last().click();
      await expect(page).toHaveURL(new RegExp(PAGE.launch));
    });
});

test('#7570 Related truncates long titles, skips archived pages and leaves no empty bar', async ({
  page,
}) => {
  await mount(page, 'filled');
  const bar = page.locator('.related-pages');
  await expect(bar.getByRole('heading')).toContainText('4 pages');
  await expect(bar).not.toContainText('Release notes draft');
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    expect(await bar.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
    await reviewScreenshot(page, `7570-long-${width}.png`);
  }
  await mount(page, 'empty');
  await expect(bar.getByRole('link')).toHaveAccessibleName('Remote launch Parent');
  await page.evaluate((id) => window.__workPage!.setArchived!(id, true), PAGE.launch);
  await expect(bar).toHaveCount(0);
  await reviewScreenshot(page, '7570-empty.png');
});
