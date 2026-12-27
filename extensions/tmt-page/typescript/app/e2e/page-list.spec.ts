import { expect, test, type Page } from '@playwright/test';
import { capturePath, reviewScreenshot } from './captures.js';
import { openModuleNavigation, workTabs } from '../test/home-list.js';

/** Pages of tests whose cases run as steps, each case with one mount. */
const stepped = new WeakSet<Page>();
async function mount(
  page: Page,
  size:
    | 'few'
    | 'bulk'
    | 'none'
    | 'unmanaged'
    | 'long'
    | 'full'
    | 'shells'
    | 'owner-activity'
    | 'work-order' = 'few',
  hash = '/work/list',
  remembered?: string,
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
  if (remembered !== undefined)
    await page.evaluate(async (name) => {
      const path = '/test/page-list-browser.tsx';
      const { pageListSpace } = await import(path);
      localStorage.setItem(`tmt-colab-project-scope-v1:${pageListSpace}`, name);
    }, remembered);
  await page.clock.setFixedTime(new Date('2026-10-09T00:00:00Z'));
  await page.evaluate(
    async ({ size, hash }) => {
      const path = '/test/page-list-browser.tsx';
      await (await import(path)).mountPageList(size, hash);
    },
    { size, hash },
  );
}
async function storedScope(page: Page) {
  return page.evaluate(async () => {
    const path = '/test/page-list-browser.tsx';
    const { pageListSpace } = await import(path);
    return localStorage.getItem(`tmt-colab-project-scope-v1:${pageListSpace}`);
  });
}
/** The fixture mounts beside the hidden app, which renders the same route; scope to the fixture. */
const app = (page: Page) => page.locator('#list-fixture');
const rows = (page: Page) => app(page).locator('.page-list-table [data-page-id]');
const titles = (page: Page) => rows(page).locator('.tmt-ui-list-title > a');
const search = (page: Page) => app(page).getByRole('combobox', { name: 'Search pages' });
const requests = (page: Page) => page.evaluate(() => window.__projectRequests);
/** The shell's module menu: All pages, Shortcuts, then Work settings, nested under Colab in the
 * rail (and in the phone drawer). */
const moduleMenu = (page: Page) => app(page).locator('nav.tmt-ui-rail:visible');
/** A project picked from Filter is a token in the search field, the same one typing makes. */
const scopeTrigger = (page: Page, value = 'All pages') =>
  value === 'All pages'
    ? app(page).getByRole('button', { name: 'Filter', exact: true })
    : app(page).getByRole('button', { name: `Remove project filter ${value}`, exact: true });
async function openFilter(page: Page) {
  await app(page).getByRole('button', { name: 'Filter', exact: true }).click();
}
async function fromScopeMenu(page: Page, name: string) {
  await openFilter(page);
  await page.getByRole('menuitem', { name: 'Manage projects…', exact: true }).click();
  if (name === 'New project…')
    await app(page)
      .getByRole('dialog', { name: 'Manage projects' })
      .getByRole('button', { name: 'New project', exact: true })
      .click();
}
async function scopeTo(page: Page, name: string) {
  if (name === 'All pages') {
    const chip = app(page).getByRole('button', { name: /^Remove project filter / });
    while (await chip.count()) await chip.first().click();
  } else {
    await openFilter(page);
    await page.getByRole('menuitemcheckbox', { name, exact: true }).click();
  }
}
/**
 * Filter by a project the way the list offers it: a `project:` token picked from the search's
 * suggestions, then applied with Enter (the list has no project chip row; projects scope from the
 * module menu).
 */
async function filterProject(page: Page, name: string) {
  // Focus the editor directly: its centre can be a token's Remove button.
  await search(page).focus();
  await page.keyboard.press('End');
  await page.keyboard.type(`project:${name.split(' ')[0]}`);
  await page.getByRole('option', { name: new RegExp(`^${name} \\(\\d+\\)$`) }).click();
  await page.keyboard.press('Enter');
  await expect(
    app(page)
      .locator('[data-kind=project]')
      .filter({ hasText: `project:${name}` }),
  ).toBeVisible();
}
/** A project option in the open Filter menu. */
const menuProject = (page: Page, name: string) =>
  page.getByRole('menuitemcheckbox', { name, exact: true });
const manageRequests = (page: Page) => page.evaluate(() => window.__projectManage);
/** A page's project crumb links to the scoped list, which opens on All like any bare link. */
const showAll = (page: Page) =>
  app(page)
    .getByRole('tab', { name: /^All, \d+\+?$/ })
    .click();

test('opening the page list shows owner activity for a page without a PR', async ({ page }) => {
  await mount(page, 'owner-activity');
  const row = rows(page).filter({ hasText: 'Owner activity page' });
  // The stage is a fact in the row menu (#7113).
  await row.getByRole('button', { name: /^More for/ }).click();
  await expect(page.getByRole('menu').locator('.tmt-page-list-stage')).toHaveText('In progress');
  await page.keyboard.press('Escape');
  expect(await page.evaluate(() => window.__activityReads)).toBe(1);
});

test("a writer's project group opens the picker while search retains project filtering", async ({
  page,
}) => {
  await mount(page);
  const group = rows(page).nth(1).locator('.tmt-page-list-project-picker');
  await group.click();
  await expect(page.getByRole('menuitemcheckbox', { name: 'design' })).toHaveAttribute(
    'aria-checked',
    'true',
  );
  await page.keyboard.press('Escape');
  await expect(group).toBeFocused();
  await expect(titles(page)).toHaveText(['Alpha plan', 'Beta review', 'Gamma notes', 'Delta ops']);
  await expect(app(page).locator('[data-kind=project]')).toHaveCount(0);
  expect(await requests(page)).toEqual([]);
  await filterProject(page, 'design');
  await expect(titles(page)).toHaveText(['Alpha plan', 'Beta review']);
  await app(page).getByRole('button', { name: 'Remove project filter design' }).click();
  await expect(titles(page)).toHaveCount(4);
  await filterProject(page, 'q4 plan');
  await expect(titles(page)).toHaveText(['Alpha plan']);
});

test('search filter chips keep their own size beside large controls at each width and theme', async ({
  page,
}) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [390, 1440])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width}px ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await mount(page, 'bulk');
        await page.evaluate((theme) => {
          document.documentElement.dataset.theme = theme;
        }, theme);
        await filterProject(page, 'old');
        await search(page).blur();
        const home = app(page).locator('.home[data-page-list]');
        for (const mode of ['normal', 'sticky'] as const) {
          if (mode === 'sticky') {
            await home.evaluate((node) => {
              const boundary = node.querySelector('.page-list-controls-boundary')!;
              node.scrollTop +=
                boundary.getBoundingClientRect().bottom - node.getBoundingClientRect().top + 1;
            });
            await expect(home).toHaveAttribute('data-compact', '');
          } else await expect(home).not.toHaveAttribute('data-compact');
          const metrics = await home.evaluate((node) => {
            const chip = node.querySelector('.tmt-rich-input-chip[data-kind=project]')!;
            // The same leaf markup outside the control row is an independent size/style control.
            const reference = chip.cloneNode(true) as HTMLElement;
            const referenceOwner = document.createElement('div');
            referenceOwner.className = 'tmt-rich-input';
            referenceOwner.style.cssText = 'position:fixed;left:-10000px;top:0';
            referenceOwner.append(reference);
            chip.closest('[data-tmt-ui]')!.append(referenceOwner);
            const measure = (target: Element) => {
              const box = target.getBoundingClientRect();
              const style = getComputedStyle(target);
              return {
                height: box.height,
                width: box.width,
                border: style.borderTopColor,
                radius: style.borderTopLeftRadius,
              };
            };
            const actual = {
              chip: measure(chip),
              remove: measure(chip.querySelector('button')!),
            };
            const expected = {
              chip: measure(reference),
              remove: measure(reference.querySelector('button')!),
            };
            referenceOwner.remove();
            const searchBox = node.querySelector('.page-list-search-box')!;
            const large = Number.parseFloat(
              getComputedStyle(searchBox).getPropertyValue('--tmt-ui-control-size-l'),
            );
            return {
              actual,
              expected,
              large,
              filter: measure(node.querySelector('.page-list-filter-menu button')!),
              sort: measure(node.querySelector('.page-list-sort button')!),
              searchActionSize: getComputedStyle(searchBox)
                .getPropertyValue('--tmt-ui-host-action-min-height')
                .trim(),
              searchIconSize: getComputedStyle(searchBox)
                .getPropertyValue('--tmt-ui-host-icon-action-size')
                .trim(),
            };
          });
          expect(metrics.actual).toEqual(metrics.expected);
          expect(metrics.actual.chip.height).toBeLessThan(metrics.large);
          expect(metrics.actual.remove.height).toBeLessThan(metrics.large);
          expect(metrics.filter.height).toBe(metrics.large);
          expect(metrics.sort.height).toBe(metrics.large);
          expect(Number.parseFloat(metrics.searchActionSize)).not.toBe(metrics.large);
          expect(Number.parseFloat(metrics.searchIconSize)).not.toBe(metrics.large);
          const name = `5857-search-project-${width}-${theme}-${mode}.png`;
          const image = await page.screenshot({ path: await capturePath(name) });
          await test.info().attach(name, { body: image, contentType: 'image/png' });
        }
        await app(page).getByRole('button', { name: 'Remove project filter old' }).click();
        await expect(app(page).locator('[data-kind=project]')).toHaveCount(0);
        await expect(search(page)).toBeFocused();
      });
});

test('nothing takes focus on load, so the search field idles on its rule border', async ({
  page,
}) => {
  await mount(page);
  await expect(titles(page)).toHaveCount(4);
  await expect(search(page)).not.toBeFocused();
  expect(await page.evaluate(() => document.activeElement === document.body)).toBe(true);
  await page.keyboard.press('/');
  await expect(search(page)).toBeFocused();
});

test('keyboard removing a filter token keeps editor focus and applies the token removal', async ({
  page,
}) => {
  await mount(page);
  await filterProject(page, 'design');
  await expect(titles(page)).toHaveText(['Alpha plan', 'Beta review']);
  const remove = app(page).getByRole('button', { name: 'Remove project filter design' });
  await remove.focus();
  await remove.press('Enter');
  await expect(
    app(page).locator('[data-kind=project]').filter({ hasText: 'project:design' }),
  ).toHaveCount(0);
  await expect(titles(page)).toHaveCount(4);
  await expect(search(page)).toBeFocused();
  await filterProject(page, 'design');
  await remove.focus();
  await remove.press('Space');
  await expect(
    app(page).locator('[data-kind=project]').filter({ hasText: 'project:design' }),
  ).toHaveCount(0);
  await expect(titles(page)).toHaveCount(4);
  await expect(search(page)).toBeFocused();
  // The same native chip contract applies to creator tokens introduced on main.
  for (const key of ['Enter', 'Space']) {
    await page.keyboard.type('by:stu');
    await expect(search(page)).toContainText('by:stu');
    await expect(page.getByRole('option')).toHaveText(['Studio agent (1)']);
    await page.keyboard.press('Enter');
    await expect(
      app(page).locator('[data-kind=by]').filter({ hasText: 'by:Studio agent' }),
    ).toBeVisible();
    await page.keyboard.press('Enter');
    await expect(titles(page)).toHaveText(['Alpha plan']);
    const authorRemove = app(page).getByRole('button', {
      name: 'Remove author filter Studio agent',
    });
    await authorRemove.focus();
    await authorRemove.press(key);
    await expect(app(page).locator('[data-kind=by]')).toHaveCount(0);
    await expect(titles(page)).toHaveCount(4);
    await expect(search(page)).toBeFocused();
  }
});

test('typing project: suggests names, Enter takes one, Enter again applies free text, Escape clears', async ({
  page,
}) => {
  await mount(page);
  await search(page).click();
  await page.keyboard.type('project:des');
  // The suggestion list is a popover outside the fixture.
  const options = page.getByRole('option');
  await expect(options).toHaveText(['design (2)']);
  await page.keyboard.press('Enter');
  await expect(
    app(page).locator('[data-kind=project]').filter({ hasText: 'project:design' }),
  ).toBeVisible();
  // The list follows the draft as it is typed (#6688); the address takes it on Enter only.
  await expect(titles(page)).toHaveCount(2);
  await page.keyboard.type('beta');
  await expect(titles(page)).toHaveText(['Beta review']);
  expect(new URL(page.url()).hash).not.toContain('q=');
  await page.keyboard.press('Enter');
  await expect(titles(page)).toHaveText(['Beta review']);
  expect(new URL(page.url()).hash).toContain('q=beta');
  // Leaving the field applies a draft as Enter does, so Back returns to the list before it.
  await page.keyboard.press('End');
  for (let i = 0; i < 4; i++) await page.keyboard.press('Backspace');
  await expect(titles(page)).toHaveCount(2);
  expect(new URL(page.url()).hash).toContain('q=beta');
  await page.locator('body').click({ position: { x: 5, y: 5 } });
  await expect.poll(() => new URL(page.url()).hash).not.toContain('q=');
  await page.goBack();
  await expect.poll(() => new URL(page.url()).hash).toContain('q=beta');
  await expect(titles(page)).toHaveText(['Beta review']);
  await search(page).focus();
  await page.keyboard.press('Escape');
  await expect(titles(page)).toHaveCount(4);
  await expect(app(page).locator('[data-kind=project]')).toHaveCount(0);
  expect(new URL(page.url()).hash).not.toContain('project');
});

test('a pin leads the list in pin order, an unpin puts the page back, and a refusal is told', async ({
  page,
}) => {
  await mount(page);
  const order = async () => (await titles(page).allTextContents()).map((title) => title.trim());
  const before = await order();
  const [first, second] = [before[2], before[1]];
  const pin = (title: string, name: 'Pin' | 'Unpin') =>
    rows(page)
      .filter({ hasText: title })
      .getByRole('button', { name: new RegExp(`^${name} `) });
  await pin(first, 'Pin').click();
  await expect(pin(first, 'Unpin')).toHaveAttribute('aria-pressed', 'true');
  await pin(second, 'Pin').click();
  await expect(pin(second, 'Unpin')).toBeVisible();
  expect((await order()).slice(0, 2)).toEqual([first, second]);
  expect(await page.evaluate(() => window.__pinRequests)).toEqual([
    { pageId: expect.any(String), pinned: true },
    { pageId: expect.any(String), pinned: true },
  ]);
  await pin(first, 'Unpin').click();
  await expect(pin(first, 'Pin')).toHaveAttribute('aria-pressed', 'false');
  expect((await order())[0]).toBe(second);
  // The owner refuses a pin over its limit: the list is unchanged and the words say what to do.
  await page.evaluate(() => (window.__pinRefusal = 'CAPACITY'));
  await pin(first, 'Pin').click();
  await expect(app(page).getByRole('alert')).toContainText('At most 20 pages can be pinned');
  await expect(pin(first, 'Pin')).toHaveAttribute('aria-pressed', 'false');
});

