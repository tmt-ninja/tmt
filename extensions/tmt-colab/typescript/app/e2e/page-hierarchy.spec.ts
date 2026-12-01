import { expect, test, type Page } from '@playwright/test';
import { capturePath } from './captures.js';

/** The fixture's page IDs (`test/work-page-browser.tsx`): this page sits under Remote launch,
 * beside Remote copy deck, and has four sub-pages. */
const id = (n: number) => `20000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
const PAGE = { remote: id(1), launch: id(53), elsewhere: id(54) };

async function mount(
  page: Page,
  scenario: 'tree' | 'empty' | 'filled' | 'work-fields' = 'tree',
  owner = true,
  tall = false,
) {
  await page.goto('/');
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

/** The bar's status chip opens the page's details: a popover, or a sheet up to 900px (#6652). */
async function openDetails(page: Page) {
  await page.locator('.tmt-ui-topbar:visible .page-bar-status').click();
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
    // No row under the title any more (#6652): the bar's status chip holds what it showed.
    await expect(page.getByRole('region', { name: 'Work on this page' })).toHaveCount(0);
    await expect(page.locator('.page-section-totals')).toHaveCount(0);
    const barStatus = page.locator('.tmt-ui-topbar:visible .page-bar-status');
    await expect(barStatus).toHaveAccessibleName('Blocked, show status details');
    await expect(barStatus.locator('.page-bar-status-label')).toHaveText('Blocked');
    if (width === 1440) {
      // Not computed yet: the bar uses the page's own word for it, never the list's.
      await page.evaluate(async () => {
        const path = '/test/work-page-browser.tsx';
        (await import(path)).mountWorkPage(true, 'work-fields', false, 'unknown');
      });
      await expect(barStatus.locator('.page-bar-status-label')).toHaveText('Status unknown');
      // An activity never observed has no observed age beside it (#6675).
      await expect(field(await openDetails(page), 'Owner activity')).toHaveText('Unknown');
      await page.keyboard.press('Escape');
      await page.evaluate(async () => {
        const path = '/test/work-page-browser.tsx';
        (await import(path)).mountWorkPage(true, 'work-fields', false, 'waiting-ci');
      });
      await expect(barStatus).toHaveAccessibleName('Waiting to merge, show status details');
      await expect(barStatus).toHaveAttribute('data-state', 'waiting-ci');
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
      await expect(barStatus).toHaveAttribute('data-state', 'working');
      await expect(barStatus.locator('.page-bar-status-label')).not.toHaveText(/Needs you/);
      await expect((await openDetails(page)).locator('.page-status-headline')).not.toContainText(
        'needs your attention',
      );
      await page.keyboard.press('Escape');
      await mount(page, 'work-fields');
    }
    // Sections are progress (#6619), one line under each counted heading (#6953): one continuous bar
    // of its checked to-dos (#6997) and the count, the state word added when the count does not say
    // it. A section waiting on its question keeps its real share.
    const sections = page.locator('.structured-section-heading');
    await expect(sections.locator('.structured-section-count')).toHaveText([
      '2/3',
      '0/1 · Needs you',
    ]);
    const share = (at: number) =>
      sections
        .nth(at)
        .locator('.tmt-ui-progress-bar > span')
        .evaluate((node) => node.style.width);
    expect(await share(0)).toBe('66.7%');
    expect(await share(1)).toBe('0%');
    await expect(sections.locator('.tmt-ui-segments')).toHaveCount(0);
    await expect(sections.last().locator('.structured-section-count')).not.toHaveAttribute(
      'data-tone',
    );
    // The line sits under the heading, never beside it, so a heading that wraps keeps its width.
    const under = await sections.first().evaluate((node) => {
      const heading = node.querySelector('h2, h3')!.getBoundingClientRect();
      const line = node.querySelector('.structured-section-progress')!.getBoundingClientRect();
      return line.top >= heading.bottom - 1 && Math.abs(line.left - heading.left) <= 1;
    });
    expect(under).toBe(true);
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

// The status dot is the last thing to leave the bar (#6675): it is the only way into the details,
// so a shared page with a long title keeps it at phone widths, and the Shared mark leaves first.
for (const width of [390, 320])
  test(`a shared page with a long title keeps its status dot at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 });
    await page.goto('/');
    await page.evaluate(async () => {
      const path = '/test/work-page-browser.tsx';
      (await import(path)).mountWorkPage(true, 'work-fields', false, undefined, 'long');
    });
    const bar = page.locator('.tmt-ui-topbar:visible');
    const status = bar.locator('.page-bar-status');
    await expect(status).toBeVisible();
    await expect(bar.locator('.page-attention[data-attention="shared"]')).toBeHidden();
    // The title gives way: it ends in an ellipsis, and the dot stays inside the bar.
    const title = bar.locator('.tmt-ui-topbar-title-current');
    expect(await title.evaluate((node) => node.scrollWidth > node.clientWidth)).toBe(true);
    const dot = (await status.boundingBox())!;
    expect(dot.width).toBeGreaterThan(0);
    expect(dot.x + dot.width).toBeLessThanOrEqual(width);
    expect(await bar.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
    const sheet = await openDetails(page);
    await expect(sheet.locator('.page-status-projects')).toContainText('Colab');
    await sheet.locator('.page-status-projects').getByRole('button', { name: 'Edit' }).click();
    await expect(page.getByRole('menuitemcheckbox', { name: 'Core' })).toBeVisible();
    await page.keyboard.press('Escape');
    if (!(await page.locator('.page-status-details:visible').count())) await openDetails(page);
    await page.screenshot({ path: capturePath(`shared-long-title-sheet-${width}.png`) });
    await page.keyboard.press('Escape');
    await bar.getByRole('button', { name: 'More', exact: true }).click();
    await expect(page.getByRole('menuitem', { name: /^(Pin to top|Unpin)$/ })).toBeVisible();
    await page.keyboard.press('Escape');
    await page.screenshot({ path: capturePath(`shared-long-title-bar-${width}.png`) });
  });

