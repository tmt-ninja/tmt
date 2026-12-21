import { expect, test, type Locator, type Page } from '@playwright/test';
import { fixturePage } from './ask-fixture.js';
import { capturePath, reviewScreenshot } from './captures.js';

declare global {
  interface Window {
    __workPage?: import('../test/work-page-browser.js').WorkPageHook;
  }
}
/** The fixture's page IDs (`test/work-page-browser.tsx`). */
const id = (n: number) => `20000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
const PAGE = {
  remote: id(1),
  invites: id(2),
  machines: id(3),
  pairing: id(12),
  dataPlan: id(51),
  made: id(99),
};

/** Pages of tests whose cases run as steps, each case with one mount. */
const stepped = new WeakSet<Page>();
async function mount(
  page: Page,
  owner = true,
  scenario: 'tree' | 'empty' | 'many' = 'tree',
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
  } else await page.goto(fixturePage);
  await page.evaluate(
    async ([owner, scenario, tall]) => {
      const path = '/test/work-page-browser.tsx';
      (await import(path)).mountWorkPage(owner, scenario, tall);
    },
    [owner, scenario, tall] as const,
  );
  await expect(page.locator('.page-header-actions:visible')).toBeVisible();
  return owner
    ? openBand(page)
    : page.locator('.page-bar-subpages:visible').getByRole('region', { name: 'Work on this page' });
}
/** The owner's work band is in the status details its chip opens (#6652): a popover, or a sheet up
 * to 900px. The chip is on the title's meta line, for HTML pages as for pages of blocks (#7305). */
async function openBand(page: Page) {
  await page.locator('.page-mobile-title:visible .page-meta-state').click();
  return openBandShown(page);
}
async function openBandShown(page: Page) {
  const band = page
    .locator('.page-status-details:visible')
    .getByRole('region', { name: 'Work on this page' });
  await expect(band).toBeVisible();
  return band;
}
const head = (band: Locator) => band.locator('.work-head');
const toggle = (band: Locator) => band.locator('.work-toggle');
const row = (band: Locator, title: string) =>
  band
    .locator('.work-row-line')
    .filter({ has: band.page().getByRole('link', { name: title, exact: true }) });
const calls = (page: Page) => page.evaluate(() => window.__workPage!.calls);
async function expand(band: Locator) {
  await expect(toggle(band)).toHaveAttribute('aria-expanded', 'false');
  await toggle(band).click();
  await expect(toggle(band)).toHaveAttribute('aria-expanded', 'true');
}
/** Add replaces the status details it opens from (#6652): open them again, expanded. */
async function reopen(page: Page) {
  const band = await openBand(page);
  await expand(band);
  return band;
}
async function openAdd(page: Page, band: Locator) {
  await band.locator('.work-add-row').getByRole('button', { name: 'Add', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Add a sub-page to “Release plan”' });
  await expect(dialog).toBeVisible();
  return dialog;
}

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`a refused move leaves the page at top level and retry attaches it ${width} ${theme}`, async ({
      page,
    }) => {
      const errors: string[] = [];
      page.on('console', (message) => {
        if (message.type() === 'error') errors.push(message.text());
      });
      await page.route('**/sdk/mount', (route) => route.fulfill({ status: 204 }));
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await page.goto('/');
      const fixture = '/test/page-move-browser.tsx';
      await page.evaluate(async (path) => (await import(path)).mountMove(), fixture);
      await page.getByRole('button', { name: 'More', exact: true }).click();
      await page.getByRole('menuitem', { name: 'Put under a page…' }).click();
      const dialog = page.getByRole('dialog', { name: 'Put “Release plan” under a page' });
      await expect(dialog.getByText('Now under: Product / Planning')).toBeVisible();
      const matches = dialog.getByRole('option', { name: /Design/ });
      await expect(matches).toHaveCount(2);
      await expect(matches.filter({ hasText: 'Product / Planning' })).toBeVisible();
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(`6058-duplicate-${width}-${theme}.png`) });
      await dialog.getByRole('option', { name: 'Design Product', exact: true }).click();
      await expect(dialog).toHaveCount(0);
      const notice = page.getByRole('alert');
      await expect(notice).toContainText('This page is now at the top level');
      const bounds = await notice.boundingBox();
      expect(bounds!.x).toBeGreaterThanOrEqual(0);
      expect(bounds!.x + bounds!.width).toBeLessThanOrEqual(width);
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(`6058-retry-${width}-${theme}.png`) });
      const state = () => page.evaluate(async (path) => (await import(path)).moveState(), fixture);
      expect((await state()).parent).toBeUndefined();
      await notice.getByRole('button', { name: 'Retry' }).click();
      await expect(notice).toHaveCount(0);
      expect(await state()).toEqual({
        parent: '20000000-0000-4000-8000-000000000103',
        archived: false,
        writes: [
          '20000000-0000-4000-8000-000000000102:subpage.detach',
          '20000000-0000-4000-8000-000000000103:subpage.attach',
          '20000000-0000-4000-8000-000000000103:subpage.attach',
        ],
      });
      expect(errors).toEqual([]);
    });

test('archiving the open page remains in effect across a live update and can be restored', async ({
  page,
}) => {
  await page.goto('/');
  const fixture = '/test/page-move-browser.tsx';
  await page.evaluate(async (path) => (await import(path)).mountMove(), fixture);
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await page.getByRole('menuitem', { name: 'Archive…' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Archive page' }).click();
  await expect(page.getByText('Archived “Release plan”.')).toBeVisible();
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await expect(page.getByRole('menuitem', { name: 'Add a sub-page' })).toHaveCount(0);
  await page.keyboard.press('Escape');
  await page.evaluate(async (path) => (await import(path)).updatePage(), fixture);
  await expect(page.getByRole('button', { name: 'Restore page' })).toBeVisible();
  await page.getByRole('button', { name: 'Restore page' }).click();
  await page.getByRole('dialog').getByRole('button', { name: 'Restore page' }).click();
  await expect(page.getByText('Restored “Release plan”.')).toBeVisible();
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await expect(page.getByRole('menuitem', { name: 'Add a sub-page' })).toHaveCount(1);
  await page.keyboard.press('Escape');
  expect(
    (await page.evaluate(async (path) => (await import(path)).moveState(), fixture)).archived,
  ).toBe(false);
});

for (const theme of ['light', 'dark'] as const) {
  test(`page lifecycle notices fit the phone view in ${theme}`, async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
    await page.goto('/');
    const fixture = '/test/page-move-browser.tsx';
    await page.evaluate(async (path) => (await import(path)).mountMove(), fixture);
    await page.getByRole('button', { name: 'More', exact: true }).click();
    await page.getByRole('menuitem', { name: 'Put under a page…' }).click();
    await page
      .getByRole('dialog')
      .getByRole('option', { name: 'Design Product', exact: true })
      .click();
    const failed = page.getByRole('alert').filter({ hasText: 'This page is now at the top level' });
    await expect(failed).toBeVisible();
    await page.evaluate(async (path) => (await import(path)).removeTarget(), fixture);
    await failed.getByRole('button', { name: 'Retry' }).click();
    const uncertain = page
      .getByRole('status')
      .filter({ hasText: 'The move could not be confirmed' });
    await expect(uncertain).toBeVisible();
    expect(await uncertain.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
    if (process.env.COLAB_CAPTURE_DIR)
      await page.screenshot({ path: capturePath(`6058-uncertain-390-${theme}.png`) });
    await page.evaluate(async (path) => (await import(path)).mountMove(), fixture);
    await page.getByRole('button', { name: 'More', exact: true }).click();
    await page.getByRole('menuitem', { name: 'Archive…' }).click();
    await page.getByRole('dialog').getByRole('button', { name: 'Archive page' }).click();
    const archived = page.getByRole('status').filter({ hasText: 'Archived “Release plan”.' });
    await expect(archived.getByRole('button', { name: 'Restore page' })).toBeVisible();
    expect(await archived.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
    if (process.env.COLAB_CAPTURE_DIR)
      await page.screenshot({ path: capturePath(`6057-archived-390-${theme}.png`) });
  });
}

test('page header moves under another page at each width and theme', async ({ page }) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width} ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
        await mount(page);
        await page.keyboard.press('Escape');
        await page.getByRole('button', { name: 'More', exact: true }).click();
        await page.getByRole('menuitem', { name: 'Put under a page…' }).click();
        const dialog = page.getByRole('dialog', { name: 'Put “Release plan” under a page' });
        await expect(dialog.getByText('Now under: All pages / Remote launch')).toBeVisible();
        await expect(dialog.getByRole('option', { name: /Remote pages v2/ })).toHaveCount(0);
        const target = dialog.getByRole('option', { name: /Remote data plan design/ });
        await expect(target).toContainText('pm');
        await expect(dialog.getByRole('option', { name: /Remote copy deck/ })).toContainText(
          'All pages / Remote launch',
        );
        if (process.env.COLAB_CAPTURE_DIR)
          await page.screenshot({ path: capturePath(`6058-parent-${width}-${theme}.png`) });
        await target.click();
        await expect(dialog).toHaveCount(0);
        expect(await calls(page)).toEqual([
          { page: id(53), action: 'subpage.detach', body: { pageId: 'notes' } },
          { page: id(51), action: 'subpage.attach', body: { pageId: 'notes' } },
        ]);
      });
});

test('the bar status opens the details with the sub-page count, and Escape returns to it', async ({
  page,
}) => {
  const band = await mount(page);
  // The band in the details drops its own status chip: the headline says the status (#6652).
  await expect(head(band).locator('.work-head-chip')).toBeHidden();
  await expect(toggle(band)).toHaveAccessibleName('4 sub-pages');
  await expect(toggle(band)).toHaveAttribute('aria-expanded', 'false');
  await toggle(band).focus();
  await page.keyboard.press('Enter');
  await expect(band.getByRole('list', { name: 'Sub-pages' })).toBeVisible();
  // Escape closes the details as a whole, open list and all.
  await page.keyboard.press('Escape');
  await expect(page.locator('.page-status-details')).toHaveCount(0);
  const status = page.locator('.page-mobile-title:visible .page-meta-state');
  await expect(status).toBeFocused();
  await expect(status).toHaveAttribute('aria-expanded', 'false');
  // The next pointer action reaches the chip again.
  await status.click();
  await expand(await openBandShown(page));
});

test('an owner can change the manual page state from More', async ({ page }) => {
  await mount(page);
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await page.getByRole('menuitem', { name: 'Manual page state…' }).click();
  const drawer = page.getByRole('dialog', { name: 'Page state' });
  await expect(drawer).toBeVisible();
  await drawer.getByRole('button', { name: /^Page state:/ }).click();
  await page.getByRole('menuitemradio', { name: 'Done', exact: true }).click();
  await expect
    .poll(() => calls(page))
    .toContainEqual({ page: 'notes', action: 'page.state', body: { state: 'done' } });
  await expect(drawer.getByRole('button', { name: /^Page state:/ })).toContainText('Done');
});

test('the owner renames the page in its title row, and from More (#6709)', async ({ page }) => {
  await mount(page);
  // The title row under the bar is where the page is renamed; the bar only follows it. At rest the
  // bar's status sits beside the crumb (#6997, D3), so the details the mount opened cover the title
  // row: Escape closes them first.
  await page.keyboard.press('Escape');
  await expect(page.locator('.page-status-details:visible')).toHaveCount(0);
  const bar = page.locator('.page-mobile-title:visible');
  const titleButton = bar.getByRole('button', { name: 'Release plan', exact: true });
  await expect(titleButton).toHaveText('Release plan');
  // The heading keeps the title as its name; the button says what it does (#6721).
  await expect(bar.getByRole('heading', { name: 'Release plan', exact: true })).toBeVisible();
  await expect(titleButton).toHaveAccessibleDescription('Rename the page');
  // Escape restores the title and sends nothing.
  await titleButton.click();
  const field = bar.getByRole('textbox', { name: 'Page title' });
  await expect(field).toBeFocused();
  await expect(field).toHaveValue('Release plan');
  await field.fill('Something else');
  await page.keyboard.press('Escape');
  await expect(field).toHaveCount(0);
  await expect(titleButton).toHaveText('Release plan');
  // An empty or multi-line title says why and sends nothing.
  await titleButton.click();
  await field.fill('   ');
  await page.keyboard.press('Enter');
  await expect(field).toHaveAttribute('aria-invalid', 'true');
  await expect(bar.getByRole('alert')).toHaveText('Give the page a title.');
  await expect(field).toHaveAccessibleDescription('Give the page a title.');
  expect((await calls(page)).filter((call) => call.action === 'page.title')).toEqual([]);
  // Enter saves the trimmed title: the bar and the tab follow it.
  await field.fill('  Launch plan  ');
  await page.keyboard.press('Enter');
  await expect(field).toHaveCount(0);
  await expect(bar.getByRole('button', { name: 'Launch plan', exact: true })).toHaveText(
    'Launch plan',
  );
  await expect(page).toHaveTitle(/^Launch plan · /);
  // At rest the bar holds only the pill: the page's own title row names it (#7305).
  await expect(page.locator('.colab-topbar-identity:visible')).toHaveCount(0);
  expect((await calls(page)).filter((call) => call.action === 'page.title')).toEqual([
    { page: 'notes', action: 'page.title', body: { title: 'Launch plan' } },
  ]);
  // More's Rename… opens the same editor; a change on another device keeps it open with the reason.
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await page.getByRole('menuitem', { name: 'Rename…' }).click();
  await expect(field).toBeFocused();
  await expect(field).toHaveValue('Launch plan');
  await page.evaluate(() => (window.__workPage!.renameStale = true));
  await field.fill('Launch plan v2');
  await page.keyboard.press('Enter');
  await expect(bar.getByRole('alert')).toContainText('changed on another device');
  await expect(field).toBeVisible();
  // Leaving the field saves too.
  await page.keyboard.press('Tab');
  await expect(field).toHaveCount(0);
  await expect(bar.getByRole('button', { name: 'Launch plan v2', exact: true })).toBeVisible();
});

test('a viewer reads the title and cannot rename the page (#6709)', async ({ page }) => {
  await mount(page, false);
  const bar = page.locator('.page-mobile-title:visible');
  await expect(bar).toContainText('Release plan');
  await expect(bar.locator('.page-title-rename')).toHaveCount(0);
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await expect(page.getByRole('menuitem', { name: 'Rename…' })).toHaveCount(0);
});

for (const state of ['working', 'possibly-stalled'] as const)
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      test(`activity status ${state} at ${width} ${theme}`, async ({ page }) => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
        await page.goto('/');
        await page.evaluate(async (state) => {
          const path = '/test/work-page-browser.tsx';
          (await import(path)).mountWorkPage(true, 'work-fields', false, state);
        }, state);
        const label = state === 'working' ? 'In progress' : 'Possibly stalled';
        const status = page.getByRole('button', { name: `${label}, show status details` });
        await expect(status).toBeVisible();
        await expect(
          page.getByText('Review the release and confirm the remaining work.', { exact: true }),
        ).toBeVisible();
        await reviewScreenshot(page, `activity-${state}-${width}-${theme}.png`);
        await status.click();
        await expect(
          page.locator('.page-status-details:visible .page-status-headline'),
        ).toBeVisible();
        await reviewScreenshot(page, `activity-${state}-details-${width}-${theme}.png`);
      });

test('on a phone the readable title and full work labels scroll together', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 900 });
  const band = await mount(page, true, 'tree', true);
  const title = page.locator('.page-mobile-title:visible h1');
  await expect(title).toHaveText('Release plan');
  const heading = (await title.boundingBox())!;
  const controls = (await band.boundingBox())!;
  expect(heading.width).toBeGreaterThan(100);
  expect(controls.y).toBeGreaterThanOrEqual(heading.y + heading.height);
  await expect(band.locator('.work-page-state')).toHaveText('In progress');
  await expect(toggle(band)).toContainText('4 sub-pages');
  expect(await toggle(band).evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
  await expect
    .poll(
      async () =>
        (await page.locator('#work-page-fixture .frame-host iframe').boundingBox())?.height ?? 0,
    )
    .toBeGreaterThan(900);
  const before = heading.y;
  await page.evaluate(() => window.scrollBy(0, 100));
  await expect.poll(async () => (await title.boundingBox())!.y).toBeLessThan(before);
});

test('the sub-page list opens within the page column at each width', async ({ page }) => {
  test.setTimeout(3 * 30_000);
  stepped.add(page);
  for (const width of [1440, 800, 390])
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: 900 });
      const band = await mount(page);
      await expand(band);
      const list = band.locator('.work-body-transition');
      await expect(list).toBeVisible();
      const box = (await list.boundingBox())!;
      const column = (await page.locator('#work-page-fixture .tmt-ui-shell-main').boundingBox())!;
      expect(box.x).toBeGreaterThanOrEqual(column.x - 1);
      expect(box.x + box.width).toBeLessThanOrEqual(width + 1);
      expect(box.width).toBeGreaterThan(280);
      await expect(band.getByRole('link', { name: 'Remote pages v2', exact: true })).toBeVisible();
    });
});

test('a page without sub-pages offers Add in its page menu', async ({ page }) => {
  const band = await mount(page, true, 'empty');
  await expect(toggle(band)).toHaveCount(0);
  await expect(head(band)).not.toContainText('No sub-pages yet');
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await page.getByRole('menuitem', { name: 'Add a sub-page' }).click();
  const dialog = page.getByRole('dialog', { name: 'Add a sub-page to “Release plan”' });
  await expect(dialog).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  expect(await calls(page)).toEqual([]);
  const shared = await mount(page, false, 'empty');
  await expect(toggle(shared)).toHaveCount(0);
  await expect(shared.getByRole('button', { name: 'Add', exact: true })).toHaveCount(0);
});

test('Mock 3: one list of sub-pages nests three levels in place, each with direct progress', async ({
  page,
}) => {
  const band = await mount(page);
  await expand(band);
  const tree = band.getByRole('list', { name: 'Sub-pages' });
  await expect(tree.locator(':scope > li')).toHaveCount(4);
  await expect(row(band, 'Remote pages v2').locator('.work-row-progress')).toHaveText('2 of 4');
  await expect(row(band, 'Release notes draft').locator('.work-row-progress')).toHaveText('—');
  await expect(row(band, 'Release notes draft').locator('button.work-twisty')).toHaveCount(0);
  await band.getByRole('button', { name: 'Expand Remote pages v2' }).click();
  await expect(row(band, 'Machines detail').locator('.work-row-progress')).toHaveText('1 of 1');
  await band.getByRole('button', { name: 'Expand Machines detail' }).click();
  await expect(row(band, 'Device list columns')).toBeVisible();
  // One level indents the title cell by 24px, and the right-hand columns line up at every level.
  const levels = ['Remote pages v2', 'Machines detail', 'Device list columns'];
  const box = async (title: string, part: string) =>
    (await row(band, title).locator(part).first().boundingBox())!;
  const [one, two, three] = await Promise.all(levels.map((title) => box(title, '.work-twisty')));
  expect(two.x - one.x).toBe(24);
  expect(three.x - two.x).toBe(24);
  for (const part of ['.work-row-progress', '.work-row-state', '.work-row-more']) {
    const boxes = await Promise.all(levels.map((title) => box(title, part)));
    expect(new Set(boxes.map((cell) => cell.x + cell.width)).size, part).toBe(1);
  }
  await expect(row(band, 'Remote pages v2').getByRole('link')).toHaveAttribute(
    'href',
    new RegExp(PAGE.remote),
  );
});

test('Mock 5: Add attaches a chosen page and filters unavailable pages', async ({ page }) => {
  const band = await mount(page);
  await expand(band);
  const dialog = await openAdd(page, band);
  const search = dialog.getByRole('combobox');
  await expect(search).toBeFocused();
  await expect(search).toHaveAttribute('aria-activedescendant', /.+/);
  const active = await search.getAttribute('aria-activedescendant');
  expect(active).toBeTruthy();
  await expect(page.locator(`[id="${active}"]`)).toHaveAttribute('aria-selected', 'true');
  await page.keyboard.press('ArrowDown');
  await expect(search).not.toHaveAttribute('aria-activedescendant', active!);
  const nextActive = await search.getAttribute('aria-activedescendant');
  await expect(page.locator(`[id="${nextActive}"]`)).toHaveAttribute('aria-selected', 'true');
  await search.fill('remote');
  const options = dialog.getByRole('option');
  await expect(options.first()).toHaveText('Create “remote” as a new sub-page');
  for (const title of ['Remote pages v2', 'Remote launch', 'Remote copy deck'])
    await expect(options.filter({ hasText: title })).toHaveCount(0);
  await search.fill('Release plan');
  await expect(options.filter({ hasText: 'Release plan' })).toHaveCount(0);
  // An exact title match offers no Create row.
  await expect(options.filter({ hasText: 'Create “' })).toHaveCount(0);
  await search.fill('data plan');
  await options.filter({ hasText: 'Remote data plan design' }).click();
  await expect(dialog).toHaveCount(0);
  expect(await calls(page)).toEqual([
    { page: 'notes', action: 'subpage.attach', body: { pageId: PAGE.dataPlan } },
  ]);
  const after = await reopen(page);
  await expect(row(after, 'Remote data plan design')).toBeVisible();
  await expect(toggle(after)).toHaveAccessibleName('5 sub-pages');
});

// #5868: the Add window's field is the list's search input, with its tokens and its matcher.
const addField = (dialog: Locator) => dialog.getByRole('combobox', { name: 'Search pages' });
const results = (dialog: Locator) =>
  dialog.getByRole('option').filter({ hasNot: dialog.page().getByText(/^Create /) });
test('Add: a project or by: chip narrows the pages as on the list, and its × brings them back', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const [kind, typed, option, chip] of [
    ['project', 'project:pm', /^pm \(2\)$/, 'Remove project filter pm'],
    ['by', 'by:atl', /^Atlas \(1\)$/, 'Remove author filter Atlas'],
  ] as const)
    await test.step(`${kind}`, async () => {
      const band = await mount(page);
      await expand(band);
      const dialog = await openAdd(page, band);
      const all = await results(dialog).count();
      await addField(dialog).focus();
      await page.keyboard.type(typed);
      await expect(dialog).toBeVisible();
      await page.getByRole('option', { name: option }).click();
      const chosen =
        kind === 'project'
          ? ['Remote data plan design', 'Remote admin prototype']
          : ['Remote data plan design'];
      await expect(results(dialog)).toHaveCount(chosen.length);
      for (const title of chosen)
        await expect(results(dialog).filter({ hasText: title })).toHaveCount(1);
      await dialog.getByRole('button', { name: chip }).click();
      await expect(results(dialog)).toHaveCount(all);
      expect(await calls(page)).toEqual([]);
    });
});

test('Add: Create takes only the free text beside a chip; Backspace on an empty field drops the chip', async ({
  page,
}) => {
  const band = await mount(page);
  await expand(band);
  const dialog = await openAdd(page, band);
  await addField(dialog).focus();
  await page.keyboard.type('project:pm');
  await page.getByRole('option', { name: /^pm \(2\)$/ }).click();
  await expect(dialog.getByRole('button', { name: 'Remove project filter pm' })).toBeVisible();
  // Picking a token adds the space after it; then Backspace on the empty rest removes the chip.
  await page.keyboard.press('Backspace');
  await page.keyboard.press('Backspace');
  await expect(dialog.getByRole('button', { name: 'Remove project filter pm' })).toHaveCount(0);
  await page.keyboard.type('project:pm');
  await page.getByRole('option', { name: /^pm \(2\)$/ }).click();
  await page.keyboard.type('Launch notes');
  await expect(results(dialog)).toHaveCount(0);
  await expect(dialog.getByText('No page matches.')).toBeVisible();
  for (const width of [390, 1440])
    for (const theme of ['light', 'dark'] as const) {
      await page.setViewportSize({ width, height: 844 });
      await page.emulateMedia({ colorScheme: theme });
      await reviewScreenshot(page, `work-add-chip-${width}-${theme}.png`);
    }
  // Arrows and Enter work from the field: the highlighted Create row is picked.
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(dialog).toHaveCount(0);
  expect(await calls(page)).toEqual([
    { page: expect.any(String), action: 'subpage.create', body: { title: 'Launch notes' } },
  ]);
});

test('Create makes a page named as typed; Enter picks the highlighted row, Esc closes', async ({
  page,
}) => {
  const band = await mount(page);
  await expand(band);
  let dialog = await openAdd(page, band);
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  dialog = await openAdd(page, await reopen(page));
  await dialog.getByRole('combobox').fill('remote rollout');
  await page.keyboard.press('Enter');
  await expect(dialog).toHaveCount(0);
  expect(await calls(page)).toEqual([
    { page: 'notes', action: 'subpage.create', body: { title: 'remote rollout' } },
  ]);
  await expect(row(await reopen(page), 'remote rollout').getByRole('link')).toHaveAttribute(
    'href',
    new RegExp(PAGE.made),
  );
});

test('a refused attach says why and keeps the window open, with nothing to clean up', async ({
  page,
}) => {
  const band = await mount(page);
  await expand(band);
  await page.evaluate(() => {
    window.__workPage!.refuse = {
      code: 'COLAB_LINK_REFUSED',
      message: 'Remote data plan design has Release plan below it.',
    };
  });
  const dialog = await openAdd(page, band);
  await dialog.getByRole('combobox').fill('data plan');
  const option = dialog.getByRole('option', { name: /Remote data plan design/ });
  await option.click();
  await expect(dialog.getByRole('alert')).toHaveText(
    'Remote data plan design has Release plan below it.',
  );
  expect((await calls(page)).map(({ action, body }) => [action, body])).toEqual([
    ['subpage.attach', { pageId: PAGE.dataPlan }],
  ]);
  // An outcome nobody knows is not sent again and leaves nothing to clean up.
  await page.evaluate(() => {
    window.__workPage!.unknownAttach = true;
  });
  await option.click();
  await expect(dialog.getByRole('alert')).toHaveText(
    'The result is unknown. Check the sub-pages before trying again.',
  );
  expect(await calls(page)).toHaveLength(2);
});

test('Mock 4: the row menu opens a page or detaches it, here and on a deeper level', async ({
  page,
}) => {
  const band = await mount(page);
  await expand(band);
  const more = (title: string) => band.getByRole('button', { name: `More for ${title}` });
  await row(band, 'Invites tab').hover();
  await more('Invites tab').click();
  await expect(page.getByRole('menuitem')).toHaveText(['Open', 'Detach']);
  await page.getByRole('menuitem', { name: 'Detach' }).click();
  await expect(row(band, 'Invites tab')).toHaveCount(0);
  await band.getByRole('button', { name: 'Expand Remote pages v2' }).click();
  await row(band, 'Pairing flow').hover();
  await more('Pairing flow').click();
  await page.getByRole('menuitem', { name: 'Detach' }).click();
  await expect(row(band, 'Pairing flow')).toHaveCount(0);
  expect(await calls(page)).toEqual([
    { page: 'notes', action: 'subpage.detach', body: { pageId: PAGE.invites } },
    { page: PAGE.remote, action: 'subpage.detach', body: { pageId: PAGE.pairing } },
  ]);
  await row(band, 'Machines list').hover();
  await more('Machines list').click();
  await page.getByRole('menuitem', { name: 'Open' }).click();
  await expect(page).toHaveURL(new RegExp(PAGE.machines));
});

test("a sub-page's state chip changes that page's state, and progress follows", async ({
  page,
}) => {
  const band = await mount(page);
  await expand(band);
  await band.getByRole('button', { name: 'State of Machines list' }).click();
  await page.getByRole('menuitemradio', { name: 'Done', exact: true }).click();
  await expect(band.getByRole('button', { name: 'State of Machines list' })).toContainText('Done');
  await expect(toggle(band)).toHaveAccessibleName('4 sub-pages');
  expect(await calls(page)).toEqual([
    { page: PAGE.machines, action: 'page.state', body: { state: 'done' } },
  ]);
});

test('an archived sub-page leaves the panel and its counts; unarchived, it is back in place (#5867)', async ({
  page,
}) => {
  const band = await mount(page);
  await expand(band);
  const titles = () => band.locator('.work-row-line').getByRole('link').allInnerTexts();
  const before = await titles();
  await expect(toggle(band)).toHaveAccessibleName('4 sub-pages');
  await page.evaluate((id) => window.__workPage!.setArchived!(id, true), PAGE.invites);
  await expect(row(band, 'Invites tab')).toHaveCount(0);
  await expect(toggle(band)).toHaveAccessibleName('3 sub-pages');
  await page.evaluate((id) => window.__workPage!.setArchived!(id, false), PAGE.invites);
  await expect(row(band, 'Invites tab')).toHaveCount(1);
  await expect(toggle(band)).toHaveAccessibleName('4 sub-pages');
  expect(await titles()).toEqual(before);
  // Archiving writes nothing: the link was never removed.
  expect(await calls(page)).toEqual([]);
});

/** Where the page's body starts below its title. */
const bodyOffset = (page: Page) =>
  page.evaluate(() => {
    const title = [...document.querySelectorAll('.page-mobile-title')].find(
      (node) => node.getBoundingClientRect().height > 0,
    )!;
    const body = title.parentElement!.querySelector('.canvas')!;
    return body.getBoundingClientRect().top - title.getBoundingClientRect().bottom;
  });

test('an owner and a viewer start the page body at the same offset under the title', async ({
  page,
}) => {
  const offset = async (owner: boolean) => {
    await page.goto('/');
    await page.evaluate(async (owner) => {
      const path = '/test/work-page-browser.tsx';
      (await import(path)).mountWorkPage(owner, 'work-fields');
    }, owner);
    await expect(page.locator('.page-mobile-title:visible h1')).toBeVisible();
    // Settled: the owner's project host is mounted once the page's projects are known.
    if (owner) await expect(page.locator('.page-header-projects')).toHaveCount(1);
    return bodyOffset(page);
  };
  for (const width of [1440, 390]) {
    await page.setViewportSize({ width, height: 900 });
    // Nothing of the old row under the title keeps room on the owner's page (#6652).
    expect(await offset(true)).toBe(await offset(false));
  }
});

test('a viewer opens the same tree from the bar without write controls, and from More on a phone', async ({
  page,
}) => {
  const band = await mount(page, false);
  // A viewer never receives the work facts a status is computed from: the bar shows none (#6611);
  // its sub-pages chip stands where the owner's status is (#6652), and nothing sits under the title.
  await expect(page.locator('.tmt-ui-topbar .page-bar-status')).toHaveCount(0);
  await expect(page.locator('.page-mobile-title .work-band')).toHaveCount(0);
  await expect(page.locator('.tmt-ui-topbar:visible .page-bar-subpages')).toContainText(
    '4 sub-pages',
  );
  await expand(band);
  await band.getByRole('button', { name: 'Expand Remote pages v2' }).click();
  await expect(row(band, 'Machines detail')).toBeVisible();
  await expect(band.getByRole('button', { name: /^More for / })).toHaveCount(0);
  await expect(band.getByRole('button', { name: /^State of / })).toHaveCount(0);
  await expect(band.getByRole('button', { name: 'Add', exact: true })).toHaveCount(0);
  await page.keyboard.press('Escape');
  await page.setViewportSize({ width: 390, height: 844 });
  await expect(page.locator('.page-bar-subpages')).toHaveCount(0);
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await page.getByRole('menuitem', { name: 'Sub-pages (4)' }).click();
  const sheet = page.getByRole('dialog', { name: 'Sub-pages (4)' });
  await expect(sheet.locator('.work-row-line')).toHaveCount(4);
});

test('the sub-page list in the status details scrolls on its own within the viewport', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 420 });
  const band = await mount(page, true, 'tree', true);
  await expand(band);
  await band.getByRole('button', { name: 'Expand Remote pages v2' }).click();
  await band.getByRole('button', { name: 'Expand Machines detail' }).click();
  const top = (await head(band).boundingBox())!.y;
  const body = band.locator('.work-body');
  await expect
    .poll(() => body.evaluate((node) => node.scrollHeight > node.clientHeight))
    .toBe(true);
  const shown = (await body.boundingBox())!;
  expect(shown.y + shown.height).toBeLessThanOrEqual(420);
  await body.evaluate((node) => node.scrollBy(0, 120));
  await expect.poll(() => body.evaluate((node) => node.scrollTop)).toBeGreaterThan(0);
  expect((await head(band).boundingBox())!.y).toBe(top);
});

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`captures Mocks 1-6 at ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      const shot = (name: string) =>
        reviewScreenshot(page, `work-panel-${name}-${width}-${theme}.png`);
      let band = await mount(page);
      await toggle(band).hover();
      await shot('mock1-collapsed');
      await expand(band);
      await band.getByRole('button', { name: 'Expand Remote pages v2' }).click();
      await row(band, 'Remote pages v2').hover();
      await shot('mock3-expanded');
      await row(band, 'Invites tab').hover();
      await band.getByRole('button', { name: 'More for Invites tab' }).click();
      await shot('mock4-row-menu');
      // Escape closes only the row menu; the details stay open around it.
      await page.keyboard.press('Escape');
      await expect(page.getByRole('menu')).toHaveCount(0);
      await expect(band).toBeVisible();
      await expect(band.getByRole('button', { name: 'More for Invites tab' })).toBeFocused();
      const dialog = await openAdd(page, band);
      await dialog.getByRole('combobox').fill('remote');
      await shot('mock5-add');
      band = await mount(page, true, 'empty');
      await expect(toggle(band)).toHaveCount(0);
      await shot('mock2-empty');
    });