test('pinned rows lead the list and stay in one scroll axis at each width and theme', async ({
  page,
}) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width} ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await mount(page);
        await page.evaluate((theme) => {
          document.documentElement.dataset.theme = theme;
        }, theme);
        async function pinRow(title: string) {
          const row = rows(page).filter({ hasText: title });
          if (width < 480) {
            await row.getByRole('button', { name: `More for ${title}` }).click();
            await page.getByRole('menuitem', { name: 'Pin', exact: true }).click();
          } else await row.getByRole('button', { name: `Pin ${title}` }).click();
        }
        for (const title of ['Gamma notes', 'Beta review']) await pinRow(title);
        await expect(titles(page).first()).toHaveText('Gamma notes');
        await expect(rows(page).nth(1)).toContainText('Beta review');
        expect(
          await page.evaluate(
            () => document.documentElement.scrollWidth <= document.documentElement.clientWidth,
          ),
        ).toBe(true);
        await reviewScreenshot(page, `4356-pinned-list-${width}-${theme}.png`);
        await page.evaluate(() => (window.__pinRefusal = 'CAPACITY'));
        await pinRow('Alpha plan');
        await expect(app(page).getByRole('alert')).toContainText('Unpin one first');
        await reviewScreenshot(page, `4356-pin-refused-${width}-${theme}.png`);
      });
});

test('the row menu shows the creator and stage while an unsummarized row still shows its time', async ({
  page,
}) => {
  await mount(page);
  const metadata = (title: string) => rows(page).filter({ hasText: title });
  await metadata('Alpha plan').getByRole('button', { name: 'More for Alpha plan' }).click();
  await expect(page.getByRole('menu').getByText('Author: Studio agent')).toBeVisible();
  await expect(page.getByRole('menu').locator('.tmt-page-list-stage[data-stage=needs]')).toHaveText(
    'Needs you · 1',
  );
  await page.keyboard.press('Escape');
  const gamma = metadata('Gamma notes');
  await expect(gamma.locator('time')).toBeVisible();
});

test('typing by: suggests creators, a token filters by creator and free text matches them too', async ({
  page,
}) => {
  await mount(page);
  await search(page).click();
  await page.keyboard.type('by:');
  await expect(page.getByRole('option')).toHaveText(['Ada (1)', 'Studio agent (1)']);
  await page.keyboard.type('stu');
  await expect(page.getByRole('option')).toHaveText(['Studio agent (1)']);
  await page.keyboard.press('Enter');
  await expect(
    app(page).locator('[data-kind=by]').filter({ hasText: 'by:Studio agent' }),
  ).toBeVisible();
  await page.keyboard.press('Enter');
  await expect(titles(page)).toHaveText(['Alpha plan']);
  expect(new URL(page.url()).hash).toContain('by');
  // Creators combine with projects as an AND, and several creators as an OR.
  await filterProject(page, 'ops');
  await expect(titles(page)).toHaveCount(0);
  await app(page).getByRole('button', { name: 'Remove project filter ops' }).click();
  await app(page).getByRole('button', { name: 'Remove author filter Studio agent' }).click();
  await expect(titles(page)).toHaveCount(4);
  await expect(app(page).locator('[data-kind=by]')).toHaveCount(0);
  await search(page).click();
  await page.keyboard.type('ada');
  await page.keyboard.press('Enter');
  await expect(titles(page)).toHaveText(['Beta review']);
});

test('a multi-word creator keeps its space in the token and the address, and an unknown one finds nothing', async ({
  page,
}) => {
  await mount(page);
  await search(page).click();
  await page.keyboard.type('by:stu');
  await page.keyboard.press('Enter');
  const token = app(page).locator('[data-kind=by]').filter({ hasText: 'by:Studio agent' });
  await expect(token).toBeVisible();
  await page.keyboard.press('Enter');
  await expect(titles(page)).toHaveText(['Alpha plan']);
  // The name travels through the address whole, so a reload restores the same token and rows.
  const hash = new URL(page.url()).hash;
  expect(new URLSearchParams(hash.slice(hash.indexOf('?') + 1)).get('by')).toBe('["Studio agent"]');
  await page.evaluate((hash) => {
    location.hash = '/blocked';
    location.hash = hash;
  }, hash);
  await expect(
    app(page).locator('[data-kind=by]').filter({ hasText: 'by:Studio agent' }),
  ).toBeVisible();
  await expect(titles(page)).toHaveText(['Alpha plan']);
  // A creator no page has is the ordinary empty result, not an error.
  await app(page).getByRole('button', { name: 'Remove author filter Studio agent' }).click();
  await search(page).click();
  await page.keyboard.type('by:nobody');
  await page.keyboard.press('Enter');
  // The Enter that applies the text, and the list read in the same task: a key press is a
  // discrete event, so the list has drawn what is applied before the route update arrives, and
  // no later render can rescue a list still showing the draft (#6711).
  const shownAfterEnter = await search(page).evaluate((field) => {
    field.dispatchEvent(
      new KeyboardEvent('keydown', {
        key: 'Enter',
        code: 'Enter',
        bubbles: true,
        cancelable: true,
      }),
    );
    return document.querySelectorAll('#list-fixture .page-list-table [data-page-id]').length;
  });
  expect(shownAfterEnter).toBe(0);
  await expect(rows(page)).toHaveCount(0);
  await expect(app(page).getByText('No pages match', { exact: true })).toBeVisible();
});

test('free text matches titles and projects, a miss says so and clears', async ({ page }) => {
  await mount(page);
  await search(page).click();
  await page.keyboard.type('q4');
  await page.keyboard.press('Enter');
  await expect(titles(page)).toHaveText(['Alpha plan']);
  await search(page).click();
  await page.keyboard.type(' nothing');
  await page.keyboard.press('Enter');
  await expect(rows(page)).toHaveCount(0);
  await expect(app(page).getByText('No pages match', { exact: true })).toBeVisible();
  await app(page).getByRole('button', { name: 'Clear filters' }).click();
  await expect(titles(page)).toHaveCount(4);
  await expect(search(page)).toHaveText('');
});

test('the list keeps its filter in the address and restores it on reload', async ({ page }) => {
  await mount(page);
  await filterProject(page, 'design');
  await expect(titles(page)).toHaveCount(2);
  const hash = new URL(page.url()).hash;
  await page.evaluate((hash) => {
    location.hash = '/blocked';
    location.hash = hash;
  }, hash);
  await expect(titles(page)).toHaveCount(2);
  await expect(
    app(page).locator('[data-kind=project]').filter({ hasText: 'project:design' }),
  ).toBeVisible();
});