test('phone keeps the state and sub-page count, with parent navigation in More', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 });
  const bar = await mount(page);
  const title = page.locator('.page-mobile-title:visible h1');
  expect((await title.boundingBox())!.width).toBeGreaterThan(40);
  const sheet = await openDetails(page);
  await expect(sheet.locator('.page-hierarchy-parent')).toBeVisible();
  await expect(sheet.getByRole('button', { name: '4 sub-pages' })).toBeVisible();
  await page.keyboard.press('Escape');
  await bar.getByRole('button', { name: 'More', exact: true }).click();
  await expect(page.getByRole('menuitem', { name: 'Back to Remote launch' })).toBeVisible();
});

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`captures filled work fields at ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await mount(page, 'work-fields');
      const details = await openDetails(page);
      // The projects: the bar's labels beside the chip, or a line in the phone sheet.
      if (width === 390)
        await expect(details.locator('.page-status-projects')).toContainText('Colab');
      else
        await expect(
          page.getByRole('button', { name: 'Projects: Colab. Edit projects' }),
        ).toBeVisible();
      await page.screenshot({ path: capturePath(`work-fields-${width}-${theme}.png`) });
    });

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`captures P1/P2 at ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      const bar = await mount(page);
      await page.screenshot({ path: capturePath(`top-bar-p1-${width}-${theme}.png`) });
      if (width === 390) await bar.getByRole('button', { name: 'More', exact: true }).click();
      else await (await openDetails(page)).locator('.page-hierarchy-parent').click();
      await page.screenshot({ path: capturePath(`top-bar-parent-menu-${width}-${theme}.png`) });
      await page.keyboard.press('Escape');
      if (width === 390 || !(await page.locator('.page-status-details:visible').count()))
        await openDetails(page);
      await page.locator('.page-status-details:visible .work-toggle').click();
      await page.screenshot({ path: capturePath(`top-bar-subpages-menu-${width}-${theme}.png`) });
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
      await page.screenshot({ path: capturePath(`top-bar-filled-${width}-${theme}.png`) });
      if (width === 390) await bar.getByRole('button', { name: 'More', exact: true }).click();
      else await (await openDetails(page)).locator('.page-hierarchy-parent').click();
      await page.screenshot({
        path: capturePath(`top-bar-filled-parent-menu-${width}-${theme}.png`),
      });
      await page.keyboard.press('Escape');
      if (!(await page.locator('.page-status-details:visible').count())) await openDetails(page);
      const subpages = page.locator('.page-status-details:visible .work-toggle');
      await expect(subpages).toHaveAccessibleName('3 sub-pages');
      await subpages.click();
      const menu = page.locator('.work-body');
      await expect(menu.locator('.work-row-line')).toHaveCount(3);
      await expect(menu).not.toContainText('Release notes draft');
      await page.screenshot({
        path: capturePath(`top-bar-filled-subpages-menu-${width}-${theme}.png`),
      });
    });

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`work number copies from the bar and page title at ${width} ${theme}`, async ({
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
      // A wide bar shows the number once the page's heading has scrolled under it (#6997, D3).
      if (width !== 390) {
        await expect(topNumber).toBeHidden();
        await page.evaluate(() => window.scrollTo(0, 600));
        await expect(topNumber).toBeVisible();
      }
      const before = await title.boundingBox();
      const pointerTarget = width === 390 ? pageNumber : topNumber;
      await pointerTarget.click();
      const pointerScope = width === 390 ? title : bar;
      await expect(pointerScope.getByRole('status').filter({ hasText: /^Copied$/ })).toHaveText(
        'Copied',
      );
      await expect(feedback).toHaveText('Copied');
      expect(await page.evaluate(() => navigator.clipboard.readText())).toBe('COLAB-128');
      expect(await title.boundingBox()).toEqual(before);
      await expect(feedback).toHaveCount(0, { timeout: 2000 });

      await page.evaluate(() => navigator.clipboard.writeText('reset'));
      if (width === 390) await page.keyboard.press('Shift+Tab');
      for (let step = 0; step < 30; step++) {
        await page.keyboard.press('Tab');
        if (await pageNumber.evaluate((button) => button === document.activeElement)) break;
      }
      await expect(pageNumber).toBeFocused();
      // Focus brings a heading scrolled under the bar back into view; the copy then moves nothing.
      const focused = await title.boundingBox();
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({
          path: await capturePath(`work-number-focus-${width}-${theme}.png`),
        });
      await page.keyboard.press('Enter');
      await expect(title.getByRole('status')).toHaveText('Copied');
      await expect(feedback).toHaveText('Copied');
      expect(await page.evaluate(() => navigator.clipboard.readText())).toBe('COLAB-128');
      expect(await title.boundingBox()).toEqual(focused);
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({
          path: await capturePath(`work-number-copied-${width}-${theme}.png`),
        });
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
  ).toHaveText(/Ben Hsieh\s*·\s*Updated /);
  const tile = row.getByRole('button', { name: 'Add page icon', exact: true });
  await tile.press('Enter');
  const picker = page.getByRole('dialog', { name: 'Page icon', exact: true });
  await expect(picker).toBeVisible();
  await picker.getByRole('button', { name: '🚀', exact: true }).click();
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
  // Text that is not one emoji is refused in the picker and never sent.
  await changedTile.click();
  await picker.getByRole('textbox', { name: 'Any emoji' }).fill('ok');
  await picker.getByRole('button', { name: 'Use', exact: true }).click();
  await expect(picker.getByRole('alert')).toHaveText('Use one emoji.');
  expect((await calls()).filter((call) => call.action === 'page.icon')).toHaveLength(1);
  await picker.getByRole('button', { name: 'Remove icon', exact: true }).click();
  await expect(tile).toHaveCSS('border-top-style', 'dashed');
  await expect(tile).toBeFocused();
  expect(await h1.boundingBox()).toEqual(titleBounds);
  expect((await calls()).filter((call) => call.action === 'page.icon').at(-1)).toMatchObject({
    body: { icon: null },
  });
  const markOpener = page.locator('.tmt-ui-topbar .page-icon-bar');
  await expect(markOpener).toHaveAccessibleName('Add page icon');
  await markOpener.click();
  await expect(picker).toBeVisible();
  await picker.getByRole('button', { name: '🧭', exact: true }).click();
  await expect(changedTile).toHaveText('🧭');
  await expect(markOpener).toBeFocused();
  await expect(markOpener).toHaveAccessibleName('Change page icon');

  // D3: the status chip carries the page's to-dos (two of four checked) and the bar's bottom edge
  // their share; at rest the bar leaves the title to the heading.
  const bar = page.locator('.tmt-ui-topbar:visible');
  const status = bar.locator('.page-bar-status');
  await expect(status.locator('.page-bar-status-count')).toHaveText('2/4');
  await expect(status.locator('.tmt-ui-progress-bar')).toHaveCount(1);
  await expect(status).toHaveAccessibleName('Blocked, show status details');
  await expect(status).toHaveAccessibleDescription('2 of 4 to-dos done');
  const edge = page.locator('.page-bar-edge');
  await expect(edge).toHaveCount(1);
  expect(await edge.evaluate((node) => node.style.getPropertyValue('--page-bar-edge'))).toBe('50%');
  const barBox = (await page
    .locator('.tmt-ui-shell-bar')
    .filter({ has: page.locator('.page-bar-edge') })
    .boundingBox())!;
  const edgeBox = (await edge.boundingBox())!;
  expect([edgeBox.x, edgeBox.width, edgeBox.height]).toEqual([barBox.x, barBox.width, 2]);
  const current = bar.locator('.tmt-ui-topbar-title-current');
  // The path leads at rest and when scrolled: Work, then the project with its mark in its tone.
  const path = bar.locator('.colab-path-project');
  const mark = path.locator('.colab-project-mark');
  await expect(bar.getByRole('link', { name: 'Work', exact: true })).toBeVisible();
  await expect(path).toHaveText('CColab');
  await expect(mark).toHaveAttribute('data-project-tone', /.+/);
  await expect(mark).toHaveAttribute('aria-hidden', 'true');
  // Tags read as tags.
  expect(
    await bar
      .locator('.page-bar-label > span')
      .first()
      .evaluate((node) => getComputedStyle(node, '::before').content),
  ).toMatch(/^"#"/);
  await expect(current).toBeHidden();
  await page.evaluate(() => window.scrollTo(0, 600));
  await expect(current).toBeVisible();
  await expect(path).toBeVisible();
  await expect(markOpener).toHaveText('🧭');
  await markOpener.press('Space');
  await expect(picker).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(picker).toBeHidden();
  await expect(markOpener).toBeFocused();
  await page.evaluate(() => window.scrollTo(0, 0));
  await expect(current).toBeHidden();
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
      await page.screenshot({
        path: await capturePath(`7065-page-icon-${width}-${colorScheme}.png`),
      });
      if (width === 390) {
        await tile.click();
        await page
          .getByRole('dialog', { name: 'Page icon', exact: true })
          .getByRole('button', { name: '🚀', exact: true })
          .click();
        const changedTile = row.getByRole('button', { name: 'Change page icon', exact: true });
        await expect(changedTile).toHaveText('🚀');
        await expect(changedTile).toHaveCSS('width', size);
        await expect(changedTile).toHaveCSS('height', size);
        await expect(changedTile).toHaveCSS('font-size', '28px');
        await expect.poll(gap).toBeCloseTo(16, 0);
        await page.screenshot({
          path: await capturePath(`7065-page-icon-filled-${width}-${colorScheme}.png`),
        });
      }
    });