for (const width of [390, 1440])
  for (const theme of ['light', 'dark'] as const)
    test(`Add dialog owns overflow and whole-field focus at ${width}px ${theme}`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      const band = await mount(page, true, 'many');
      await expand(band);
      const dialog = await openAdd(page, band);
      const input = dialog.getByRole('combobox');
      const heading = dialog.getByRole('heading', { name: /Add a sub-page/ });
      await expect(heading).toBeVisible();
      expect(
        await heading.evaluate((el) => {
          const box = el.getBoundingClientRect();
          return el.contains(document.elementFromPoint(box.left + 4, box.top + box.height / 2));
        }),
      ).toBe(true);
      // The list's search field is itself the bordered area around its mark and chips.
      const wrapper = dialog.locator('.page-list-search-field');
      const list = dialog.locator('[data-slot="command-list"]');
      await expect(dialog.getByRole('option')).not.toHaveCount(0);
      // Bounded by the viewport minus space-l on each side.
      const inset = await page.evaluate(() =>
        Number.parseFloat(
          getComputedStyle(document.documentElement).getPropertyValue('--tmt-ui-space-l'),
        ),
      );
      const bounds = await dialog.boundingBox();
      expect(bounds!.y).toBeGreaterThanOrEqual(inset - 0.5);
      expect(bounds!.y + bounds!.height).toBeLessThanOrEqual(900 - inset + 0.5);
      // The window itself never scrolls; only its list does.
      expect(await dialog.evaluate((node) => node.scrollHeight <= node.clientHeight)).toBe(true);
      const overflow = await list.evaluate((node) => ({
        scroll: node.scrollHeight,
        client: node.clientHeight,
        overflow: getComputedStyle(node).overflowY,
      }));
      expect(overflow.scroll).toBeGreaterThan(overflow.client);
      expect(overflow.overflow).toBe('auto');
      const capture = async (state: string) => {
        const name = `5859-add-${state}-${width}-${theme}.png`;
        const image = await page.screenshot({ path: capturePath(name) });
        await test.info().attach(name, { body: image, contentType: 'image/png' });
      };
      await input.blur();
      await capture('empty');
      await input.focus();
      const focus = await wrapper.evaluate((node) => {
        const style = getComputedStyle(node);
        return {
          radius: style.borderRadius,
          tokenRadius: style.getPropertyValue('--tmt-ui-radius-card').trim(),
          outline: style.outlineStyle,
          width: style.outlineWidth,
          tokenWidth: style.getPropertyValue('--tmt-ui-focus-width').trim(),
          // The mark sits inside the ring: one area, not a ring around the text alone.
          markInside: (() => {
            const mark = node
              .closest('.work-add-search')!
              .querySelector('svg')!
              .getBoundingClientRect();
            const field = node.getBoundingClientRect();
            return mark.left >= field.left && mark.right <= field.right;
          })(),
        };
      });
      expect(focus.radius).toBe(focus.tokenRadius);
      expect(focus.outline).toBe('solid');
      expect(focus.width).toBe(focus.tokenWidth);
      expect(focus.markInside).toBe(true);
      await capture('focused');
      const top = (await input.boundingBox())!.y;
      await list.evaluate((node) => (node.scrollTop = node.scrollHeight));
      await expect.poll(() => list.evaluate((node) => node.scrollTop)).toBeGreaterThan(0);
      expect((await input.boundingBox())!.y).toBe(top);
      const footer = dialog.locator('[data-slot="dialog-footer"]');
      expect(
        (await footer.boundingBox())!.y + (await footer.boundingBox())!.height,
      ).toBeLessThanOrEqual(900);
      // One column gap: the footer sits as far below the list as the list block below the header.
      const gaps = await dialog.evaluate((node) => {
        const box = (selector: string) => node.querySelector(selector)!.getBoundingClientRect();
        return {
          header: box('.work-add-command').top - box('[data-slot="dialog-header"]').bottom,
          footer: box('[data-slot="dialog-footer"]').top - box('.work-add-command').bottom,
        };
      });
      expect(gaps.footer).toBe(gaps.header);
      await capture('scrolled');
      await page.keyboard.press('Escape');
      await expect(dialog).toHaveCount(0);
      expect(await calls(page)).toEqual([]);
    });