test('Work List keeps the page list and applies an old /all link’s search', async ({ page }) => {
  await mount(page);
  await expect(app(page).locator('.tmt-ui-topbar-title-current')).toHaveCount(0);
  await expect(app(page).locator('.colab-catalog-title')).toHaveText('Work');
  await expect(app(page).locator('.work-landing')).toHaveCount(0);
  await mount(page, 'few', `/all?project=${encodeURIComponent(JSON.stringify(['design']))}`);
  await expect(titles(page)).toHaveText(['Alpha plan', 'Beta review']);
  const hash = new URL(page.url()).hash;
  expect(hash).toMatch(/^#\/work\/list\?/);
  expect(hash).toContain('project');
  // Invalid search is dropped and the address is the plain Work List.
  await mount(page, 'few', '/all?project=design&q=123');
  await expect(titles(page)).toHaveCount(4);
  expect(new URL(page.url()).hash).toBe('#/work/list');
});

test('the Needs you tab keeps the pages waiting on the viewer, combines with a project and survives reload', async ({
  page,
}) => {
  await mount(page);
  const needs = app(page).getByRole('tab', { name: /Needs you, 1/ });
  await expect(needs).toHaveAttribute('aria-selected', 'false');
  await needs.click();
  await expect(needs).toHaveAttribute('aria-selected', 'true');
  await expect(titles(page)).toHaveText(['Alpha plan']);
  expect(new URL(page.url()).hash).toContain('needs=true');
  // It combines with the project filter: the waiting page is not in `ops`.
  await filterProject(page, 'ops');
  await expect(titles(page)).toHaveCount(0);
  await expect(app(page).getByText('No pages match', { exact: true })).toBeVisible();
  await app(page).getByRole('button', { name: 'Remove project filter ops' }).click();
  await expect(titles(page)).toHaveText(['Alpha plan']);
  const hash = new URL(page.url()).hash;
  await page.evaluate((hash) => {
    location.hash = '/blocked';
    location.hash = hash;
  }, hash);
  await expect(titles(page)).toHaveText(['Alpha plan']);
  await expect(needs).toHaveAttribute('aria-selected', 'true');
  // Another tab leaves it.
  await app(page)
    .getByRole('tab', { name: /^All, \d+\+?$/ })
    .click();
  await expect(titles(page)).toHaveCount(4);
  expect(new URL(page.url()).hash).not.toContain('needs');
});

test('sort orders by title; the Archived tab shows archived pages and counts them', async ({
  page,
}) => {
  await mount(page);
  await app(page).getByRole('button', { name: 'Sort: Recently updated' }).click();
  await app(page).getByRole('menuitemradio', { name: 'Title' }).click();
  await expect(titles(page)).toHaveText(['Alpha plan', 'Beta review', 'Delta ops', 'Gamma notes']);
  await app(page).getByRole('button', { name: 'Sort: Title' }).click();
  await app(page).getByRole('menuitemradio', { name: 'Recently updated' }).click();
  await expect(titles(page)).toHaveText(['Alpha plan', 'Beta review', 'Gamma notes', 'Delta ops']);
  const all = app(page).getByRole('tab', { name: /^All, \d+\+?$/ });
  const archived = app(page).getByRole('tab', { name: 'Archived, 1' });
  await expect(all).toHaveAttribute('aria-selected', 'true');
  await expect(archived).toHaveAttribute('aria-selected', 'false');
  await archived.click();
  await expect(archived).toHaveAttribute('aria-selected', 'true');
  expect(new URL(page.url()).hash).toContain('archived=true');
  await expect(titles(page)).toHaveText(['Archived spec']);
  // The project suggestions count only what the tab shows.
  await search(page).click();
  await page.keyboard.type('project:');
  await expect(page.getByRole('option')).toHaveText(['design (1)']);
  await page.keyboard.press('Escape');
  await all.click();
  await expect(titles(page)).toHaveCount(4);
  expect(new URL(page.url()).hash).not.toContain('archived');
});

const operations = (page: Page) => page.evaluate(() => window.__pageOperations);
const confirmDialog = (page: Page, name: string) => page.getByRole('dialog', { name });
const status = (page: Page) => app(page).locator('.page-list-status');

test('a waiting page shows its stage and colored dot in the row menu', async ({ page }) => {
  await mount(page);
  const alpha = rows(page).filter({ hasText: 'Alpha plan' });
  // Its stage, in the row menu (#7113), keeps the dot in the waiting colour, the word and the count.
  await alpha.getByRole('button', { name: 'More for Alpha plan' }).click();
  const waiting = page.getByRole('menu').locator('.tmt-page-list-stage[data-stage=needs]');
  await expect(waiting).toHaveText('Needs you · 1');
  await expect(waiting.locator('.tmt-page-list-stage-dot')).toBeVisible();
  await page.keyboard.press('Escape');
});

test('row actions show on hover and focus; a row opens in a new tab without leaving the list', async ({
  page,
}) => {
  await mount(page);
  const row = rows(page).filter({ hasText: 'Beta review' });
  const actions = row.locator('.tmt-data-table-actions');
  await expect(actions).toHaveCSS('opacity', '0');
  await row.hover();
  await expect(actions).toHaveCSS('opacity', '1');
  await page.mouse.move(0, 0);
  await expect(actions).toHaveCSS('opacity', '0');
  await row.getByRole('link', { name: 'Beta review' }).focus();
  await expect(actions).toHaveCSS('opacity', '1');
  await row.getByRole('button', { name: 'Open Beta review in a new tab' }).click();
  expect(await page.evaluate(() => window.__opened)).toEqual([
    {
      url: expect.stringMatching(/#\/pages\/c0000002-1111-4111-8111-000000000001$/),
      target: '_blank',
      features: 'noopener',
    },
  ]);
  await expect(titles(page)).toHaveCount(4);
});

test('archiving from a row confirms, explains restoration, and sends one statement', async ({
  page,
}) => {
  await mount(page);
  const row = rows(page).filter({ hasText: 'Gamma notes' });
  await expect(row.getByRole('button', { name: 'Archive Gamma notes' })).toHaveAttribute(
    'aria-haspopup',
    'dialog',
  );
  await row.getByRole('button', { name: 'Archive Gamma notes' }).click();
  const dialog = confirmDialog(page, 'Archive “Gamma notes”?');
  await expect(dialog.locator('footer')).toHaveCSS('border-top-width', '1px');
  await expect(
    dialog.locator('footer').getByRole('button', { name: 'Cancel', exact: true }),
  ).toHaveCSS('border-top-width', '1px');
  await expect(dialog).toContainText(
    'An archived page stays readable, but nobody can edit it. You can restore it from Archived.',
  );
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(dialog).toHaveCount(0);
  expect(await operations(page)).toEqual([]);
  await row.getByRole('button', { name: 'Archive Gamma notes' }).click();
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  expect(await operations(page)).toEqual([]);
  await row.getByRole('button', { name: 'Archive Gamma notes' }).click();
  await dialog.getByRole('button', { name: 'Archive page' }).click();
  await expect(dialog).toHaveCount(0);
  await expect(status(page)).toHaveText('Archived “Gamma notes”.');
  expect(await operations(page)).toEqual([
    { operation: 'page.archive', pageId: 'c0000003-1111-4111-8111-000000000001' },
  ]);
  await expect(titles(page)).toHaveText(['Alpha plan', 'Beta review', 'Delta ops']);
  await expect(app(page).getByRole('tab', { name: 'Archived, 2' })).toBeVisible();
});

test('deleting from the menu names the page, says it cannot be undone, and removes it', async ({
  page,
}) => {
  await mount(page);
  const row = rows(page).filter({ hasText: 'Delta ops' });
  await row.getByRole('button', { name: 'More for Delta ops' }).click();
  await expect(page.getByRole('menuitem', { name: 'Archive' })).toBeVisible();
  await page.getByRole('menuitem', { name: 'Delete' }).click();
  const dialog = confirmDialog(page, 'Delete “Delta ops”?');
  await expect(dialog).toContainText(
    'The page, its comments, attachments and whiteboards are deleted. A whiteboard that another page keeps stays. This cannot be undone.',
  );
  await expect(dialog).not.toContainText('archive');
  await dialog.getByRole('button', { name: 'Delete page' }).click();
  await expect(dialog).toHaveCount(0);
  await expect(status(page)).toHaveText('Deleted “Delta ops”.');
  expect(await operations(page)).toEqual([
    { operation: 'page.delete', pageId: 'c0000004-1111-4111-8111-000000000001' },
  ]);
  await expect(titles(page)).toHaveText(['Alpha plan', 'Beta review', 'Gamma notes']);
  // Rename… opens the page with its title in edit, the one place a title is edited (#6709).
  await rows(page)
    .filter({ hasText: 'Beta review' })
    .getByRole('button', { name: 'More for Beta review' })
    .click();
  await page.getByRole('menuitem', { name: 'Rename…' }).click();
  await expect.poll(() => new URL(page.url()).hash).toContain('/pages/');
  await expect(page.getByRole('textbox', { name: 'Page title' })).toBeFocused();
  await expect(page.getByRole('textbox', { name: 'Page title' })).toHaveValue('Beta review');
});

test('an archived row offers Restore and Delete while keeping archive unavailable', async ({
  page,
}) => {
  await mount(page);
  await app(page)
    .getByRole('tab', { name: /^Archived/ })
    .click();
  const row = rows(page).filter({ hasText: 'Archived spec' });
  await expect(row.getByRole('button', { name: /^Archive / })).toHaveCount(0);
  await row.getByRole('button', { name: 'More for Archived spec' }).click();
  await expect(page.getByRole('menuitem')).toHaveText([
    'Open in new tab',
    'Pin',
    'Manage…',
    'Projects…',
    'Restore',
    'Delete',
    'Copy page ID',
  ]);
  await page.getByRole('menuitem', { name: 'Delete' }).click();
  await confirmDialog(page, 'Delete “Archived spec”?')
    .getByRole('button', { name: 'Delete page' })
    .click();
  await expect(status(page)).toHaveText('Deleted “Archived spec”.');
  await expect(app(page).getByText('No archived pages.')).toBeVisible();
  await expect(app(page).getByRole('tab', { name: 'Archived, 0' })).toBeVisible();
});

test('archived topics are under Archived with their code, and come back from there', async ({
  page,
}) => {
  // The fixture's own IDs: Alpha plan is page 1.
  const topic = (n: number, title: string, code: string, pageGone = false) => ({
    topicId: `d${String(n).padStart(7, '0')}-1111-4111-8111-000000000001`,
    pageId: `c${String(pageGone ? 900 : 1).padStart(7, '0')}-1111-4111-8111-000000000001`,
    code,
    title,
    pageTitle: pageGone ? '' : 'Alpha plan',
    pageGone,
  });
  await page.addInitScript(
    (topics) => {
      window.__archivedTopics = { topics, unread: 0 };
    },
    [topic(1, 'Launch notes', 'T-120001'), topic(2, 'Old measures', 'T-120002', true)],
  );
  await mount(page);
  // Before a page is deleted it is said that its topics stay.
  await rows(page)
    .filter({ hasText: 'Alpha plan' })
    .getByRole('button', { name: 'More for Alpha plan' })
    .click();
  await page.getByRole('menuitem', { name: 'Delete' }).click();
  const dialog = page.getByRole('dialog', { name: 'Delete “Alpha plan”?' });
  await expect(dialog).toContainText('1 archived topic stays. You find it under Archived.');
  await dialog.getByRole('button', { name: 'Cancel' }).click();

  await app(page).getByRole('tab', { name: 'Archived, 3' }).click();
  const topics = app(page).getByRole('region', { name: 'Topics' });
  await expect(topics.getByRole('listitem')).toHaveText([
    /Launch notes\s*T-120001\s*Alpha plan\s*Bring back/,
    /Old measures\s*T-120002\s*Its page is deleted\s*Bring back/,
  ]);
  await page.evaluate(() => (window.__topicRefusal = 'COLAB_SHARED'));
  await topics.getByRole('button', { name: 'Bring back “Launch notes”' }).click();
  await expect(topics.getByRole('alert')).toHaveText(
    'The page is shared, so the topic stays archived. Stop sharing the page first.',
  );
  await topics.getByRole('button', { name: 'Bring back “Launch notes”' }).click();
  await expect(topics.getByRole('status')).toHaveText(
    '“Launch notes” is back on “Alpha plan”. Open the page',
  );
  await topics.getByRole('button', { name: 'Bring back “Old measures”' }).click();
  await expect(topics.getByRole('status')).toHaveText(
    '“Old measures” is now a page of its own. Open the page',
  );
  await expect(topics.getByRole('listitem')).toHaveCount(0);
  await expect(app(page).getByRole('tab', { name: 'Archived, 1' })).toBeVisible();
});

test('the question before a delete opens whole, and a list that cannot be read says so', async ({
  page,
}) => {
  await page.addInitScript(() => {
    window.__archivedTopics = {
      topics: [
        {
          topicId: 'd0000001-1111-4111-8111-000000000001',
          pageId: 'c0000001-1111-4111-8111-000000000001',
          code: 'T-120001',
          title: 'Launch notes',
          pageTitle: 'Alpha plan',
          pageGone: false,
        },
      ],
      unread: 0,
    };
  });
  await mount(page);
  const ask = async (title: string) => {
    await rows(page)
      .filter({ hasText: title })
      .getByRole('button', { name: `More for ${title}` })
      .click();
    await page.getByRole('menuitem', { name: 'Delete' }).click();
  };
  const dialog = page.getByRole('dialog', { name: /^Delete/ });
  const stays = dialog.getByText(/archived topic/i);

  // It waits for the count, so that no line comes or goes in it.
  let known = () => {};
  await page.exposeFunction('topicsKnown', () => new Promise<void>((done) => (known = done)));
  await page.evaluate(() => {
    window.__holdTopics = (window as unknown as { topicsKnown(): Promise<void> }).topicsKnown();
  });
  await ask('Beta review');
  await expect(page.getByRole('menu')).toHaveCount(0);
  await expect(dialog).toHaveCount(0);
  known();
  await expect(dialog).toBeVisible();
  await expect(stays).toHaveCount(0);
  await dialog.getByRole('button', { name: 'Cancel' }).click();

  // Not for ever: then it says it without a number.
  await page.evaluate(() => {
    window.__holdTopics = new Promise(() => {});
  });
  await ask('Beta review');
  await expect(stays).toHaveText('Archived topics stay. You find them under Archived.');
  await dialog.getByRole('button', { name: 'Cancel' }).click();

  // Another tab deletes the page: what is said is what was done, not what the row said.
  await page.evaluate(() => {
    window.__holdTopics = undefined;
    window.__pageGone = true;
  });
  await app(page)
    .getByRole('tab', { name: /^Archived/ })
    .click();
  const topics = app(page).getByRole('region', { name: 'Topics' });
  await topics.getByRole('button', { name: 'Bring back “Launch notes”' }).click();
  await expect(topics.getByRole('status')).toHaveText(
    '“Launch notes” is now a page of its own. Open the page',
  );

  await page.evaluate(() => (window.__topicsFail = true));
  await app(page).getByRole('tab', { name: /^All/ }).click();
  await app(page)
    .getByRole('tab', { name: /^Archived/ })
    .click();
  await expect(topics.getByRole('alert')).toContainText('The archived topics cannot be read now.');
  await page.evaluate(() => (window.__topicsFail = false));
  await topics.getByRole('button', { name: 'Try again' }).click();
  await expect(topics).toHaveCount(0);
});

test('a change your machine accepted but has not confirmed says so in plain words at each width and theme', async ({
  page,
}) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390]) {
    for (const theme of ['light', 'dark'] as const) {
      await test.step(`${width} ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await mount(page);
        await page.evaluate((theme) => {
          document.documentElement.dataset.theme = theme;
        }, theme);
        await page.evaluate(() => {
          window.__operationMode = 'unverified';
        });
        await rows(page)
          .filter({ hasText: 'Gamma notes' })
          .getByRole('button', { name: 'More for Gamma notes' })
          .click();
        await page.getByRole('menuitem', { name: 'Archive' }).click();
        await confirmDialog(page, 'Archive “Gamma notes”?')
          .getByRole('button', { name: 'Archive page' })
          .click();
        await expect(status(page)).toHaveText(
          '“Gamma notes”: your machine accepted the change, but it is not confirmed yet. Open Manage page to check again.',
        );
        expect(
          await page.evaluate(
            () => document.documentElement.scrollWidth <= document.documentElement.clientWidth,
          ),
        ).toBe(true);
        await reviewScreenshot(page, `4171-not-confirmed-${width}-${theme}.png`);
      });
    }
  }
});

test('a refused statement changes nothing and says why; an unverified one is not called done', async ({
  page,
}) => {
  await mount(page);
  const row = rows(page).filter({ hasText: 'Gamma notes' });
  await page.evaluate(() => {
    window.__operationMode = 'refuse';
  });
  await row.getByRole('button', { name: 'Archive Gamma notes' }).click();
  await confirmDialog(page, 'Archive “Gamma notes”?')
    .getByRole('button', { name: 'Archive page' })
    .click();
  await expect(status(page)).toHaveText(
    'This device is not allowed to manage pages. Reopen your paired session.',
  );
  await expect(status(page)).toHaveAttribute('data-tone', 'error');
  expect(await operations(page)).toEqual([]);
  await expect(titles(page)).toHaveCount(4);
  await page.evaluate(() => {
    window.__operationMode = 'unverified';
  });
  await row.getByRole('button', { name: 'Archive Gamma notes' }).click();
  await confirmDialog(page, 'Archive “Gamma notes”?')
    .getByRole('button', { name: 'Archive page' })
    .click();
  await expect(status(page)).toContainText(
    'your machine accepted the change, but it is not confirmed yet',
  );
  await expect(status(page)).not.toHaveText(/^Archived/);
});

test('a project with only active pages says its archived view is empty, not that it has no pages', async ({
  page,
}) => {
  await mount(page, 'few', '/work/list?scope=ops');
  await expect(titles(page)).toHaveText(['Delta ops']);
  await app(page)
    .getByRole('tab', { name: /^Archived/ })
    .click();
  await expect(app(page).getByText('No archived pages in ops.')).toBeVisible();
  await expect(app(page).getByText('No pages in ops yet.')).toHaveCount(0);
});

const selectRow = (page: Page, title: string) =>
  app(page).getByRole('checkbox', { name: `Select ${title}` });
const bulkBar = (page: Page) => app(page).getByRole('region', { name: 'Bulk actions' });

test('selecting pages adds the website bulk bar below the controls; Escape and Clear remove it', async ({
  page,
}) => {
  await mount(page);
  await expect(bulkBar(page)).toHaveCount(0);
  await selectRow(page, 'Alpha plan').check();
  await expect(bulkBar(page).getByRole('status')).toHaveText('1 selected');
  await selectRow(page, 'Beta review').check();
  await expect(bulkBar(page).getByRole('status')).toHaveText('2 selected');
  // The website keeps search available above the selection actions.
  await expect(search(page)).toBeVisible();
  await expect(rows(page).filter({ hasText: 'Alpha plan' })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  await page.keyboard.press('Escape');
  await expect(bulkBar(page)).toHaveCount(0);
  await expect(search(page)).toBeVisible();
  await expect(selectRow(page, 'Alpha plan')).not.toBeChecked();
  await selectRow(page, 'Gamma notes').check();
  await bulkBar(page).getByRole('button', { name: 'Clear selection' }).click();
  await expect(bulkBar(page)).toHaveCount(0);
});

test('a filter that hides a selected page drops it from the selection', async ({ page }) => {
  await mount(page);
  await selectRow(page, 'Alpha plan').check();
  await selectRow(page, 'Delta ops').check();
  await expect(bulkBar(page).getByRole('status')).toHaveText('2 selected');
  await scopeTo(page, 'design');
  await expect(bulkBar(page).getByRole('status')).toHaveText('1 selected');
  await scopeTo(page, 'All pages');
  // Delta ops is shown again but is not selected again: what was hidden was dropped.
  await expect(bulkBar(page).getByRole('status')).toHaveText('2 selected');
});

test('bulk add and remove send one whole-set request for the selected pages that change', async ({
  page,
}) => {
  await mount(page);
  await selectRow(page, 'Beta review').check();
  await selectRow(page, 'Gamma notes').check();
  await bulkBar(page).getByRole('button', { name: 'Projects…' }).click();
  await page.getByRole('menuitemcheckbox', { name: 'q4 plan' }).click();
  await expect(status(page)).toHaveText('Added 2 pages to q4 plan.');
  expect(await requests(page)).toEqual([
    {
      page: 'c0000002-1111-4111-8111-000000000001',
      changes: [
        { pageId: 'c0000002-1111-4111-8111-000000000001', projects: ['design', 'q4 plan'] },
        { pageId: 'c0000003-1111-4111-8111-000000000001', projects: ['q4 plan'] },
      ],
    },
  ]);
  // The unified picker reflects the completed add and does not send another write until toggled.
  await expect(page.getByRole('menuitemcheckbox', { name: 'q4 plan' })).toHaveAttribute(
    'aria-checked',
    'true',
  );
  expect(await requests(page)).toHaveLength(1);
  await page.getByRole('menuitemcheckbox', { name: 'q4 plan' }).click();
  await expect(status(page)).toHaveText('Removed 2 pages from q4 plan.');
  expect((await requests(page)).at(-1)!.changes.map((c) => c.projects)).toEqual([['design'], []]);
});

test('a bulk add leaves a full page out and says so', async ({ page }) => {
  await mount(page, 'full');
  await selectRow(page, 'Full page').check();
  await selectRow(page, 'Gamma notes').check();
  await bulkBar(page).getByRole('button', { name: 'Projects…' }).click();
  await page.getByRole('menuitemcheckbox', { name: 'extra' }).click();
  await expect(status(page)).toHaveText(
    'Added 1 page to extra. 1 page is in 8 projects already and was skipped.',
  );
  expect((await requests(page)).at(-1)!.changes).toHaveLength(1);
});

test('bulk archive confirms with the count and titles, then sends one statement per page', async ({
  page,
}) => {
  await mount(page);
  // The list read after the change is taken before the owner folded it (#6707).
  await page.evaluate(() => (window.__listLags = true));
  await selectRow(page, 'Beta review').check();
  await selectRow(page, 'Gamma notes').check();
  await bulkBar(page).getByRole('button', { name: 'Archive', exact: true }).click();
  const dialog = confirmDialog(page, 'Archive 2 pages?');
  await expect(dialog.getByRole('listitem')).toHaveText(['Beta review', 'Gamma notes']);
  await expect(dialog).toContainText('You can restore them from Archived.');
  await dialog.getByRole('button', { name: 'Archive pages' }).click();
  await expect(status(page)).toHaveText('Archived 2 pages.');
  expect(await operations(page)).toEqual([
    { operation: 'page.archive', pageId: 'c0000002-1111-4111-8111-000000000001' },
    { operation: 'page.archive', pageId: 'c0000003-1111-4111-8111-000000000001' },
  ]);
  await expect(bulkBar(page)).toHaveCount(0);
  await expect(titles(page)).toHaveText(['Alpha plan', 'Delta ops']);
  // The tab and the Archived list follow at once, without a reload, and Restore does the same.
  const archivedTab = app(page).getByRole('tab', { name: /^Archived, / });
  await expect(archivedTab).toHaveAccessibleName('Archived, 3');
  await archivedTab.click();
  await expect(titles(page)).toHaveText(['Beta review', 'Gamma notes', 'Archived spec']);
  await page.evaluate(() => (window.__listLags = true));
  await rows(page)
    .filter({ hasText: 'Gamma notes' })
    .getByRole('button', { name: 'More for Gamma notes' })
    .click();
  await page.getByRole('menuitem', { name: 'Restore' }).click();
  await page
    .getByRole('dialog')
    .getByRole('button', { name: /^Restore/ })
    .click();
  await expect(titles(page)).toHaveText(['Beta review', 'Archived spec']);
  await expect(archivedTab).toHaveAccessibleName('Archived, 2');
});

test('bulk delete in the Archived tab offers no archive and confirms the count', async ({
  page,
}) => {
  await mount(page);
  await app(page)
    .getByRole('tab', { name: /^Archived/ })
    .click();
  await selectRow(page, 'Archived spec').check();
  await expect(bulkBar(page).getByRole('button', { name: 'Archive', exact: true })).toHaveCount(0);
  await bulkBar(page).getByRole('button', { name: 'More', exact: true }).click();
  await page.getByRole('menuitem', { name: 'Delete', exact: true }).click();
  const dialog = confirmDialog(page, 'Delete “Archived spec”?');
  await expect(dialog).toContainText('This cannot be undone.');
  await dialog.getByRole('button', { name: 'Delete page' }).click();
  await expect(status(page)).toHaveText('Deleted “Archived spec”.');
});

test('a refusal stops the batch, names the page and keeps the rest selected', async ({ page }) => {
  await mount(page);
  await selectRow(page, 'Beta review').check();
  await selectRow(page, 'Gamma notes').check();
  await selectRow(page, 'Delta ops').check();
  await page.evaluate(() => {
    window.__operationMode = 'refuse-second';
  });
  await bulkBar(page).getByRole('button', { name: 'More', exact: true }).click();
  await page.getByRole('menuitem', { name: 'Delete', exact: true }).click();
  await confirmDialog(page, 'Delete 3 pages?')
    .getByRole('button', { name: 'Delete pages' })
    .click();
  await expect(status(page)).toHaveText(
    'Updated 1 of 3 pages. “Gamma notes” was not changed: This device is not allowed to manage pages. Reopen your paired session.',
  );
  await expect(status(page)).toHaveAttribute('data-tone', 'error');
  expect(await operations(page)).toEqual([
    { operation: 'page.delete', pageId: 'c0000002-1111-4111-8111-000000000001' },
  ]);
  // The page that went is gone from the list; the two that did not are still selected.
  await expect(titles(page)).toHaveText(['Alpha plan', 'Gamma notes', 'Delta ops']);
  await expect(bulkBar(page).getByRole('status')).toHaveText('2 selected');
});

test('list keys move, select, archive and open menus, and stay out of text fields, menus and dialogs', async ({
  page,
}) => {
  await mount(page);
  const link = (title: string) => rows(page).getByRole('link', { name: title, exact: true });
  // Nothing takes focus on load; `/` focuses the search, a key typed there writes to it, and
  // Escape on an empty search hands the keys back to the list.
  await expect(search(page)).not.toBeFocused();
  await page.keyboard.press('/');
  await expect(search(page)).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(search(page)).not.toBeFocused();
  await page.keyboard.press('j');
  await expect(link('Alpha plan')).toBeFocused();
  await page.keyboard.press('j');
  await expect(link('Beta review')).toBeFocused();
  await page.keyboard.press('k');
  await expect(link('Alpha plan')).toBeFocused();
  await page.keyboard.press('k');
  await expect(link('Alpha plan')).toBeFocused();
  await page.keyboard.press('x');
  await expect(selectRow(page, 'Alpha plan')).toBeChecked();
  await page.keyboard.press('j');
  await page.keyboard.press('x');
  await expect(bulkBar(page).getByRole('status')).toHaveText('2 selected');
  // With a selection, e archives it; the dialog is modal, so no key reaches the list.
  await page.keyboard.press('e');
  const dialog = confirmDialog(page, 'Archive 2 pages?');
  await expect(dialog).toBeVisible();
  await page.keyboard.press('x');
  await page.keyboard.press('j');
  await page.keyboard.press('Escape');
  await expect(dialog).toHaveCount(0);
  await expect(bulkBar(page).getByRole('status')).toHaveText('2 selected');
  expect(await operations(page)).toEqual([]);
  await page.keyboard.press('Escape');
  await expect(bulkBar(page)).toHaveCount(0);
  // Without a selection, e archives the focused row, and l opens its projects menu.
  await link('Gamma notes').focus();
  await page.keyboard.press('l');
  await expect(page.getByRole('menuitemcheckbox', { name: 'design' })).toBeVisible();
  await page.keyboard.press('j');
  await page.keyboard.press('x');
  await expect(bulkBar(page)).toHaveCount(0);
  await page.keyboard.press('Escape');
  await link('Gamma notes').focus();
  await page.keyboard.press('e');
  await expect(confirmDialog(page, 'Archive “Gamma notes”?')).toBeVisible();
  await page.keyboard.press('Escape');
  // `/` focuses the search; typing a key there writes to it and selects nothing.
  await page.keyboard.press('/');
  await expect(search(page)).toBeFocused();
  await page.keyboard.type('xj');
  await expect(bulkBar(page)).toHaveCount(0);
  // The list follows the typed text (#6688); cleared, every row is as it was.
  await page.keyboard.press('Escape');
  await expect(selectRow(page, 'Gamma notes')).not.toBeChecked();
});

test('a reader gets search, filters and the scope, but no project writes or archived tab', async ({
  page,
}) => {
  await mount(page, 'unmanaged');
  const readonlyRow = rows(page).filter({ hasText: 'Alpha plan' });
  await expect(readonlyRow.getByRole('checkbox', { name: 'Select Alpha plan' })).toBeDisabled();
  await expect(readonlyRow.getByRole('button', { name: /Archive Alpha plan/ })).toHaveCount(0);
  await readonlyRow.getByRole('button', { name: 'More for Alpha plan' }).click();
  await expect(page.getByRole('menu').getByText('Access: Read-only')).toBeVisible();
  for (const action of ['Manage…', 'Projects…', 'Archive', 'Delete'])
    await expect(
      page.getByRole('menuitem', { name: `${action} — Read-only access` }),
    ).toHaveAttribute('aria-disabled', 'true');
  await page.keyboard.press('Escape');
  await expect(app(page).getByRole('tablist', { name: 'Page views' })).toHaveCount(0);
  await expect(app(page).getByRole('button', { name: /^Projects for/ })).toHaveCount(0);
  await filterProject(page, 'ops');
  await expect(titles(page)).toHaveText(['Delta ops']);
  await openFilter(page);
  await expect(
    page.getByRole('group', { name: 'Project', exact: true }).getByRole('menuitemcheckbox'),
  ).toHaveCount(3);
  await page.keyboard.press('Escape');
  await expect(app(page).getByRole('button', { name: 'Project actions' })).toHaveCount(0);
});

test('Work tabs and capsule shortcuts, templates and settings have separate rows', async ({
  page,
}) => {
  await mount(page);
  // A wide screen's module rows are in the menu floated from the pill (#6997).
  const menu = await openModuleNavigation(page);
  await expect(menu.locator('a[data-id="all"], a[data-id^="work:"]')).toHaveCount(0);
  await expect(workTabs(page).getByRole('link').allTextContents()).resolves.toEqual([
    'Overview',
    'All pages 4',
    'Team',
    'To-dos',
  ]);
  await expect(menu.locator('.tmt-ui-rail-sub-group')).toHaveText(['ShortcutsManage']);
  await expect(menu.getByRole('button', { name: 'Manage', exact: true })).toBeVisible();
  await expect(menu.getByRole('button', { name: 'New shortcut' })).toHaveCount(0);
  expect(
    await menu
      .locator('.tmt-ui-rail-sub a[data-id]')
      .evaluateAll((nodes) => nodes.map((node) => (node as HTMLElement).dataset.id)),
  ).toEqual(['templates', 'teams', 'colab-settings']);
  // Templates follows Shortcuts as a standalone Work row.
  const templatesRow = (await menu.locator('a[data-id="templates"]').boundingBox())!;
  const shortcutsHeading = (await menu.getByText('Shortcuts', { exact: true }).boundingBox())!;
  expect(templatesRow.y).toBeGreaterThanOrEqual(shortcutsHeading.y + shortcutsHeading.height);
  await expect(
    menu.getByRole('list', { name: 'Shortcuts' }).locator('a[data-id="templates"]'),
  ).toHaveCount(0);
  // No project rows or project commands: projects live in the list's filter. With no dashboard,
  // no Dashboards group.
  await expect(menu).not.toContainText('Dashboards');
  await expect(menu).not.toContainText('design');
  await expect(menu).not.toContainText('New project');
  await expect(menu.locator('[aria-current="page"]')).toHaveCount(1);
  await expect(menu.locator('a[data-id="colab"]')).toHaveAttribute('aria-current', 'page');
  await expect(workTabs(page).getByRole('link', { name: /^All pages / })).toHaveAttribute(
    'aria-current',
    'page',
  );
  // A project scope is a filter of All pages, which stays the one selected row. The open menu's
  // scrim takes presses, so Escape closes it before the list's own controls.
  await page.keyboard.press('Escape');
  await scopeTo(page, 'design');
  await openModuleNavigation(page);
  await expect(menu.locator('[aria-current="page"]')).toHaveCount(1);
  await expect(menu.locator('a[data-id="colab"]')).toHaveAttribute('aria-current', 'page');
  await expect(workTabs(page).getByRole('link', { name: /^All pages / })).toHaveAttribute(
    'aria-current',
    'page',
  );
  await page.keyboard.press('Escape');
  // The ⋯ beside the project filter holds the project commands.
  await fromScopeMenu(page, 'All projects…');
  await expect(app(page).getByRole('dialog', { name: 'Manage projects' })).toBeVisible();
  // With a dashboard: the same list, Dashboards after Shortcuts, and the dashboard selects its row.
  await mount(page, 'shells');
  await openModuleNavigation(page);
  await expect(menu.locator('.tmt-ui-rail-sub-group')).toHaveText([
    'ShortcutsManage',
    'Dashboards',
  ]);
  expect(
    await menu.locator('.tmt-ui-rail-sub a[data-id]').evaluateAll((nodes) =>
      nodes.map((node) => {
        const id = (node as HTMLElement).dataset.id!;
        return id.startsWith('shell:') ? 'shell' : id;
      }),
    ),
  ).toEqual(['templates', 'shell', 'teams', 'colab-settings']);
  const shell = menu.locator('a[data-id^="shell:"]');
  await expect(shell).toHaveText('Reading shell');
  const dashboardIcon = shell.locator(':scope > svg.tmt-ui-shell-icon');
  await expect(dashboardIcon).toHaveAttribute('aria-hidden', 'true');
  await expect(dashboardIcon.locator('rect')).toHaveCount(4);
  await page.evaluate(async () => {
    const storePath = '/src/shortcut-store.ts';
    const fixturePath = '/test/page-list-browser.tsx';
    const { ShortcutStore } = await import(storePath);
    const { pageListSpace } = await import(fixturePath);
    new ShortcutStore(pageListSpace).save({ name: 'Comparison', search: {} });
  });
  const bookmark = menu.locator('a[data-id^="shortcut:"] > svg.tmt-ui-shell-icon');
  for (const property of ['width', 'height', 'color'])
    expect(
      await dashboardIcon.evaluate(
        (node, key) => getComputedStyle(node).getPropertyValue(key),
        property,
      ),
    ).toBe(
      await bookmark.evaluate(
        (node, key) => getComputedStyle(node).getPropertyValue(key),
        property,
      ),
    );
  await expect(shell).toHaveAttribute('href', /#\/pages\/[0-9a-f-]+$/);
  await shell.click();
  await expect(page).toHaveURL(/#\/pages\//);
  // The pick closed the floated menu (#6997); open it again to read its selection.
  await openModuleNavigation(page);
  await expect(menu.locator('[aria-current="page"]')).toHaveCount(1);
  await expect(shell).toHaveAttribute('aria-current', 'page');
});

test('the module menu opens Work settings read-only and selects only its row', async ({ page }) => {
  await mount(page, 'shells');
  // The one rail: the same items as on every other TMT page.
  await expect(app(page).locator('.tmt-ui-rail .tmt-ui-rail-item')).toHaveCount(6);
  expect(
    await app(page)
      .locator('.tmt-ui-rail .tmt-ui-rail-item')
      .evaluateAll((nodes) => nodes.map((node) => (node as HTMLElement).dataset.id)),
  ).toEqual(['home', 'colab', 'design', 'remote', 'digest', 'settings']);
  await openModuleNavigation(page);
  await expect(moduleMenu(page).locator('a[data-id^="shell:"]')).toHaveText('Reading shell');
  await moduleMenu(page).getByRole('link', { name: 'Work settings', exact: true }).click();
  await expect(page).toHaveURL(/#\/settings$/);
  const settings = page.getByRole('region', { name: 'Work settings' }).first();
  // Only the CLI can supply current machine values.
  await expect(settings).toContainText('View current settings in the terminal');
  await expect(settings.locator('.tmt-ui-command code')).toHaveText('tmt page settings');
  const machine = settings.getByRole('region', { name: 'Machine settings', exact: true });
  await expect(machine).toContainText('CLI managed');
  await expect(machine.locator('dt')).toHaveText([
    'Open in browser',
    'Page expiry',
    'Agent pages',
    'Page store',
  ]);
  await expect(machine.locator('.colab-settings-value')).toHaveCount(0);
  // The pick closed the floated menu; open it again to read its selection.
  await openModuleNavigation(page);
  await expect(
    moduleMenu(page).locator('a[data-id="colab-settings"][aria-current="page"]'),
  ).toBeVisible();
  await expect(moduleMenu(page).locator('[aria-current="page"]')).toHaveCount(1);
});

test('the scope menu keeps a muted total and attention dot readable through selection in each theme', async ({
  page,
}) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const theme of ['light', 'dark'] as const) {
    await test.step(`${theme}`, async () => {
      await page.emulateMedia({ colorScheme: theme });
      await mount(page);
      await page.evaluate((theme) => {
        document.documentElement.dataset.theme = theme;
      }, theme);
      await page.evaluate(async () => {
        const storePath = '/src/shortcut-store.ts';
        const fixturePath = '/test/page-list-browser.tsx';
        const { ShortcutStore } = await import(storePath);
        const { pageListSpace } = await import(fixturePath);
        const store = new ShortcutStore(pageListSpace);
        store.save({ name: 'All work', search: {} });
        store.save({
          name: 'Design work',
          search: { project: ['design'] },
        });
      });
      await openModuleNavigation(page);
      const all = moduleMenu(page).getByRole('link', { name: 'All work · 4 total', exact: true });
      await expect(all).toBeVisible();
      await expect(all.locator('.tmt-ui-shell-count')).toHaveText('4');
      await expect(all.locator('.tmt-ui-attention-dot')).toHaveCount(0);
      const row = moduleMenu(page).getByRole('link', {
        name: 'Design work · 2 total, 1 needs you',
        exact: true,
      });
      await expect(row.locator('.tmt-ui-module-menu-label')).toHaveText('Design work');
      await expect(row.locator('.tmt-ui-shell-count')).toHaveText('2');
      await expect(row.locator('.tmt-ui-attention-dot')).toHaveCount(1);
      // At rest: open settings so the shortcut is not the selected row.
      await moduleMenu(page).locator('a[data-id="colab-settings"]').click();
      // The pick closed the floated menu (#6997); open it again, the pointer resting off the rows at
      // the menu's inner edge.
      await openModuleNavigation(page);
      const menuBox = (await app(page).locator('nav.tmt-ui-rail').boundingBox())!;
      await page.mouse.move(menuBox.x + menuBox.width - 4, menuBox.y + 8);
      await expect(row).not.toHaveAttribute('aria-current', 'page');
      // #5826: the shared attention dot replaces the former rail-specific indicator.
      const colors = await row.evaluate((element) => {
        const color = (target: Element) => getComputedStyle(target).color;
        const role = (name: string) => {
          const probe = document.createElement('span');
          probe.style.color = `var(--tmt-ui-color-${name})`;
          element.append(probe);
          const value = color(probe);
          probe.remove();
          return value;
        };
        return {
          total: color(element.querySelector('.tmt-ui-shell-count:not([data-kind])')!),
          attention: getComputedStyle(element.querySelector('.tmt-ui-attention-dot')!)
            .backgroundColor,
          name: color(element.querySelector('.tmt-ui-module-menu-label')!),
          primary: role('text'),
          secondary: role('secondary'),
          waiting: role('waiting'),
        };
      });
      await expect(row).toHaveAccessibleName('Design work · 2 total, 1 needs you');
      expect(colors.total).toBe(colors.secondary);
      expect(colors.name).toBe(colors.secondary);
      expect(colors.total).toBe(colors.name);
      expect(colors.attention).toBe(colors.waiting);
      expect(colors.attention).not.toBe(colors.total);
      const paint = () =>
        row.locator('.tmt-ui-shell-count').evaluateAll((nodes) =>
          nodes.map((node) => {
            const css = getComputedStyle(node);
            return {
              color: css.color,
              fill: css.backgroundColor,
              font: css.fontFamily,
              padding: css.padding,
            };
          }),
        );
      const before = await paint();
      expect(before).toHaveLength(1);
      expect(before[0]!.fill).toBe('rgba(0, 0, 0, 0)');
      await row.click();
      await openModuleNavigation(page);
      await expect(row).toHaveAttribute('aria-current', 'page');
      expect(await paint()).toEqual(before);
      await reviewScreenshot(page, `3952-scope-menu-${theme}.png`);
    });
  }
});

/** The project conditions the address holds, decoded. */
const addressProjects = (page: Page) =>
  decodeURIComponent(new URL(page.url()).hash).match(/project=(\[[^\]]*\])/)?.[1] ?? '';

test('a project picked from Filter is the typed token and scopes the list, suggestions and Needs you', async ({
  page,
}) => {
  await mount(page);
  await scopeTo(page, 'ops');
  await expect(scopeTrigger(page, 'ops')).toBeVisible();
  // The same token typing makes, inside the field: one condition, one place.
  const token = app(page).locator('.page-list-search-box [data-kind=project]');
  await expect(token).toHaveText('project:ops');
  expect(addressProjects(page)).toBe('["ops"]');
  expect(new URL(page.url()).hash).not.toContain('scope');
  await expect(titles(page)).toHaveText(['Delta ops']);
  // Only the project's pages feed the count: nothing waits in ops.
  await expect(app(page).getByRole('tab', { name: 'Needs you, 0' })).toBeVisible();
  // The suggestions do not offer a project the field already holds.
  await search(page).click();
  await page.keyboard.press('End');
  await page.keyboard.type('project:');
  await expect(page.getByRole('option')).toHaveCount(0);
  // Escape clears the whole draft, the picked project with it.
  await page.keyboard.press('Escape');
  await expect(token).toHaveCount(0);
  await expect(titles(page)).toHaveCount(4);
  await scopeTo(page, 'design');
  await expect(titles(page)).toHaveText(['Alpha plan', 'Beta review']);
  await expect(app(page).getByRole('tab', { name: /Needs you, 1/ })).toBeVisible();
  // Another project: token narrows further: a page must be in both.
  await filterProject(page, 'q4 plan');
  await expect(titles(page)).toHaveText(['Alpha plan']);
  await search(page).focus();
  await page.keyboard.press('End');
  await page.keyboard.type('ops');
  await page.keyboard.press('Enter');
  await expect(app(page).getByText('No pages match', { exact: true })).toBeVisible();
  await scopeTo(page, 'All pages');
  await expect(token).toHaveCount(0);
  expect(addressProjects(page)).toBe('');
});

test('a typed and a picked condition are one token inside the field at each width and theme', async ({
  page,
}) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width} ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await mount(page);
        const field = app(page).locator('.page-list-search-box .tmt-rich-input');
        const token = field.locator('[data-kind=project]');
        // Typed: project:design from the suggestions.
        await filterProject(page, 'design');
        const typed = await token.evaluate((node) => node.outerHTML);
        await scopeTo(page, 'All pages');
        await expect(token).toHaveCount(0);
        // Picked from Filter: the same element in the same place, and the menu reads it back.
        await scopeTo(page, 'design');
        expect(await token.evaluate((node) => node.outerHTML)).toBe(typed);
        await openFilter(page);
        await expect(menuProject(page, 'design')).toHaveAttribute('aria-checked', 'true');
        await page.getByRole('menuitemcheckbox', { name: 'To do', exact: true }).click();
        await openFilter(page);
        await page.getByRole('menuitemcheckbox', { name: 'In progress', exact: true }).click();
        await openFilter(page);
        await page.getByRole('menuitemcheckbox', { name: 'Include archived', exact: true }).click();
        // Fixed order, all inside the field; nothing sits outside it.
        await expect(field.locator('[data-kind]')).toHaveText([
          'project:design',
          'state:To do',
          'state:In progress',
          'Include archived',
        ]);
        const box = (await field.boundingBox())!;
        for (const chip of await field.locator('[data-kind]').all()) {
          const inner = (await chip.boundingBox())!;
          expect(inner.x).toBeGreaterThanOrEqual(box.x);
          expect(inner.x + inner.width).toBeLessThanOrEqual(box.x + box.width + 0.5);
        }
        const filter = app(page).getByRole('button', { name: 'Filter', exact: true });
        expect(Math.abs((await filter.boundingBox())!.y - box.y)).toBeLessThanOrEqual(1);
        // Focus from the keyboard lands after the tokens: typing goes on after them.
        await search(page).focus();
        await page.keyboard.type('draft');
        await expect(search(page)).toHaveText(/Include archived\s*draft$/);
        expect(
          await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth),
        ).toBe(true);
        await page.screenshot({
          path: await capturePath(`6049-tokens-${width}-${theme}.png`),
          clip: { x: 0, y: Math.max(0, box.y - 120), width, height: Math.min(420, 900) },
        });
      });
});

test('a key that comes right after a keyboard focus types after the conditions', async ({
  page,
}) => {
  await mount(page);
  await scopeTo(page, 'design');
  // On a busy page the first key comes before any timer that the focus started (#9550).
  await page.evaluate(() => {
    const later = window.setTimeout;
    window.setTimeout = ((run: TimerHandler, ms = 0, ...args: unknown[]) =>
      later(run, ms || 500, ...args)) as typeof window.setTimeout;
  });
  await search(page).focus();
  await page.keyboard.type('draft');
  await expect(search(page)).toHaveText(/project:design\s*draft$/);
  // The late timer leaves the caret where the typing has it.
  await page.waitForTimeout(600);
  await page.keyboard.type('s');
  await expect(search(page)).toHaveText(/project:design\s*drafts$/);
});

test('a picked project is not remembered; an older scope link or preference opens as the same token', async ({
  page,
}) => {
  await mount(page);
  await scopeTo(page, 'ops');
  expect(await storedScope(page)).toBeNull();
  await mount(page);
  await expect(scopeTrigger(page)).toBeVisible();
  await expect(titles(page)).toHaveCount(4);
  // A preference an older version stored is not applied.
  await mount(page, 'few', '/work/list', 'ops');
  await expect(titles(page)).toHaveCount(4);
  expect(new URL(page.url()).hash).not.toContain('scope');
  // An older link or shortcut with scope= opens as the project token.
  await mount(page, 'few', '/work/list?scope=ops');
  await expect(scopeTrigger(page, 'ops')).toBeVisible();
  await expect(titles(page)).toHaveText(['Delta ops']);
});

test('a scoped project with no page says so, and the scope names it', async ({ page }) => {
  await mount(page);
  await fromScopeMenu(page, 'New project…');
  const dialog = app(page).getByRole('dialog', { name: 'New project' });
  await dialog.getByRole('textbox', { name: 'Project name' }).fill('backlog');
  await dialog.getByRole('button', { name: 'Create project' }).click();
  await expect(dialog).toHaveCount(0);
  await scopeTo(page, 'backlog');
  await expect(scopeTrigger(page, 'backlog')).toBeVisible();
  await expect(app(page).getByText('No pages in backlog yet.')).toBeVisible();
});

test('a page opened from a scoped list has no project crumb, and Back returns to that list', async ({
  page,
}) => {
  await mount(page);
  await scopeTo(page, 'design');
  await rows(page).first().getByRole('link', { name: 'Alpha plan' }).click();
  // The bar names no project (Ben, 12-02): the page's own meta row shows its project chips.
  await expect(app(page).locator('.page-mobile-title h1')).toHaveText('Alpha plan');
  await expect(app(page).locator('.colab-crumb-group, .colab-path-project')).toHaveCount(0);
  await page.goBack();
  await expect(scopeTrigger(page, 'design')).toBeVisible();
  expect(addressProjects(page)).toBe('["design"]');
  await showAll(page);
  await expect(titles(page)).toHaveText(['Alpha plan', 'Beta review']);
  // From the unscoped list, or by a copied link, the page link stays clean.
  await scopeTo(page, 'All pages');
  await rows(page).first().getByRole('link', { name: 'Alpha plan' }).click();
  await expect(app(page).locator('.colab-crumb-group, .colab-path-project')).toHaveCount(0);
  expect(new URL(page.url()).search).toBe('');
});

test('the page menu adds and removes a project with one whole-set request each', async ({
  page,
}) => {
  await mount(page);
  const gamma = rows(page).filter({ hasText: 'Gamma notes' });
  await gamma.locator('.tmt-page-list-project-picker').click();
  const design = page.getByRole('menuitemcheckbox', { name: 'design' });
  await expect(design).toHaveAttribute('aria-checked', 'false');
  await design.click();
  await expect(
    gamma.locator('.tmt-page-list-project, .tmt-page-list-project-overflow'),
  ).toBeVisible();
  await expect(app(page).locator('.page-list-status[role="status"]')).toHaveText('Projects saved.');
  expect(await requests(page)).toEqual([
    {
      page: 'c0000003-1111-4111-8111-000000000001',
      changes: [{ pageId: 'c0000003-1111-4111-8111-000000000001', projects: ['design'] }],
    },
  ]);
  await page.getByRole('menuitemcheckbox', { name: 'design' }).click();
  await expect(
    gamma.locator('.tmt-page-list-project, .tmt-page-list-project-overflow'),
  ).toHaveCount(0);
  expect((await requests(page)).at(-1)!.changes[0].projects).toEqual([]);
});

test('a ninth project is refused before any request', async ({ page }) => {
  await mount(page);
  const alpha = rows(page).filter({ hasText: 'Alpha plan' });
  for (const name of ['a1', 'a2', 'a3', 'a4', 'a5', 'a6']) {
    await alpha.locator('.tmt-page-list-project-picker').click();
    await page.getByRole('menuitem', { name: 'New project…' }).click();
    await app(page).getByRole('textbox', { name: 'Project name' }).fill(name);
    await app(page).getByRole('checkbox', { name: 'Alpha plan', exact: true }).check();
    await app(page).getByRole('button', { name: 'Create project' }).click();
    await expect(app(page).getByRole('dialog')).toHaveCount(0);
  }
  expect((await requests(page)).length).toBe(6);
  await expect(alpha.locator('.tmt-page-list-project-picker')).toHaveAttribute(
    'title',
    /a1, a2, a3, a4, a5, a6, design, q4 plan/,
  );
  await expect(alpha.locator('.tmt-page-list-project, .tmt-page-list-project-overflow')).toHaveText(
    ['a1', '+7'],
  );
  await alpha.locator('.tmt-page-list-project-picker').click();
  await expect(page.getByRole('menuitem', { name: 'New project…' })).toBeDisabled();
  await expect(page.getByRole('menuitemcheckbox', { name: 'ops' })).toBeDisabled();
  expect((await requests(page)).length).toBe(6);
});

test('a new project needs only a name; ticked pages land in it in one request', async ({
  page,
}) => {
  await mount(page);
  await fromScopeMenu(page, 'New project…');
  const dialog = app(page).getByRole('dialog', { name: 'New project' });
  const create = dialog.getByRole('button', { name: 'Create project' });
  await expect(create).toBeEnabled();
  await expect(dialog).toContainText('Create an empty project, or select its first pages.');
  const name = dialog.getByRole('textbox', { name: 'Project name' });
  await create.click();
  await expect(name).toBeFocused();
  expect(await name.evaluate((input) => (input as HTMLInputElement).validity.valueMissing)).toBe(
    true,
  );
  expect(await requests(page)).toEqual([]);
  expect(await manageRequests(page)).toEqual([]);
  await name.fill(' bad');
  await expect(dialog).toContainText('Use single spaces inside the name');
  await name.fill('design');
  await create.click();
  await expect(dialog.getByRole('alert')).toHaveText('That project already exists.');
  await name.fill('fresh start');
  await expect(create).toBeEnabled();
  await dialog.getByRole('checkbox', { name: 'Beta review' }).check();
  await dialog.getByRole('checkbox', { name: 'Gamma notes' }).check();
  await create.click();
  await expect(dialog).toHaveCount(0);
  const sent = await requests(page);
  expect(sent).toHaveLength(1);
  expect(sent[0].page).toBe('c0000002-1111-4111-8111-000000000001');
  expect(sent[0].changes).toEqual([
    { pageId: 'c0000002-1111-4111-8111-000000000001', projects: ['design', 'fresh start'] },
    { pageId: 'c0000003-1111-4111-8111-000000000001', projects: ['fresh start'] },
  ]);
  expect(await manageRequests(page)).toEqual([]);
  await scopeTo(page, 'fresh start');
  await expect(titles(page)).toHaveCount(2);
});

test('a project with no page is one request, is listed everywhere, and takes pages later', async ({
  page,
}) => {
  await mount(page);
  await fromScopeMenu(page, 'New project…');
  const dialog = app(page).getByRole('dialog', { name: 'New project' });
  await dialog.getByRole('textbox', { name: 'Project name' }).fill('backlog');
  await page.evaluate(() => {
    window.__failManage = true;
  });
  await dialog.getByRole('button', { name: 'Create project' }).click();
  await expect(dialog.getByRole('alert')).toContainText('Projects were not saved');
  await dialog.getByRole('button', { name: 'Create project' }).click();
  await expect(dialog).toHaveCount(0);
  expect(await manageRequests(page)).toEqual([
    { action: 'create', name: 'backlog' },
    { action: 'create', name: 'backlog' },
  ]);
  expect(await requests(page)).toEqual([]);
  // No page is in it, so the search does not suggest it; the module menu, the page menu and the
  // manager list it.
  await search(page).click();
  await page.keyboard.type('project:back');
  await expect(page.getByRole('option')).toHaveCount(0);
  await page.keyboard.press('Escape');
  // The empty project remains selectable and contains no pages.
  await scopeTo(page, 'backlog');
  await expect(titles(page)).toHaveCount(0);
  await scopeTo(page, 'All pages');
  const gamma = app(page).locator('[data-page-id="c0000003-1111-4111-8111-000000000001"]');
  await gamma.locator('.tmt-page-list-project-picker').click();
  await page.getByRole('menuitemcheckbox', { name: 'backlog' }).click();
  await page.keyboard.press('Escape');
  await scopeTo(page, 'backlog');
  await expect(titles(page)).toHaveCount(1);
  expect((await requests(page)).at(-1)!.changes).toEqual([
    { pageId: 'c0000003-1111-4111-8111-000000000001', projects: ['backlog'] },
  ]);
});

test('a new project save in flight vetoes Cancel, Escape and Close, then closes its own opening once', async ({
  page,
}) => {
  await mount(page);
  const open = () => fromScopeMenu(page, 'New project…');
  await open();
  const dialog = app(page).getByRole('dialog', { name: 'New project' });
  await dialog.getByRole('textbox', { name: 'Project name' }).fill('held');
  await page.evaluate(() => {
    window.__holdManage = true;
  });
  await dialog.getByRole('button', { name: 'Create project' }).click();
  await expect.poll(() => page.evaluate(() => typeof window.__releaseManage)).toBe('function');
  await expect(dialog.getByRole('button', { name: 'Cancel' })).toBeDisabled();
  await page.keyboard.press('Escape');
  await dialog.getByRole('button', { name: 'Close New project' }).click();
  await expect(dialog).toBeVisible();
  await expect(dialog.getByRole('textbox', { name: 'Project name' })).toHaveValue('held');
  await page.evaluate(() => window.__releaseManage!());
  await expect(dialog).toHaveCount(0);
  expect(await manageRequests(page)).toEqual([{ action: 'create', name: 'held' }]);
  await open();
  await expect(dialog.getByRole('textbox', { name: 'Project name' })).toHaveValue('');
  await expect(dialog.getByRole('button', { name: 'Cancel' })).toBeEnabled();
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(dialog).toHaveCount(0);
});

test('rename is one request for every page in the project, archived included, and retries after a failure', async ({
  page,
}) => {
  await mount(page, 'bulk');
  await fromScopeMenu(page, 'All projects…');
  // Management replaces its drawer with a confirmation, then returns to the same owner.
  const dialog = app(page).getByRole('dialog');
  await expect(dialog).toContainText('old');
  await dialog.getByRole('button', { name: 'Rename old' }).click();
  await dialog.getByRole('textbox', { name: 'Project name' }).fill('current');
  // The count names every page, the archived one included.
  await expect(dialog).toContainText('Rename old to current on 131 pages (1 archived).');
  await page.evaluate(() => {
    window.__failManage = true;
  });
  await dialog.getByRole('button', { name: 'Rename', exact: true }).click();
  await expect(dialog.getByRole('alert')).toContainText('Projects were not saved');
  expect(await manageRequests(page)).toHaveLength(1);
  await dialog.getByRole('button', { name: 'Rename', exact: true }).click();
  await expect(dialog.getByRole('status')).toHaveText('Project updated.');
  expect(await manageRequests(page)).toEqual([
    { action: 'rename', name: 'old', to: 'current' },
    { action: 'rename', name: 'old', to: 'current' },
  ]);
  expect(await requests(page)).toEqual([]);
  await dialog.getByRole('button', { name: 'Close Manage projects' }).click();
  // The renamed project keeps every page in the project filter.
  await scopeTo(page, 'current');
  await expect(app(page).locator('[data-page-list-count]')).toHaveCount(0);
  await expect(app(page).getByRole('tab', { name: 'All, 99+', exact: true })).toBeVisible();
  // All 130 pages count in the grid; only the rows near the view are drawn (gui-smooth). The last
  // one is reached by scrolling and by the keyboard.
  const grid = app(page).locator('.page-list-table [role="grid"]');
  const last = app(page).locator('.page-list-table [role="row"][aria-rowindex="131"]');
  await expect(grid).toHaveAttribute('aria-rowcount', '131');
  const list = app(page).locator('[data-page-list]');
  await list.evaluate((node) => (node.scrollTop = node.scrollHeight));
  await expect(last).toBeInViewport();
  expect(await rows(page).count()).toBeLessThan(80);
  await list.evaluate((node) => (node.scrollTop = 0));
  await app(page).locator('.page-list-table [role="row"][aria-rowindex="2"]').focus();
  await page.keyboard.press('End');
  await expect(last).toBeFocused();
  await expect(last).toBeInViewport();
});

test('renaming onto an existing project says it merges', async ({ page }) => {
  await mount(page);
  await fromScopeMenu(page, 'All projects…');
  // Management replaces its drawer with a confirmation, then returns to the same owner.
  const dialog = app(page).getByRole('dialog');
  await dialog.getByRole('button', { name: 'Rename ops' }).click();
  await dialog.getByRole('textbox', { name: 'Project name' }).fill('design');
  await expect(dialog).toContainText(
    'A project named design already exists. Merge ops into design? 1 page moves; nothing is deleted.',
  );
  await expect(dialog.getByRole('button', { name: 'Rename', exact: true })).toHaveCount(0);
  await dialog.getByRole('button', { name: 'Merge', exact: true }).click();
  await expect(dialog.getByRole('status')).toHaveText('Project updated.');
  expect(await manageRequests(page)).toEqual([{ action: 'rename', name: 'ops', to: 'design' }]);
  await dialog.getByRole('button', { name: 'Close Manage projects' }).click();
  await scopeTo(page, 'design');
  await expect(titles(page)).toHaveCount(3);
  await openFilter(page);
  await expect(menuProject(page, 'ops')).toHaveCount(0);
  await page.keyboard.press('Escape');
});

test('delete removes the project in one request and keeps the pages', async ({ page }) => {
  await mount(page);
  await fromScopeMenu(page, 'All projects…');
  // Management replaces its drawer with a confirmation, then returns to the same owner.
  const dialog = app(page).getByRole('dialog');
  // The list shows the active pages (2 are in design); the dialog counts the archived one too.
  await expect(dialog.locator('.project-manage li').first()).toContainText(
    '2 active pages · 1 archived',
  );
  await expect(dialog.locator('.project-manage li').nth(1)).toContainText('ops');
  await dialog.getByRole('button', { name: 'Delete design' }).click();
  await expect(dialog).toContainText(
    'Delete the project design, now on 3 pages (1 archived). The pages stay.',
  );
  await dialog.getByRole('button', { name: 'Delete', exact: true }).click();
  await expect(dialog.getByRole('status')).toHaveText('Project updated.');
  await dialog.getByRole('button', { name: 'Close Manage projects' }).click();
  await expect(app(page).getByRole('button', { name: /^design/ })).toHaveCount(0);
  await expect(titles(page)).toHaveCount(4);
  expect(await manageRequests(page)).toEqual([{ action: 'delete', name: 'design' }]);
  expect(await requests(page)).toEqual([]);
});

test('the list v2 keeps one scroll axis and captures its states at each width and theme', async ({
  page,
}) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width}px ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await mount(page);
        await page.evaluate((theme) => {
          document.documentElement.dataset.theme = theme;
        }, theme);
        const flat = () =>
          page.evaluate(
            () => document.documentElement.scrollWidth <= document.documentElement.clientWidth,
          );
        await expect(titles(page)).toHaveCount(4);
        expect(await flat()).toBe(true);
        await reviewScreenshot(page, `2588-list-${width}-${theme}.png`);
        const beta = rows(page).filter({ hasText: 'Beta review' });
        await beta.hover();
        await reviewScreenshot(page, `3746-row-actions-${width}-${theme}.png`);
        await beta.getByRole('button', { name: 'More for Beta review' }).click();
        await expect(page.getByRole('menuitem', { name: 'Delete' })).toBeVisible();
        await reviewScreenshot(page, `3746-row-menu-${width}-${theme}.png`);
        await page.getByRole('menuitem', { name: 'Delete' }).click();
        const confirm = confirmDialog(page, 'Delete “Beta review”?');
        await expect(confirm).toBeVisible();
        expect(await flat()).toBe(true);
        await reviewScreenshot(page, `3746-delete-confirm-${width}-${theme}.png`);
        await confirm.getByRole('button', { name: 'Cancel' }).click();
        await scopeTo(page, 'design');
        await expect(titles(page)).toHaveText(['Alpha plan', 'Beta review']);
        expect(await flat()).toBe(true);
        await reviewScreenshot(page, `3747-scoped-list-${width}-${theme}.png`);
        await rows(page).first().getByRole('link', { name: 'Alpha plan' }).click();
        // The bar names no project (Ben, 12-02); the page's title row names the page.
        await expect(app(page).locator('.colab-crumb-group, .colab-path-project')).toHaveCount(0);
        await expect(app(page).locator('.page-mobile-title h1')).toHaveText('Alpha plan');
        expect(await flat()).toBe(true);
        await reviewScreenshot(page, `3747-page-crumb-${width}-${theme}.png`);
        await page.goBack();
        await showAll(page);
        await scopeTo(page, 'All pages');
        await expect(titles(page)).toHaveCount(4);
        await app(page)
          .getByRole('tab', { name: /Needs you, 1/ })
          .click();
        await expect(titles(page)).toHaveCount(1);
        expect(await flat()).toBe(true);
        await reviewScreenshot(page, `3647-needs-${width}-${theme}.png`);
        await showAll(page);
        await expect(titles(page)).toHaveCount(4);
        // The search keeps focus after Enter applies the token; a phone's field is narrow enough that
        // a click on it would land on the token, so typing goes on from the caret.
        await filterProject(page, 'design');
        await expect(search(page)).toBeFocused();
        await page.keyboard.type('by:');
        await expect(page.getByRole('option')).toHaveText(['Ada (1)', 'Studio agent (1)']);
        expect(await flat()).toBe(true);
        await reviewScreenshot(page, `2588-search-${width}-${theme}.png`);
        // Typed text after the token keeps the field's inset from its end edge: a word that would
        // reach the edge starts the next line.
        expect(
          await page.evaluate(() => {
            const text = document.activeElement!;
            const range = document.createRange();
            range.selectNodeContents(text);
            const end = Math.max(...[...range.getClientRects()].map((rect) => rect.right));
            return text.closest('.page-list-search-box')!.getBoundingClientRect().right - end;
          }),
        ).toBeGreaterThanOrEqual(12);
        await expect(page.getByRole('option')).toHaveText(['Ada (1)', 'Studio agent (1)']);
        expect(await flat()).toBe(true);
        await reviewScreenshot(page, `2588-search-by-${width}-${theme}.png`);
        await page.keyboard.press('Escape');
        await rows(page)
          .filter({ hasText: 'Alpha plan' })
          .locator('.tmt-page-list-project-picker')
          .click();
        await expect(page.getByRole('menuitemcheckbox', { name: 'design' })).toBeVisible();
        await reviewScreenshot(page, `2588-projects-menu-${width}-${theme}.png`);
        await page.keyboard.press('Escape');
        await fromScopeMenu(page, 'New project…');
        await app(page).getByRole('textbox', { name: 'Project name' }).fill('review');
        await reviewScreenshot(page, `2588-new-project-${width}-${theme}.png`);
        await page.keyboard.press('Escape');
        await app(page)
          .getByRole('tab', { name: /^Archived/ })
          .click();
        await expect(titles(page)).toHaveText(['Archived spec']);
        expect(await flat()).toBe(true);
        await reviewScreenshot(page, `3746-archived-tab-${width}-${theme}.png`);
        await app(page)
          .getByRole('tab', { name: /^All, \d+\+?$/ })
          .click();
        await reviewScreenshot(page, `3747-scope-menu-${width}-${theme}.png`);
        await fromScopeMenu(page, 'All projects…');
        await expect(app(page).getByRole('dialog', { name: 'Manage projects' })).toBeVisible();
        await reviewScreenshot(page, `2588-manage-${width}-${theme}.png`);
        // Renaming onto an existing project says the two merge.
        const manager = app(page).getByRole('dialog');
        await manager.getByRole('button', { name: 'Rename ops' }).click();
        await manager.getByRole('textbox', { name: 'Project name' }).fill('design');
        await expect(manager).toContainText('A project named design already exists.');
        await reviewScreenshot(page, `2588-merge-${width}-${theme}.png`);
      });
});

test('the bulk bar, its menu and its confirmation stay inside each width and theme', async ({
  page,
}) => {
  test.setTimeout(6 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390, 320])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width}px ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await mount(page);
        await page.evaluate((theme) => {
          document.documentElement.dataset.theme = theme;
        }, theme);
        const flat = () =>
          page.evaluate(
            () => document.documentElement.scrollWidth <= document.documentElement.clientWidth,
          );
        await selectRow(page, 'Alpha plan').check();
        await selectRow(page, 'Beta review').check();
        await expect(bulkBar(page).getByRole('status')).toHaveText('2 selected');
        expect(await flat()).toBe(true);
        await reviewScreenshot(page, `3746-bulk-bar-${width}-${theme}.png`);
        await bulkBar(page).getByRole('button', { name: 'Projects…' }).click();
        await expect(page.getByRole('menuitemcheckbox')).toHaveText(['design', 'ops', 'q4 plan']);
        await expect(page.getByRole('menuitem', { name: 'New project…' })).toBeVisible();
        expect(await flat()).toBe(true);
        await reviewScreenshot(page, `3746-bulk-menu-${width}-${theme}.png`);
        await page.keyboard.press('Escape');
        await bulkBar(page).getByRole('button', { name: 'More', exact: true }).click();
        await page.getByRole('menuitem', { name: 'Delete', exact: true }).click();
        const confirm = confirmDialog(page, 'Delete 2 pages?');
        await expect(confirm).toBeVisible();
        expect(await flat()).toBe(true);
        await reviewScreenshot(page, `3746-bulk-delete-${width}-${theme}.png`);
        await confirm.getByRole('button', { name: 'Cancel' }).click();
        await expect(bulkBar(page).getByRole('status')).toHaveText('2 selected');
      });
});

/**
 * Nothing on the page reaches past the viewport, and the filter rows stay inside their column. The
 * tab strip scrolls on its own at phone widths, so its tabs may lie past the edge while the strip
 * itself stays inside it.
 */
async function insideViewport(page: Page) {
  const report = await page.evaluate(() => {
    const width = document.documentElement.clientWidth;
    const column = document
      .querySelector('#list-fixture .page-stage-tabs [data-slot="tabs"]')!
      .getBoundingClientRect();
    const outside = [...document.querySelectorAll('#list-fixture *, [role="listbox"]')]
      // Tab strips (the list's views, the phone module menu) scroll inside; their tabs may pass the
      // edge.
      .filter(
        (node) =>
          !node.parentElement?.closest(
            '.tmt-ui-tab-list, .tmt-ui-module-menu, [data-slot="tabs-bar-scroller"]',
          ),
      )
      // Input contents and announcements are clipped by their owning visual container.
      .filter(
        (node) => !node.parentElement?.closest('.tmt-rich-input-text, .tmt-page-list-project'),
      )
      // Screen-reader announcements are deliberately clipped outside the visual layout.
      .filter((node) => !node.closest('.tmt-ui-visually-hidden'))
      .map((node) => ({ node, box: node.getBoundingClientRect() }))
      .filter(({ box }) => box.width > 0 && (box.right > width + 0.5 || box.left < -0.5))
      .map(({ node }) => `${node.tagName}.${(node as HTMLElement).className}`);
    const rows = [...document.querySelectorAll('#list-fixture .tmt-page-list-project-picker')]
      .map((button) => button.getBoundingClientRect())
      .filter((box) => box.right > column.right + 0.5 || box.left < column.left - 0.5).length;
    return { outside, rows, scroll: document.documentElement.scrollWidth - width };
  });
  expect(report).toEqual({ outside: [], rows: 0, scroll: 0 });
}

test('the search field, its tokens and the row projects stay inside each width and theme with the longest names', async ({
  page,
}) => {
  test.setTimeout(6 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390, 320])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width}px ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await mount(page, 'long');
        await page.evaluate((theme) => {
          document.documentElement.dataset.theme = theme;
        }, theme);
        await expect(titles(page)).toHaveCount(5);
        // The group keeps both full names accessible while its first visible pill truncates.
        const longGroup = rows(page)
          .filter({ hasText: 'Long names' })
          .locator('.tmt-page-list-project-picker');
        await expect(longGroup).toHaveAccessibleName(
          `Projects for Long names: ${'漢'.repeat(32)}, ${'W'.repeat(32)}`,
        );
        await expect(
          longGroup.locator('.tmt-page-list-project, .tmt-page-list-project-overflow'),
        ).toHaveText(['漢'.repeat(32), '+1']);
        await expect(
          longGroup.locator('.tmt-page-list-project, .tmt-page-list-project-overflow').first(),
        ).toBeVisible();
        await insideViewport(page);
        await search(page).click();
        for (const [typed, option] of [
          ['by:W', 'W'.repeat(120)],
          ['project:W', 'W'.repeat(32)],
          ['project:漢', '漢'.repeat(32)],
        ] as const) {
          await page.keyboard.type(typed);
          await expect(page.getByRole('option').filter({ hasText: option })).toBeVisible();
          await insideViewport(page);
          await page.keyboard.press('Enter');
        }
        await page.keyboard.type(` ${'z'.repeat(120)}`);
        await expect(app(page).locator('[data-kind=project]')).toHaveCount(2);
        await insideViewport(page);
        await reviewScreenshot(page, `3745-search-${width}-${theme}.png`);
      });
});

test('the project filter, its menu and a page opened from it stay inside each width and theme with the longest names', async ({
  page,
}) => {
  test.setTimeout(6 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390, 320])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width}px ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await mount(page, 'long');
        await page.evaluate((theme) => {
          document.documentElement.dataset.theme = theme;
        }, theme);
        const inside = () =>
          page.evaluate(() => {
            const viewport = document.documentElement.clientWidth;
            const current = document.querySelector(
              '#list-fixture .page-list-search-box [data-kind=project]',
            )!;
            const crumb = current.getBoundingClientRect();
            const rail = current.closest<HTMLElement>('.tmt-ui-rail');
            const bounds = rail?.getBoundingClientRect();
            return {
              scroll: document.documentElement.scrollWidth - viewport,
              crumbInside:
                crumb.left >= Math.max(0, bounds?.left ?? 0) - 0.5 &&
                crumb.right <= Math.min(viewport, bounds?.right ?? viewport) + 0.5,
              railOverflow: rail ? rail.scrollWidth - rail.clientWidth : 0,
            };
          });
        for (const long of ['W'.repeat(32), '漢'.repeat(32)]) {
          await openFilter(page);
          const row = menuProject(page, long);
          await expect(row).toBeVisible();
          if (long.startsWith('W'))
            await reviewScreenshot(page, `3747-scope-long-${width}-${theme}.png`);
          // A long project filter ellipsizes within the viewport.
          await row.scrollIntoViewIfNeeded();
          const box = await row.boundingBox();
          expect(box!.x + box!.width).toBeLessThanOrEqual(width + 0.5);
          await row.click();
          await expect(scopeTrigger(page, long)).toBeVisible();
          expect(await inside()).toEqual({ scroll: 0, crumbInside: true, railOverflow: 0 });
          await rows(page).first().getByRole('link', { name: 'Long names' }).click();
          // The bar names no project (Ben, 12-02), however long its name.
          await expect(app(page).locator('.colab-crumb-group, .colab-path-project')).toHaveCount(0);
          const pageTitle = app(page).locator('.page-mobile-title h1');
          await expect(pageTitle).toBeVisible();
          await expect(pageTitle).toHaveText('Long names');
          expect(
            await page.evaluate(
              () => document.documentElement.scrollWidth - document.documentElement.clientWidth,
            ),
          ).toBe(0);
          if (long.startsWith('W'))
            await reviewScreenshot(page, `3747-page-crumb-long-${width}-${theme}.png`);
          await page.goBack();
          await showAll(page);
          await expect(scopeTrigger(page, long)).toBeVisible();
          // Projects add up; the next name is checked on its own.
          await scopeTo(page, 'All pages');
        }
      });
});

test('restoring an Archived row confirms and returns it to the active list after verification', async ({
  page,
}) => {
  await mount(page);
  await app(page).getByRole('tab', { name: 'Archived, 1' }).click();
  const row = rows(page).filter({ hasText: 'Archived spec' });
  await row.getByRole('button', { name: 'Restore “Archived spec”', exact: true }).click();
  const dialog = confirmDialog(page, 'Restore “Archived spec”?');
  await expect(dialog).toContainText(
    'This page returns to your active list and can be edited again. Its expiry starts over from today.',
  );
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  expect(await operations(page)).toEqual([]);
  await row.getByRole('button', { name: 'More for Archived spec' }).click();
  await page.getByRole('menuitem', { name: 'Restore', exact: true }).click();
  await dialog.getByRole('button', { name: 'Restore page', exact: true }).click();
  await expect(dialog).toHaveCount(0);
  await expect(status(page)).toHaveText('Restored “Archived spec”.');
  expect(await operations(page)).toEqual([
    { operation: 'page.unarchive', pageId: 'c0000005-1111-4111-8111-000000000001' },
  ]);
  await expect(titles(page)).toHaveCount(0);
  await app(page)
    .getByRole('tab', { name: /^All, \d+\+?$/ })
    .click();
  await expect(titles(page)).toHaveCount(5);
  await expect(titles(page).filter({ hasText: 'Archived spec' })).toBeVisible();
});

test('restore confirmation stays readable at each width and theme', async ({ page }) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    for (const theme of ['light', 'dark'])
      await test.step(`${width} ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await mount(page);
        await page.evaluate((theme) => {
          document.documentElement.dataset.theme = theme;
        }, theme);
        await app(page).getByRole('tab', { name: 'Archived, 1' }).click();
        const row = rows(page).filter({ hasText: 'Archived spec' });
        await row.getByRole('button', { name: 'More for Archived spec' }).click();
        await page.getByRole('menuitem', { name: 'Restore', exact: true }).click();
        const dialog = confirmDialog(page, 'Restore “Archived spec”?');
        await expect(
          dialog.getByRole('button', { name: 'Restore page', exact: true }),
        ).toBeVisible();
        expect(await dialog.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(
          true,
        );
        await reviewScreenshot(page, `3833-restore-${width}-${theme}.png`);
        await dialog.getByRole('button', { name: 'Cancel', exact: true }).click();
        expect(await operations(page)).toEqual([]);
      });
});

test('every focusable in the shell list shows its one focus frame (#3998 tab walk)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  const problems: string[] = [];
  for (const scheme of ['light', 'dark'] as const) {
    await page.emulateMedia({ colorScheme: scheme });
    await mount(page, 'few');
    await expect(rows(page)).not.toHaveCount(0);
    const seen = new Set<string>();
    for (let step = 0; step < 80; step++) {
      await page.keyboard.press('Tab');
      const focus = await page.evaluate(() => {
        // Focus moves nothing: the control that just lost focus has the size it had with it.
        const store = window as unknown as { last?: { element: Element; size: string } };
        const box = (element: Element) => {
          const rect = element.getBoundingClientRect();
          return `${rect.width}x${rect.height}`;
        };
        const last = store.last;
        const moved =
          last && last.element.isConnected && box(last.element) !== last.size
            ? `${last.element.className} ${last.size} unfocused ${box(last.element)}`
            : '';
        const element = document.activeElement as HTMLElement | null;
        if (!element || element === document.body) return undefined;
        store.last = { element, size: box(element) };
        const style = getComputedStyle(element);
        const width = Number.parseFloat(style.outlineWidth);
        const outline = style.outlineStyle !== 'none' && width > 0;
        const wrong: string[] = moved ? [`a size change on focus (${moved})`] : [];
        if (style.outlineStyle === 'auto') wrong.push('a browser default ring');
        const primary = element.matches(
          '.tmt-ui-action[data-variant="primary"], [data-slot="button"][data-variant="default"]',
        );
        const offset = Number.parseFloat(style.outlineOffset);
        if (primary && (!outline || width !== 2 || offset !== 2))
          wrong.push('expected a 2px primary outline with 2px separation');
        if (!primary && outline && offset > -width)
          wrong.push(`an outline outside its border (offset ${style.outlineOffset})`);
        if (
          style.boxShadow !== 'none' &&
          style.boxShadow.split(/,(?![^(]*\))/).some((shadow) => !/inset/.test(shadow))
        )
          wrong.push('an outer glow');
        const name =
          element.getAttribute('aria-label') ?? element.textContent?.trim().slice(0, 24) ?? '';
        return { key: `${element.tagName.toLowerCase()}.${element.className} ${name}`, wrong };
      });
      if (!focus || seen.has(focus.key)) break;
      seen.add(focus.key);
      if (focus.wrong.length) problems.push(`${scheme} ${focus.key}: ${focus.wrong.join(', ')}`);
    }
    // The rail, the module menu, the header, the controls and the rows all take focus.
    expect(seen.size, scheme).toBeGreaterThan(15);
  }
  expect(problems).toEqual([]);
});