test('a reader has no page icon picker entry point', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, 'work-fields', false, true);
  await expect(page.getByRole('button', { name: /^(Add|Change) page icon$/ })).toHaveCount(0);
  await page.getByText('Plan paragraph.', { exact: true }).last().scrollIntoViewIfNeeded();
  await expect(page.locator('.tmt-ui-topbar-title-current[title="Release plan"]')).toBeVisible();
  await expect(page.getByRole('button', { name: /^(Add|Change) page icon$/ })).toHaveCount(0);
});

test('a phone keeps the status and the labels on a second bar row', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mount(page, 'work-fields');
  const subrow = page.locator('.page-bar-subrow');
  await expect(subrow).toBeVisible();
  await expect(subrow.locator('.page-bar-status-label')).toBeVisible();
  await expect(subrow.locator('.page-bar-status-count')).toHaveText('2/4');
  await expect(subrow.locator('.page-bar-labels')).toBeVisible();
  // The row hangs under the bar, and the page's title starts below it.
  const shellBar = (await page.locator('.tmt-ui-shell-bar').filter({ has: subrow }).boundingBox())!;
  const rowBox = (await subrow.boundingBox())!;
  expect(Math.abs(rowBox.y - (shellBar.y + shellBar.height))).toBeLessThanOrEqual(1);
  const title = (await page
    .locator('.page-mobile-title')
    .filter({ hasText: 'Release plan' })
    .boundingBox())!;
  expect(title.y).toBeGreaterThanOrEqual(rowBox.y + rowBox.height - 1);
  // The edge meter runs under the second row.
  const edge = (await page.locator('.page-bar-edge').boundingBox())!;
  expect(Math.abs(edge.y - (rowBox.y + rowBox.height - 1))).toBeLessThanOrEqual(1.5);
});