test('viewer project tags keep filtering without a picker or empty labelled list', async ({
  page,
}) => {
  await mount(page, 'unmanaged');
  const design = rows(page)
    .filter({ hasText: 'Beta review' })
    .getByRole('button', { name: 'design', exact: true });
  await expect(design).toHaveAttribute('aria-pressed', 'false');
  await expect(
    rows(page).filter({ hasText: 'Gamma notes' }).locator('ul[aria-label="Projects"]'),
  ).toHaveCount(0);
  await expect(app(page).locator('.tmt-page-list-project-picker')).toHaveCount(0);
  await design.click();
  await expect(titles(page)).toHaveText(['Alpha plan', 'Beta review']);
  await expect(design).toHaveAttribute('aria-pressed', 'true');
  expect(await requests(page)).toEqual([]);
});

test('a long creator is a whole fact in the row menu at each width and theme', async ({ page }) => {
  test.setTimeout(6 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390, 320])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width}px ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await mount(page, 'long');
        await page.evaluate((theme) => {
          document.documentElement.dataset.theme = theme;
        }, theme);
        const long = rows(page).filter({ hasText: 'Long names' });
        // The creator is looked up for one page, so it is in the row menu at every width (#7113).
        await expect(long.locator('[data-role=person]')).toHaveCount(0);
        await long.getByRole('button', { name: /^More for/ }).click();
        await expect(page.getByText(`Author: ${'W'.repeat(120)}`)).toBeVisible();
        await insideViewport(page);
        await reviewScreenshot(page, `5144-author-${width}-${theme}.png`);
        await page.keyboard.press('Escape');
      });
});

test('Latin and CJK project names fit in Work List chrome and New page stays in view at each width and theme', async ({
  page,
}) => {
  test.setTimeout(12 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390, 320])
    for (const theme of ['light', 'dark'] as const)
      for (const [kind, name] of [
        ['Latin', 'W'.repeat(32)],
        ['CJK', '漢'.repeat(32)],
      ] as const)
        await test.step(`${kind} ${width}px ${theme}`, async () => {
          await page.setViewportSize({ width, height: 900 });
          await page.emulateMedia({ colorScheme: theme });
          await mount(page, 'long');
          await page.evaluate((theme) => {
            document.documentElement.dataset.theme = theme;
          }, theme);
          await openFilter(page);
          const entry = menuProject(page, name);
          await entry.scrollIntoViewIfNeeded();
          await entry.click();
          // Work List is a top view: no top-bar crumb (#7113); the removable filter names the scope.
          await expect(app(page).locator('.tmt-ui-topbar-title-current')).toHaveCount(0);
          await expect(app(page).locator('.tmt-ui-topbar-title')).not.toContainText(name);
          await expect(app(page).locator('.colab-catalog-title')).toHaveText('Work');
          await expect(
            app(page).getByRole('button', { name: `Remove project filter ${name}`, exact: true }),
          ).toBeVisible();
          const create = app(page)
            .locator('.page-list-create')
            .getByRole('button', { name: 'New page' });
          await expect(create).toBeVisible();
          const bar = await page.evaluate(() => {
            const button = document.querySelector(
              '#list-fixture .page-list-create button',
            ) as HTMLElement;
            const action = button.getBoundingClientRect();
            return {
              actionInside:
                action.left >= 0 && action.right <= document.documentElement.clientWidth,
            };
          });
          expect(bar).toMatchObject({ actionInside: true });
          await insideViewport(page);
          await reviewScreenshot(page, `5144-heading-${kind}-${width}-${theme}.png`);
        });
});

test('Work heading actions and catalog controls fit without overflow at each width and theme', async ({
  page,
}) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [390, 1440])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width}px ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await mount(page, 'bulk');
        await filterProject(page, 'old');
        await search(page).blur();
        await expect(app(page).locator('.page-list-hero')).toHaveCount(0);
        const header = app(page).locator('.colab-catalog-head');
        const stage = app(page).locator('.tmt-page-list-tabs-row');
        const tabs = stage.getByRole('tablist');
        const actions = header.locator('.work-landing-actions');
        const catalogActions = app(page).locator('.page-list-actions');
        await expect(
          catalogActions.getByRole('button', { name: 'Save as shortcut', exact: true }),
        ).toBeVisible();
        await expect(actions.getByRole('button', { name: 'New page', exact: true })).toBeVisible();
        const saveEdge = await catalogActions
          .getByRole('button', { name: 'Save as shortcut', exact: true })
          .evaluate((node) => getComputedStyle(node).borderTopColor);
        await expect(app(page).getByRole('button', { name: 'Filter', exact: true })).toHaveCSS(
          'border-top-color',
          saveEdge,
        );
        await expect(tabs.getByRole('tab').first()).toContainText('99+');
        const geometry = await header.evaluate((node) => {
          const box = node.getBoundingClientRect();
          const title = node.querySelector('h1')!.getBoundingClientRect();
          const actions = node.querySelector('.work-landing-actions')!.getBoundingClientRect();
          return {
            titleCenter: (title.top + title.bottom) / 2,
            titleRight: title.right,
            titleBottom: title.bottom,
            actionCenter: (actions.top + actions.bottom) / 2,
            actionLeft: actions.left,
            actionTop: actions.top,
            actionRight: actions.right,
            actionBottom: actions.bottom,
            top: box.top,
            bottom: box.bottom,
            left: box.left,
            right: box.right,
            viewport: document.documentElement.clientWidth,
          };
        });
        expect(
          geometry.titleRight <= geometry.actionLeft || geometry.titleBottom <= geometry.actionTop,
        ).toBe(true);
        expect(geometry.actionLeft).toBeGreaterThanOrEqual(geometry.left);
        expect(geometry.actionTop).toBeGreaterThanOrEqual(geometry.top);
        expect(geometry.actionRight).toBeLessThanOrEqual(geometry.right);
        expect(geometry.actionBottom).toBeLessThanOrEqual(geometry.bottom);
        expect(Math.abs(geometry.titleCenter - geometry.actionCenter)).toBeLessThanOrEqual(1);
        expect(Math.abs(geometry.right - geometry.actionRight)).toBeLessThanOrEqual(1);
        const stageBox = (await stage.boundingBox())!;
        expect(stageBox.y).toBeGreaterThan(geometry.bottom);
        expect(stageBox.x).toBeGreaterThanOrEqual(geometry.left);
        expect(stageBox.x + stageBox.width).toBeLessThanOrEqual(geometry.right);
        const saveBox = await catalogActions
          .getByRole('button', { name: 'Save as shortcut', exact: true })
          .boundingBox();
        const createBox = await actions.getByRole('button', { name: 'New page' }).boundingBox();
        expect(saveBox).not.toBeNull();
        expect(createBox).not.toBeNull();
        const searchBox = (await actions
          .getByRole('button', { name: 'Search pages', exact: true })
          .boundingBox())!;
        expect(createBox!.x - (searchBox.x + searchBox.width)).toBe(8);
        expect(saveBox!.x).toBeGreaterThanOrEqual(geometry.left);
        expect(saveBox!.x + saveBox!.width).toBeLessThanOrEqual(geometry.right);
        expect(saveBox!.y).toBeGreaterThan(geometry.bottom);
        expect(geometry.left).toBeGreaterThanOrEqual(0);
        expect(geometry.right).toBeLessThanOrEqual(geometry.viewport);
        await insideViewport(page);
        const name = `5860-list-stage-actions-${width}-${theme}.png`;
        const image = await page.screenshot({ path: await capturePath(name) });
        await test.info().attach(name, { body: image, contentType: 'image/png' });
        // Moving the controls keeps their existing actions and focus return.
        await actions.getByRole('button', { name: 'New page', exact: true }).click();
        await expect(
          app(page).getByRole('dialog', { name: 'New page', exact: true }),
        ).toBeVisible();
        await page.keyboard.press('Escape');
        await expect(actions.getByRole('button', { name: 'New page', exact: true })).toBeFocused();
      });
});

test('a project prefix is a design-system field that names its rule (#6688)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, 'work-order');
  await fromScopeMenu(page, 'All projects…');
  const dialog = app(page).getByRole('dialog', { name: 'Manage projects' });
  // An issued prefix is read-only and says why; it has no Save.
  const fixed = dialog.locator('li', { hasText: 'Colab' }).getByRole('textbox', {
    name: 'Work number prefix',
  });
  await expect(fixed).toHaveAttribute('readonly', '');
  await expect(fixed).toHaveAccessibleDescription(
    'This prefix is fixed because a work number has been issued.',
  );
  await expect(dialog.getByRole('button', { name: 'Save prefix for Colab' })).toHaveCount(0);
  // Every project shows its prefix; the help reads at the label's size, not the body's.
  await expect(dialog.getByRole('textbox', { name: 'Work number prefix' })).toHaveCount(4);
  const size = (selector: string) =>
    dialog
      .locator('li', { hasText: 'Colab' })
      .locator(selector)
      .evaluate((node) => getComputedStyle(node).fontSize);
  expect(await size('.tmt-ui-field-description')).toBe(await size('.tmt-ui-field-label'));
  const card = dialog.locator('li', { hasText: 'Design' });
  const field = card.getByRole('textbox', { name: 'Work number prefix' });
  const save = card.getByRole('button', { name: 'Save prefix for Design' });
  // The field and Save take the design system's control look, not the browser's.
  await expect(field).toHaveClass(/tmt-ui-field-control/);
  await expect(save).toHaveClass(/tmt-ui-action/);
  // A value that breaks the rule names it under the field; nothing is sent.
  await field.fill('bad1');
  await expect(field).toHaveValue('BAD1');
  await expect(field).toHaveAttribute('aria-invalid', 'true');
  await expect(field).toHaveAccessibleDescription('Use 1 to 6 capital letters, A to Z.');
  await save.click();
  expect(await manageRequests(page)).toEqual([]);
  await field.fill('dsgn');
  await expect(field).not.toHaveAttribute('aria-invalid', 'true');
  await save.click();
  await expect(dialog.getByRole('status')).toHaveText('Project updated.');
  expect(await manageRequests(page)).toEqual([
    { action: 'prefix', name: 'Design', prefix: 'DSGN' },
  ]);
});

test('a row checkbox shows on hover or focus, and on every row once one is chosen', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page);
  const opacity = (title: string) =>
    selectRow(page, title).evaluate((node) => getComputedStyle(node).opacity);
  // At rest the boxes keep their column but are not drawn (#7113).
  await page.mouse.move(0, 0);
  expect(await opacity('Gamma notes')).toBe('0');
  await rows(page).filter({ hasText: 'Gamma notes' }).hover();
  expect(await opacity('Gamma notes')).toBe('1');
  expect(await opacity('Beta review')).toBe('0');
  // Keyboard: the focused row shows its box, and Space chooses it.
  await page.mouse.move(0, 0);
  await rows(page).filter({ hasText: 'Beta review' }).focus();
  expect(await opacity('Beta review')).toBe('1');
  await page.keyboard.press(' ');
  await expect(selectRow(page, 'Beta review')).toBeChecked();
  await rows(page).filter({ hasText: 'Beta review' }).blur();
  for (const title of ['Gamma notes', 'Beta review', 'Alpha plan'])
    expect(await opacity(title)).toBe('1');
});

// The checkbox has no column of its own (#7113): the page icon starts at the card's padding, the
// checkbox sits over it, and the icon steps aside only while the checkbox shows.
test("a row's checkbox takes the page icon's place at each width", async ({ page }) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const width of [1440, 390])
    await test.step(`${width}px`, async () => {
      await page.setViewportSize({ width, height: 900 });
      await mount(page);
      await page.mouse.move(0, 0);
      const row = rows(page).filter({ hasText: 'Gamma notes' });
      const place = () =>
        row.evaluate((node) => {
          const primary = node.querySelector<HTMLElement>("[data-role='primary']")!;
          const lead = primary.querySelector<HTMLElement>('.tmt-data-table-lead')!;
          const box = node.querySelector<HTMLElement>(
            "[data-role='select'] [data-slot='checkbox']",
          )!;
          const start = node.getBoundingClientRect().left;
          const icon = lead.getBoundingClientRect();
          const check = box.getBoundingClientRect();
          return {
            iconStart: Math.round(icon.left - start),
            pad: Math.round(parseFloat(getComputedStyle(primary).paddingInlineStart)),
            over: check.left >= icon.left - 1 && check.right <= icon.right + 1,
            icon: getComputedStyle(lead).visibility,
          };
        });
      const rest = await place();
      expect(rest.iconStart).toBe(rest.pad);
      expect(rest.over).toBe(true);
      expect(rest.icon).toBe('visible');
      await row.hover();
      expect((await place()).icon).toBe('hidden');
    });
});

test('a phone card leaves out a value with nothing to report', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 900 });
  await mount(page);
  // Nothing waits on Gamma notes: its Needs you dash is not on the meta line.
  const gamma = rows(page).filter({ hasText: 'Gamma notes' });
  await expect(gamma.getByText('Nothing waiting on you')).toHaveCount(1);
  await expect(gamma.getByText('Nothing waiting on you')).toBeHidden();
  await expect(
    rows(page).filter({ hasText: 'Alpha plan' }).locator('.tmt-page-list-waiting'),
  ).toBeVisible();
});
