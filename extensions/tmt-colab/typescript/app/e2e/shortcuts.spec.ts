import { reviewScreenshot } from './captures.js';
import { expect, test, type Page } from '@playwright/test';
import { backToPageList, openModuleNavigation, workTabs } from '../test/home-list.js';

/** A wide screen's module rows are in the menu the pill floats (#6997); a phone's are in its drawer,
 * which a case opens itself. A dialog or a pick closes the floated menu, so a case opens it again. */
const openWideMenu = async (page: Page) => {
  if ((page.viewportSize()?.width ?? 1440) > 900) await openModuleNavigation(page);
};
test.use({ actionTimeout: 5000 });
/** The list's own controls sit under the open menu's scrim, which takes presses: Escape closes the
 * menu before a case presses one (#7026). */
async function closeMenu(page: Page) {
  const pill = page
    .locator('#list-fixture')
    .getByRole('button', { name: /^tmt · / })
    .locator('visible=true')
    .first();
  if ((await pill.getAttribute('aria-expanded')) !== 'true') return;
  await page.keyboard.press('Escape');
  await expect(pill).toHaveAttribute('aria-expanded', 'false');
}
/** Pages of tests whose cases run as steps, each case with one mount. */
const stepped = new WeakSet<Page>();
/** Automatic pins by default: only explicit pins become shortcuts, so the record starts empty. */
async function mount(
  page: Page,
  size: 'stages' | 'work' = 'stages',
  pinned: 'automatic' | string[] = 'automatic',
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
    async ({ size, pinned }) => {
      const path = '/test/page-list-browser.tsx';
      await (await import(path)).mountPageList(size, '/work/list', pinned);
    },
    { size, pinned },
  );
  await openWideMenu(page);
}
const record = (page: Page) =>
  page.evaluate(async () => {
    const path = '/test/page-list-browser.tsx';
    const { pageListSpace } = await import(path);
    return JSON.parse(localStorage.getItem(`tmt-colab-shortcuts-v1:${pageListSpace}`) ?? 'null');
  });
/** The sidebar group owns the Manage entry point. */
const rail = (page: Page) => page.locator('#list-fixture nav.tmt-ui-rail');
const manageShortcuts = (page: Page) =>
  rail(page).getByRole('button', { name: 'Manage', exact: true });
const railShortcuts = (page: Page) => rail(page).locator('a[data-id^="shortcut:"]');
/** Where focus returns when Manage's dialog closes: Manage's command closed the menu, so the bar's
 * pill that opens it (#7026). */
const menuOpener = (page: Page) =>
  page
    .locator('#list-fixture')
    .getByRole('button', { name: /^tmt · / })
    .locator('visible=true');
const selected = (page: Page) => rail(page).locator('[aria-current="page"]');
test('shortcut read failure offers retry inside the rail', async ({ page }) => {
  await page.addInitScript(() => {
    const original = Storage.prototype.getItem;
    Storage.prototype.getItem = function (key) {
      if (key.startsWith('tmt-colab-shortcuts-v1:') && !sessionStorage.getItem('shortcut-retry'))
        throw new Error('unavailable');
      return original.call(this, key);
    };
  });
  await mount(page);
  const alert = rail(page).getByRole('alert');
  await expect(alert).toContainText('could not be read');
  await page.evaluate(() => sessionStorage.setItem('shortcut-retry', 'yes'));
  await alert.getByRole('button', { name: 'Retry', exact: true }).click();
  await expect(alert).toHaveCount(0);
});
test('read-only shortcuts retain a disabled Manage control with an explanation', async ({
  page,
}) => {
  await page.goto('/');
  await page.evaluate(async () => {
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList('unmanaged', '/work/list', 'automatic');
  });
  await openWideMenu(page);
  const manage = manageShortcuts(page);
  await expect(manage).toBeDisabled();
  await expect(manage).toHaveAttribute('title', 'Read-only access');
});
for (const width of [390, 1440])
  for (const theme of ['light', 'dark'] as const)
    for (const state of ['read-only', 'read-error'] as const)
      test(`side-menu ${state} capture ${width} ${theme}`, async ({ page }) => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await page.addInitScript(
          ({ theme, state }) => {
            document.addEventListener(
              'DOMContentLoaded',
              () => {
                document.documentElement.dataset.theme = theme;
              },
              { once: true },
            );
            if (state === 'read-error') {
              const read = Storage.prototype.getItem;
              Storage.prototype.getItem = function (key) {
                if (key.startsWith('tmt-colab-shortcuts-v1:')) throw new Error('unavailable');
                return read.call(this, key);
              };
            }
          },
          { theme, state },
        );
        await page.goto('/');
        await page.evaluate(async (state) => {
          const path = '/test/page-list-browser.tsx';
          await (
            await import(path)
          ).mountPageList(state === 'read-only' ? 'unmanaged' : 'work', '/work/list', 'automatic');
        }, state);
        await openWideMenu(page);
        if (width === 390) await page.getByRole('button', { name: /^tmt · / }).click();
        if (state === 'read-only') await expect(manageShortcuts(page)).toBeDisabled();
        else await expect(rail(page).getByRole('alert')).toContainText('could not be read');
        await reviewScreenshot(page, `menu-${state}-${width}-${theme}.png`);
      });

test('side-menu empty and dashboards capture at each width and theme', async ({ page }) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [390, 1440])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width} ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await mount(page);
        await page.evaluate((theme) => {
          document.documentElement.dataset.theme = theme;
        }, theme);
        if (width === 390) await page.getByRole('button', { name: /^tmt · / }).click();
        await expect(railShortcuts(page)).toHaveCount(0);
        await expect(rail(page)).not.toContainText('Dashboards');
        await reviewScreenshot(page, `menu-rail-empty-${width}-${theme}.png`);
        await page.evaluate(async () => {
          const path = '/test/page-list-browser.tsx';
          await (await import(path)).mountPageList('shells', '/work/list', 'automatic');
        });
        await openWideMenu(page);
        if (width === 390) await page.getByRole('button', { name: /^tmt · / }).click();
        await expect(rail(page).locator('.tmt-ui-rail-sub-group > span')).toHaveText([
          'Shortcuts',
          'Dashboards',
        ]);
        const dashboard = rail(page).getByRole('link', { name: 'Reading shell' });
        await expect(dashboard).toBeVisible();
        await expect(dashboard.locator('svg rect')).toHaveCount(4);
        await reviewScreenshot(page, `menu-dashboards-${width}-${theme}.png`);
      });
});

test('a long shortcut name stays within its button beside Edit and Delete', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mount(page);
  await closeMenu(page);
  const name = 'Planning-'.padEnd(80, 'W');
  const bookmark = page.getByRole('button', { name: 'Save as shortcut', exact: true });
  const row = page.locator('#list-fixture .page-list-table [data-page-id]').first();
  await expect(row).toBeVisible();
  const first = await row.boundingBox();
  const button = await bookmark.boundingBox();
  expect(first!.y - (button!.y + button!.height)).toBeGreaterThanOrEqual(8);
  await bookmark.click();
  const save = page.getByRole('dialog', { name: 'Save as shortcut' });
  await save.getByRole('textbox', { name: 'Name' }).fill(name);
  await save.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(save).toBeHidden();
  await page.getByRole('button', { name: /^tmt · / }).click();
  await manageShortcuts(page).click();
  const item = page
    .getByRole('dialog', { name: 'Manage shortcuts' })
    .getByRole('button', { name, exact: true });
  await expect(item).toBeVisible();
  expect(await item.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
});

test('shortcut actions live in Manage and the editor returns to its opener', async ({ page }) => {
  await mount(page);
  const opener = page.getByRole('button', { name: 'Save as shortcut', exact: true });
  await closeMenu(page);
  await opener.click();
  const save = page.getByRole('dialog', { name: 'Save as shortcut', exact: true });
  await page.keyboard.press('Escape');
  await expect(opener).toBeFocused();
  await opener.click();
  await save.getByRole('button', { name: 'Cancel', exact: true }).click();
  await expect(opener).toBeFocused();
  await opener.click();
  await save.getByRole('textbox', { name: 'Name', exact: true }).fill('Design');
  await save.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(
    rail(page).getByRole('button', { name: 'Edit Design', exact: true, includeHidden: true }),
  ).toHaveCount(0);
  await expect(
    rail(page).getByRole('button', { name: 'Delete Design', exact: true, includeHidden: true }),
  ).toHaveCount(0);
  await openWideMenu(page);
  await manageShortcuts(page).click();
  const dialog = page.getByRole('dialog', { name: 'Manage shortcuts', exact: true });
  await expect(dialog.getByRole('button', { name: 'Edit Design', exact: true })).toBeVisible();
  await expect(dialog.getByRole('button', { name: 'Delete Design', exact: true })).toBeVisible();
  for (let index = 0; index < 12; index++) {
    await page.keyboard.press('Tab');
    expect(await dialog.evaluate((node) => node.contains(document.activeElement))).toBe(true);
  }
  await dialog
    .getByRole('button', { name: 'Delete Design', exact: true })
    .evaluate((button) => (button as HTMLButtonElement).click());
  await expect(dialog.getByRole('button', { name: 'Design', exact: true })).toBeVisible();
  expect((await record(page)).items.map((item: { name: string }) => item.name)).toEqual(['Design']);
  await dialog.getByRole('button', { name: 'Edit Design', exact: true }).click();
  await dialog.getByRole('button', { name: 'Back to shortcuts' }).click();
  await expect(dialog.getByRole('button', { name: 'Edit Design', exact: true })).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(dialog).not.toBeVisible();
  await expect(menuOpener(page)).toBeFocused();
});
test('Save current filters, edit the shortcut, retain drafts on failed storage and keep owner writes untouched', async ({
  page,
}) => {
  await mount(page);
  await closeMenu(page);
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await page.getByRole('menuitemcheckbox', { name: 'Include archived', exact: true }).click();
  await closeMenu(page);
  await page.getByRole('button', { name: 'Save as shortcut', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Save as shortcut', exact: true });
  await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill('My work');
  await dialog.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(dialog).not.toBeVisible();
  const shortcutRow = page.locator('.page-list-shortcut-chip');
  await expect(
    shortcutRow.getByRole('button', { name: 'Remove shortcut My work', exact: true }),
  ).toBeVisible();
  await expect(page.locator('#list-fixture .tmt-ui-topbar')).not.toContainText('My work');
  await expect(page.locator('#list-fixture .page-list-search-box')).toContainText(
    'Include archived',
  );
  await expect(
    shortcutRow
      .getByRole('button', { name: 'Edit shortcut', exact: true })
      .locator('svg.lucide-pencil'),
  ).toBeVisible();
  await page.getByRole('button', { name: 'Edit shortcut', exact: true }).click();
  const edit = page.getByRole('dialog', { name: 'Edit shortcut', exact: true });
  await expect(edit.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue('My work');
  await edit.getByRole('textbox', { name: 'Name', exact: true }).fill('Retained draft');
  await page.evaluate(() => {
    Storage.prototype.setItem = () => {
      throw new Error('quota');
    };
  });
  await edit.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(edit.getByRole('alert')).toContainText('could not');
  await expect(edit.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue(
    'Retained draft',
  );
  await edit.getByRole('button', { name: 'Cancel', exact: true }).click();
  expect(
    await page.evaluate(() => [
      window.__projectManage,
      window.__projectRequests,
      window.__pageOperations,
    ]),
  ).toEqual([[], [], []]);
});
test('Manage creates and reorders explicit shortcuts and the side menu follows its order', async ({
  page,
}) => {
  await mount(page);
  await page.evaluate(async () => {
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList('stages', '/work/list?scope=design', 'automatic');
  });
  await openWideMenu(page);
  await closeMenu(page);
  await page.getByRole('button', { name: 'Save as shortcut', exact: true }).click();
  const save = page.getByRole('dialog', { name: 'Save as shortcut', exact: true });
  await save.getByRole('textbox', { name: 'Name', exact: true }).fill('Design');
  await save.getByRole('button', { name: 'Save', exact: true }).click();
  await openWideMenu(page);
  await manageShortcuts(page).click();
  const dialog = page.getByRole('dialog', { name: 'Manage shortcuts', exact: true });
  await expect(dialog.getByRole('button', { name: 'Design', exact: true })).toBeVisible();
  await dialog.getByRole('button', { name: 'Edit Design', exact: true }).click();
  await expect(dialog.getByRole('button', { name: 'design', exact: true })).toHaveAttribute(
    'aria-pressed',
    'true',
  );
  await dialog.getByRole('button', { name: 'Back to shortcuts' }).click();
  await dialog.getByRole('button', { name: 'New shortcut', exact: true }).click();
  await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill('Everything');
  await dialog.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(dialog.getByRole('button', { name: 'Everything', exact: true })).toBeVisible();
  await expect(dialog.getByRole('button', { name: 'Everything', exact: true })).toHaveAttribute(
    'aria-keyshortcuts',
    'Alt+ArrowUp Alt+ArrowDown',
  );
  await dialog.getByRole('button', { name: 'Everything', exact: true }).press('Alt+ArrowUp');
  await expect(dialog.locator('.tmt-ui-manage-list > li').first()).toContainText('Everything');
  await dialog
    .locator('.tmt-ui-manage-list > li')
    .nth(1)
    .dragTo(dialog.locator('.tmt-ui-manage-list > li').first());
  await expect(dialog.locator('.tmt-ui-manage-list > li').first()).toContainText('Design');
  await dialog.getByRole('button', { name: 'Close Manage shortcuts', exact: true }).click();
  await expect(railShortcuts(page).locator('.tmt-ui-module-menu-label')).toHaveText([
    'Design',
    'Everything',
  ]);
  await expect(rail(page).locator('a[data-id^="project:"]')).toHaveCount(0);
});

test('saved shortcuts survive remount, propagate same-page changes and keep legacy pins untouched', async ({
  page,
}) => {
  await mount(page);
  await closeMenu(page);
  await page.getByRole('button', { name: 'Save as shortcut', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Save as shortcut', exact: true });
  await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill('Persistent');
  await dialog.getByRole('button', { name: 'Save', exact: true }).click();
  await mount(page);
  await openWideMenu(page);
  await manageShortcuts(page).click();
  const manage = page.getByRole('dialog', { name: 'Manage shortcuts', exact: true });
  await expect(manage.getByRole('button', { name: 'Persistent', exact: true })).toBeVisible();
  await page.evaluate(async () => {
    const path = '/src/shortcut-store.ts';
    const { ShortcutStore } = await import(path);
    new ShortcutStore((await import('/test/page-list-browser.tsx' as string)).pageListSpace).save({
      name: 'Another tab',
      search: {},
    });
  });
  await expect(manage.getByRole('button', { name: 'Another tab', exact: true })).toBeVisible();
  expect(await page.evaluate(() => window.__projectManage)).toEqual([]);
});
test('shortcut surfaces at each width and theme', async ({ page }) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [390, 1440])
    for (const theme of ['light', 'dark'] as const) {
      await test.step(`${width} ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await mount(page);
        await page.evaluate((theme) => {
          document.documentElement.dataset.theme = theme;
        }, theme);
        await expect(
          page.getByRole('button', { name: 'Save as shortcut', exact: true }),
        ).toBeVisible();
        await page.mouse.move(width - 1, 899);
        await reviewScreenshot(page, `shortcuts-hero-${width}-${theme}.png`);
        await closeMenu(page);
        await page.getByRole('button', { name: 'Save as shortcut', exact: true }).click();
        const save = page.getByRole('dialog', { name: 'Save as shortcut', exact: true });
        await save.getByRole('textbox', { name: 'Name', exact: true }).fill('Design reviews');
        await expect(save).toBeVisible();
        await page.mouse.move(width - 1, 899);
        await reviewScreenshot(page, `shortcuts-save-${width}-${theme}.png`);
        await save.getByRole('button', { name: 'Save', exact: true }).click();
        if (width === 390) await page.getByRole('button', { name: /^tmt · / }).click();
        await openWideMenu(page);
        await manageShortcuts(page).click();
        const manage = page.getByRole('dialog', { name: 'Manage shortcuts', exact: true });
        await manage.getByRole('button', { name: 'Design reviews', exact: true }).click();
        await expect(manage.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue(
          'Design reviews',
        );
        await page.mouse.move(width - 1, 899);
        await reviewScreenshot(page, `shortcuts-manage-${width}-${theme}.png`);
        expect(await manage.evaluate((element) => element.scrollWidth <= element.clientWidth)).toBe(
          true,
        );
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(
          true,
        );
        await manage.getByRole('button', { name: 'Back to shortcuts' }).click();
        await manage.getByRole('button', { name: 'Done', exact: true }).click();
        if (width === 390)
          await expect(page.getByRole('button', { name: /^tmt · / })).toBeFocused();
        else await expect(menuOpener(page)).toBeFocused();
      });
    }
});

test('Clear filters also clears manual state and include archived', async ({ page }) => {
  await mount(page);
  await closeMenu(page);
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await page.getByRole('menuitemcheckbox', { name: 'To do', exact: true }).click();
  await closeMenu(page);
  await page.getByRole('button', { name: 'Filter', exact: true }).click();
  await page.getByRole('menuitemcheckbox', { name: 'Include archived', exact: true }).click();
  await page.getByRole('button', { name: 'Clear filters', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Remove To do' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Remove Include archived' })).toHaveCount(0);
});

test('another tab receives storage updates; a separate browser profile has no saved shortcut', async ({
  page,
  browser,
}) => {
  await mount(page);
  await openWideMenu(page);
  await manageShortcuts(page).click();
  const peer = await page.context().newPage();
  await peer.goto('/');
  await peer.evaluate(async () => {
    const path = '/src/shortcut-store.ts';
    const { ShortcutStore } = await import(path);
    new ShortcutStore((await import('/test/page-list-browser.tsx' as string)).pageListSpace).save({
      name: 'From other tab',
      search: { needs: true },
    });
  });
  await expect(
    page
      .getByRole('dialog', { name: 'Manage shortcuts', exact: true })
      .getByRole('button', { name: 'From other tab', exact: true }),
  ).toBeVisible();
  await peer.close();
  const isolated = await browser.newContext();
  try {
    const fresh = await isolated.newPage();
    await mount(fresh);
    await manageShortcuts(fresh).click();
    await expect(fresh.getByRole('button', { name: 'From other tab', exact: true })).toHaveCount(0);
  } finally {
    await isolated.close();
  }
});

test('sticky chrome never transfers shortcut focus into New page', async ({ page }) => {
  await mount(page, 'work');
  const home = page.locator('#list-fixture [data-page-list]');
  const save = home.getByRole('button', { name: 'Save as shortcut', exact: true });
  await save.focus();
  await home.evaluate((node) => {
    node.scrollTop = 520;
  });
  await expect(home).toHaveAttribute('data-compact', '');
  await expect(save).toBeFocused();
  await home.evaluate((node) => {
    node.scrollTop = 0;
  });
  await expect(home).not.toHaveAttribute('data-compact');
  await expect(save).toBeFocused();
});

test('an external deletion does not remount an active Edit draft', async ({ page }) => {
  await mount(page);
  await closeMenu(page);
  await page.getByRole('button', { name: 'Save as shortcut', exact: true }).click();
  let dialog = page.getByRole('dialog', { name: 'Save as shortcut', exact: true });
  await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill('Original');
  await dialog.getByRole('button', { name: 'Save', exact: true }).click();
  await page.getByRole('button', { name: 'Edit shortcut', exact: true }).click();
  dialog = page.getByRole('dialog', { name: 'Edit shortcut', exact: true });
  await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill('Unsaved draft');
  const peer = await page.context().newPage();
  try {
    await peer.goto('/');
    await peer.evaluate(async () => {
      const path = '/src/shortcut-store.ts';
      const { ShortcutStore } = await import(path);
      const store = new ShortcutStore(
        (await import('/test/page-list-browser.tsx' as string)).pageListSpace,
      );
      const item = store.read().items.find((item: { name: string }) => item.name === 'Original');
      if (!item) throw new Error('Saved shortcut missing');
      store.delete(item.id);
    });
    await expect(dialog.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue(
      'Unsaved draft',
    );
    await dialog.getByRole('button', { name: 'Save', exact: true }).click();
    await expect(dialog.getByRole('alert')).toContainText('could not');
    await expect(dialog.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue(
      'Unsaved draft',
    );
  } finally {
    await peer.close();
  }
});

test('Save records the displayed default view when a linked project is gone', async ({ page }) => {
  await mount(page);
  await page.evaluate(async () => {
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList('stages', '/work/list?scope=gone', 'automatic');
  });
  await openWideMenu(page);
  await closeMenu(page);
  await page.getByRole('button', { name: 'Save as shortcut', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Save as shortcut', exact: true });
  // The shortcut preview, stored conditions and list agree on the default view.
  await expect(dialog.getByRole('status')).toContainText('5 pages');
  await dialog.getByRole('textbox', { name: 'Name', exact: true }).fill('Current view');
  await dialog.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.locator('#list-fixture .page-list-table [data-page-id]')).toHaveCount(5);
  expect(
    (await record(page)).items.find((item: { name: string }) => item.name === 'Current view')
      .search,
  ).toEqual({});
});

test('explicit pinned projects become project shortcuts once, in order; automatic ones do not', async ({
  page,
}) => {
  await mount(page, 'stages', ['ops', 'design']);
  await expect(railShortcuts(page).locator('.tmt-ui-module-menu-label')).toHaveText([
    'ops',
    'design',
  ]);
  await expect(rail(page).locator('a[data-id^="project:"]')).toHaveCount(0);
  // Once only: a later load, even with other pins, adds nothing, and the owner's pins are not written.
  await mount(page, 'stages', ['design', 'q4 plan']);
  await expect(railShortcuts(page).locator('.tmt-ui-module-menu-label')).toHaveText([
    'ops',
    'design',
  ]);
  expect(await page.evaluate(() => window.__projectManage)).toEqual([]);
  // A migrated shortcut opens the list on its project.
  await railShortcuts(page).first().click();
  await expect(page).toHaveURL(/shortcut=/);
  await expect(page).toHaveURL(/project=/);
  await expect(railShortcuts(page).first()).toHaveAttribute('aria-current', 'page');
  // Automatic recent projects are suggestions, not choices: none migrates.
  await page.evaluate(() => localStorage.clear());
  await mount(page);
  await expect(railShortcuts(page)).toHaveCount(0);
  expect(await record(page)).toEqual({ version: 1, migrated: true, items: [] });
});

test('a failed migration write leaves it to retry on the next load', async ({ page }) => {
  await page.goto('/');
  await page.evaluate(() => {
    const write = Storage.prototype.setItem;
    Storage.prototype.setItem = function (key, value) {
      if (key.startsWith('tmt-colab-shortcuts-v1:')) throw new Error('quota');
      return write.call(this, key, value);
    };
  });
  await page.evaluate(async () => {
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList('stages', '/work/list', ['ops']);
  });
  await openWideMenu(page);
  await expect(rail(page).locator('a[data-id="all"]')).toHaveCount(0);
  await expect(railShortcuts(page)).toHaveCount(0);
  expect(await record(page)).toBeNull();
  await mount(page, 'stages', ['ops']);
  await expect(railShortcuts(page).locator('.tmt-ui-module-menu-label')).toHaveText(['ops']);
});

test('no shortcut record is read or written before the space is defined', async ({ page }) => {
  await page.goto('/');
  await page.evaluate(async () => {
    const calls: string[] = [];
    const read = Storage.prototype.getItem;
    const write = Storage.prototype.setItem;
    Storage.prototype.getItem = function (key) {
      if (key.startsWith('tmt-colab-shortcuts-v1:')) calls.push(`read:${key}`);
      return read.call(this, key);
    };
    Storage.prototype.setItem = function (key, value) {
      if (key.startsWith('tmt-colab-shortcuts-v1:')) calls.push(`write:${key}`);
      return write.call(this, key, value);
    };
    Object.assign(window, { shortcutStorageCalls: calls });
    const path = '/test/page-list-browser.tsx';
    await (await import(path)).mountPageList('stages', '/work/list', ['design'], false);
  });
  await openWideMenu(page);
  await expect(page.getByRole('button', { name: 'Save as shortcut', exact: true })).toBeVisible();
  expect(
    await page.evaluate(
      () => (window as unknown as { shortcutStorageCalls: string[] }).shortcutStorageCalls,
    ),
  ).toEqual([]);
  await expect(page.getByRole('button', { name: 'Save as shortcut', exact: true })).toBeDisabled();
  await expect(manageShortcuts(page)).toBeDisabled();
  await expect(manageShortcuts(page)).toHaveAttribute('title', 'Shortcuts need a space');
});

test('Manage uses shared field labels and multi-select page-state chips', async ({ page }) => {
  await mount(page);
  await openWideMenu(page);
  await manageShortcuts(page).click();
  const dialog = page.getByRole('dialog', { name: 'Manage shortcuts', exact: true });
  await dialog.getByRole('button', { name: 'New shortcut', exact: true }).click();
  const labels = dialog.locator('.tmt-ui-field-label');
  await expect(labels).toHaveText(['Name', 'Projects', 'Page state', 'Also']);
  const positions = await labels.evaluateAll((nodes) =>
    nodes.map((node) => node.getBoundingClientRect().left),
  );
  expect(new Set(positions).size).toBe(1);
  await expect(dialog.locator('select')).toHaveCount(0);
  await expect(dialog.getByText('None selected means every project.')).toHaveCSS(
    'font-size',
    '12px',
  );
  await dialog.getByRole('button', { name: 'Done', exact: true }).click();
  await expect(dialog.getByRole('button', { name: 'Done', exact: true })).toHaveAttribute(
    'aria-pressed',
    'true',
  );
  await dialog.getByRole('button', { name: 'To do', exact: true }).click();
  await expect(dialog.getByRole('button', { name: 'To do', exact: true })).toHaveAttribute(
    'aria-pressed',
    'true',
  );
  await dialog.getByRole('textbox', { name: 'Name' }).fill('Two states');
  await dialog.getByRole('button', { name: 'Save', exact: true }).click();
  expect((await record(page)).items[0].search.state).toEqual(['done', 'todo']);
});

test('the side menu lists the shortcuts, selects exactly one row and opens the list dialogs', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page);
  await expect(railShortcuts(page)).toHaveCount(0);
  await expect(selected(page)).toHaveAttribute('data-id', 'colab');
  // Saving starts from the list bookmark; the rail has no add row.
  await expect(rail(page).getByRole('button', { name: 'New shortcut', exact: true })).toHaveCount(
    0,
  );
  await closeMenu(page);
  await page.getByRole('button', { name: 'Save as shortcut', exact: true }).click();
  const save = page.getByRole('dialog', { name: 'Save as shortcut', exact: true });
  await save.getByRole('textbox', { name: 'Name', exact: true }).fill('Mine');
  await save.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(railShortcuts(page).locator('.tmt-ui-module-menu-label')).toHaveText(['Mine']);
  // The list now shows the shortcut, so its row is selected and the applied shortcut chip names it.
  await expect(selected(page)).toHaveCount(1);
  await expect(railShortcuts(page)).toHaveAttribute('aria-current', 'page');
  await expect(page.locator('#list-fixture .colab-catalog-title')).toHaveText('Work');
  await expect(
    page.locator('#list-fixture').getByRole('button', { name: 'Remove shortcut Mine' }),
  ).toBeVisible();
  await expect(page.locator('#list-fixture .tmt-ui-topbar-title')).not.toContainText('Mine');
  // A page opened from that list keeps the shortcut selected.
  await page
    .locator('#list-fixture .page-list-table [data-page-id] .tmt-ui-list-title > a')
    .first()
    .click();
  await expect(page).toHaveURL(/#\/pages\//);
  await expect(selected(page)).toHaveCount(1);
  await expect(railShortcuts(page)).toHaveAttribute('aria-current', 'page');
  // The on-page All pages tab opens the plain list; Work is the sole current shell row.
  await backToPageList(page);
  await expect(page).not.toHaveURL(/shortcut=/);
  await expect(workTabs(page).getByRole('link', { name: /^All pages / })).toHaveAttribute(
    'aria-current',
    'page',
  );
  await expect(selected(page)).toHaveCount(1);
  await expect(selected(page)).toHaveAttribute('data-id', 'colab');
  await expect(page.locator('#list-fixture .tmt-ui-topbar-title-current')).toHaveCount(0);
  await expect(page.locator('#list-fixture .colab-catalog-title')).toHaveText('Work');
  // The shortcut row opens the list with it.
  await openWideMenu(page);
  await railShortcuts(page).click();
  await expect(page).toHaveURL(/shortcut=/);
  await expect(railShortcuts(page)).toHaveAttribute('aria-current', 'page');
  // From settings, the group's Manage opens the list first, then its dialog.
  await openWideMenu(page);
  await rail(page).locator('a[data-id="colab-settings"]').click();
  await expect(selected(page)).toHaveAttribute('data-id', 'colab-settings');
  await expect(selected(page)).toHaveCount(1);
  await openWideMenu(page);
  await rail(page).getByRole('button', { name: 'Manage', exact: true }).click();
  await expect(page.getByRole('dialog', { name: 'Manage shortcuts', exact: true })).toBeVisible();
  await expect(selected(page)).toHaveAttribute('data-id', 'colab');
});

// With many saved shortcuts the menu stays inside the window and scrolls inside, wide and on a
// phone (#7026); its last row is still reached and acts.
test('the menu stays inside the window with 20 shortcuts at each width', async ({ page }) => {
  test.setTimeout(3 * 30_000);
  stepped.add(page);
  for (const width of [1440, 901, 390])
    await test.step(`${width}`, async () => {
      await page.setViewportSize({ width, height: 700 });
      const names = Array.from(
        { length: 20 },
        (_, n) => `Project ${String(n + 1).padStart(2, '0')}`,
      );
      await mount(page, 'stages', names);
      await openModuleNavigation(page);
      await expect(railShortcuts(page)).toHaveCount(20);
      const surface = page.locator('#list-fixture nav.tmt-ui-rail');
      const box = (await surface.boundingBox())!;
      expect(box.y).toBeGreaterThanOrEqual(0);
      expect(box.y + box.height).toBeLessThanOrEqual(700);
      expect(box.x).toBeGreaterThanOrEqual(0);
      expect(box.x + box.width).toBeLessThanOrEqual(width);
      expect(await surface.evaluate((node) => node.scrollHeight > node.clientHeight)).toBe(true);
      const last = rail(page).getByRole('link', { name: 'Work settings', exact: true });
      await last.scrollIntoViewIfNeeded();
      await last.click();
      await expect(selected(page)).toHaveAttribute('data-id', 'colab-settings');
    });
});

test('sidebar shortcut exposes honest counts; its commands live in Manage without navigation', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, 'work');
  const readsBefore = await page.evaluate(() => window.__listReads);
  await page.evaluate(async () => {
    const { ShortcutStore } = await import('/src/shortcut-store.ts' as string);
    const { pageListSpace } = await import('/test/page-list-browser.tsx' as string);
    new ShortcutStore(pageListSpace).save({ name: 'All work', search: {} });
  });
  const link = railShortcuts(page).filter({ hasText: 'All work' });
  await expect(link.locator('.tmt-ui-shell-count')).toHaveText(['75']);
  await expect(link).toHaveAccessibleName('All work · 75 total, 1 needs you');
  await expect(link.locator('.tmt-ui-attention-dot')).toHaveAttribute('aria-hidden', 'true');
  await link.hover();
  await expect(link.locator('..').getByRole('button', { includeHidden: true })).toHaveCount(0);
  await openWideMenu(page);
  await manageShortcuts(page).click();
  const manage = page.getByRole('dialog', { name: 'Manage shortcuts' });
  await expect(manage.getByRole('button', { name: 'Edit All work' })).toBeVisible();
  await expect(manage.getByRole('button', { name: 'Delete All work' })).toBeVisible();
  await expect(manage.getByRole('button', { name: 'Move All work up' })).toBeDisabled();
  await expect(page).not.toHaveURL(/shortcut=/);
  expect(await page.evaluate(() => window.__listReads)).toBe(readsBefore);
});

test('Manage edit, delete and keyboard reorder keep shortcut identity and focus', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, 'work');
  await page.evaluate(async () => {
    const { ShortcutStore } = await import('/src/shortcut-store.ts' as string);
    const { pageListSpace } = await import('/test/page-list-browser.tsx' as string);
    const store = new ShortcutStore(pageListSpace);
    store.save({ name: 'First', search: {} });
    store.save({ name: 'Second', search: { project: ['spec'] } });
    store.save({ name: 'Third', search: { project: ['blog'] } });
  });
  await expect(railShortcuts(page)).toHaveCount(3);
  await railShortcuts(page).filter({ hasText: 'First' }).click();
  await page
    .locator('#list-fixture .page-list-table [data-page-id] .tmt-ui-list-title > a')
    .first()
    .click();
  await expect(page).toHaveURL(/#\/pages\//);
  await openWideMenu(page);
  await manageShortcuts(page).click();
  const manage = page.getByRole('dialog', { name: 'Manage shortcuts' });
  await manage.getByRole('button', { name: 'Edit Third' }).click();
  await expect(manage.getByRole('textbox', { name: 'Name' })).toHaveValue('Third');
  await expect(manage.getByRole('button', { name: 'blog', exact: true })).toHaveAttribute(
    'aria-pressed',
    'true',
  );
  await manage.getByRole('button', { name: 'Back to shortcuts' }).click();
  await expect(manage.getByRole('button', { name: 'Edit Third' })).toBeFocused();
  await manage.getByRole('button', { name: 'Delete First' }).click();
  await expect(manage.getByRole('button', { name: 'Second', exact: true })).toBeFocused();
  await expect(page).not.toHaveURL(/shortcut=/);
  await expect(railShortcuts(page).locator('.tmt-ui-module-menu-label')).toHaveText([
    'Second',
    'Third',
  ]);
  await manage.getByRole('button', { name: 'Second', exact: true }).press('Alt+ArrowDown');
  await expect(railShortcuts(page).locator('.tmt-ui-module-menu-label')).toHaveText([
    'Third',
    'Second',
  ]);
  expect((await record(page)).items.map((item: { name: string }) => item.name)).toEqual([
    'Third',
    'Second',
  ]);
  await manage.getByRole('button', { name: 'Delete Second' }).click();
  await manage.getByRole('button', { name: 'Delete Third' }).click();
  await expect(manage.getByText('No shortcuts yet.')).toBeVisible();
  await expect(manage.getByRole('button', { name: 'New shortcut' })).toBeFocused();
  await manage.getByRole('button', { name: 'Done', exact: true }).click();
  await expect(menuOpener(page)).toBeFocused();
});

test('a failed Manage delete keeps the shortcut and reports the failure', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, 'work');
  await page.evaluate(async () => {
    const { ShortcutStore } = await import('/src/shortcut-store.ts' as string);
    const { pageListSpace } = await import('/test/page-list-browser.tsx' as string);
    new ShortcutStore(pageListSpace).save({ name: 'Keep me', search: {} });
  });
  await openWideMenu(page);
  await manageShortcuts(page).click();
  const manage = page.getByRole('dialog', { name: 'Manage shortcuts' });
  await page.evaluate(() => {
    Storage.prototype.setItem = () => {
      throw new Error('quota');
    };
  });
  await manage.getByRole('button', { name: 'Delete Keep me' }).click();
  await expect(manage.getByRole('alert')).toContainText('could not be saved');
  await expect(manage.getByRole('button', { name: 'Keep me', exact: true })).toBeVisible();
  expect((await record(page)).items.map((item: { name: string }) => item.name)).toEqual([
    'Keep me',
  ]);
});

test('unknown sidebar counts appear only after the required summaries arrive', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await page.evaluate(async () => {
    const fixturePath = '/test/page-list-browser.tsx';
    await (await import(fixturePath)).mountPageList('cold', '/work/list', 'automatic');
    const storePath = '/src/shortcut-store.ts';
    const { ShortcutStore } = await import(storePath);
    const { pageListSpace } = await import(fixturePath);
    new ShortcutStore(pageListSpace).save({ name: 'Working', search: { stage: 'in-progress' } });
  });
  await openWideMenu(page);
  const row = railShortcuts(page).filter({ hasText: 'Working' });
  await expect(row).toBeVisible();
  await expect(row.locator('.tmt-ui-shell-count')).toHaveCount(0);
  await page.evaluate(() => window.__reportTasks?.());
  await expect(row.locator('.tmt-ui-shell-count')).toHaveText(['1'], { timeout: 10000 });
});

test('Manage drag persists a move to the target index', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, 'work');
  await page.evaluate(async () => {
    const storePath = '/src/shortcut-store.ts';
    const fixturePath = '/test/page-list-browser.tsx';
    const { ShortcutStore } = await import(storePath);
    const { pageListSpace } = await import(fixturePath);
    const store = new ShortcutStore(pageListSpace);
    for (const name of ['First', 'Second', 'Third']) store.save({ name, search: {} });
  });
  await expect(railShortcuts(page)).toHaveCount(3);
  await openWideMenu(page);
  await manageShortcuts(page).click();
  const manage = page.getByRole('dialog', { name: 'Manage shortcuts' });
  const row = (name: string) =>
    manage
      .locator('.tmt-ui-manage-list > li')
      .filter({ has: page.getByRole('button', { name, exact: true }) });
  await row('First').dragTo(row('Third'));
  await expect(railShortcuts(page).locator('.tmt-ui-module-menu-label')).toHaveText([
    'Second',
    'Third',
    'First',
  ]);
  expect((await record(page)).items.map((item: { name: string }) => item.name)).toEqual([
    'Second',
    'Third',
    'First',
  ]);
});

for (const width of [390, 1440])
  for (const theme of ['light', 'dark'] as const)
    test(`sidebar shortcut controls and captures ${width} ${theme}`, async ({ page }, info) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((value) => {
        document.documentElement.dataset.theme = value;
      }, theme);
      await mount(page, 'work');
      await page.evaluate(async () => {
        const storePath = '/src/shortcut-store.ts';
        const fixturePath = '/test/page-list-browser.tsx';
        const { ShortcutStore } = await import(storePath);
        const { pageListSpace } = await import(fixturePath);
        const store = new ShortcutStore(pageListSpace);
        store.save({ name: 'All work', search: {} });
        store.save({ name: 'Spec', search: { project: ['spec'] } });
        store.save({ name: 'Night', search: { needs: true } });
        store.save({ name: 'PM', search: { project: ['pm'] } });
        store.save({ name: 'Blog', search: { project: ['blog'] } });
      });
      if (width === 390) await page.getByRole('button', { name: /^tmt · / }).click();
      const row = railShortcuts(page).filter({ hasText: 'All work' });
      await expect(row).toBeVisible();
      await reviewScreenshot(page, `menu-rail-${width}-${theme}.png`);
      await row.hover();
      await page.screenshot({ path: info.outputPath('hover.png') });
      await row.focus();
      await expect(row).toBeFocused();
      await page.screenshot({ path: info.outputPath('focus.png') });
      await openWideMenu(page);
      await manageShortcuts(page).click();
      const manage = page.getByRole('dialog', { name: 'Manage shortcuts' });
      await expect(manage).toHaveCSS('width', width === 390 ? '358px' : '512px');
      await expect(manage.getByRole('button', { name: 'Edit All work' })).toBeVisible();
      await reviewScreenshot(page, `menu-manage-${width}-${theme}.png`);
      await manage.getByRole('button', { name: 'All work', exact: true }).press('Alt+ArrowDown');
      await expect(railShortcuts(page).locator('.tmt-ui-module-menu-label')).toHaveText([
        'Spec',
        'All work',
        'Night',
        'PM',
        'Blog',
      ]);
      await page.screenshot({ path: info.outputPath('reordered.png') });
      await manage.getByRole('button', { name: 'Done', exact: true }).click();
      if (width === 390) await page.getByRole('button', { name: /^tmt · / }).click();
      await openWideMenu(page);
      await railShortcuts(page).filter({ hasText: 'Spec' }).click();
      if (width === 390) await page.getByRole('button', { name: /^tmt · / }).click();
      await expect(railShortcuts(page).filter({ hasText: 'Spec' })).toHaveAttribute(
        'aria-current',
        'page',
      );
      await page.screenshot({ path: info.outputPath('selected.png') });
      await openWideMenu(page);
      await manageShortcuts(page).click();
      await manage.getByRole('button', { name: 'Edit All work' }).click();
      await expect(manage.getByRole('textbox', { name: 'Name' })).toHaveValue('All work');
      await reviewScreenshot(page, `menu-editor-${width}-${theme}.png`);
    });

test('shortcut save action and preview follow the page-list mock', async ({ page }) => {
  await mount(page);
  const hero = page.locator('.page-list-actions:visible');
  const save = hero.getByRole('button', { name: 'Save as shortcut', exact: true });
  await expect(hero.getByRole('heading')).toHaveCount(0);
  await expect(save.locator('svg.lucide-bookmark')).toBeVisible();
  await expect(hero.getByRole('button', { name: 'Manage shortcuts', exact: true })).toHaveCount(0);
  await expect(rail(page).getByRole('button', { name: 'Manage', exact: true })).toBeVisible();
  await closeMenu(page);
  await save.click();
  const dialog = page.getByRole('dialog', { name: 'Save as shortcut', exact: true });
  await expect(dialog).toHaveCSS('width', '400px');
  await expect(dialog.getByRole('textbox', { name: 'Name', exact: true })).toBeVisible();
  await expect(dialog.locator('.shortcut-summary svg.lucide-funnel')).toBeVisible();
  await expect(
    dialog.getByText('It appears under Shortcuts in the sidebar. Change it later with Manage.'),
  ).toBeVisible();
  await expect(dialog.getByRole('button', { name: 'Cancel', exact: true })).toBeVisible();
  await expect(dialog.getByRole('button', { name: 'Save', exact: true })).toBeVisible();
});

test('Manage shortcut rows, project and Also chips, and preview follow the mock', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page);
  await closeMenu(page);
  await page.getByRole('button', { name: 'Save as shortcut', exact: true }).click();
  const save = page.getByRole('dialog', { name: 'Save as shortcut', exact: true });
  await save.getByRole('textbox', { name: 'Name', exact: true }).fill('My filter');
  await save.getByRole('button', { name: 'Save', exact: true }).click();
  await openWideMenu(page);
  await manageShortcuts(page).click();
  const dialog = page.getByRole('dialog', { name: 'Manage shortcuts', exact: true });
  await expect(dialog).toHaveCSS('width', '512px');
  const selectedRow = dialog.locator('.tmt-ui-manage-list > li').first();
  await expect(selectedRow.locator('svg.lucide-grip-vertical')).toBeVisible();
  await expect(selectedRow).toContainText('My filter');
  await expect(selectedRow.getByRole('button', { name: 'Move My filter up' })).toBeDisabled();
  await expect(selectedRow.getByRole('button', { name: 'Move My filter down' })).toBeDisabled();
  await selectedRow.getByRole('button', { name: 'Edit My filter' }).click();
  const project = dialog.getByRole('button', { name: 'design', exact: true });
  await expect(project).toHaveAttribute('aria-pressed', 'false');
  await project.click();
  await expect(project).toHaveAttribute('aria-pressed', 'true');
  await expect(dialog.getByText('None selected means every project.')).toBeVisible();
  const needs = dialog.getByRole('button', { name: 'Needs me', exact: true });
  await expect(needs).toHaveAttribute('aria-pressed', 'false');
  await needs.click();
  await expect(needs).toHaveAttribute('aria-pressed', 'true');
  await expect(dialog.locator('.shortcut-summary svg.lucide-funnel')).toBeVisible();
  await expect(dialog.getByRole('status')).toContainText(/^Matches [0-9]+ pages/);
  await dialog.getByRole('button', { name: 'Save', exact: true }).click();
  expect((await record(page)).items[0].search).toMatchObject({ project: ['design'], needs: true });
  await dialog.getByRole('button', { name: 'Delete My filter', exact: true }).click();
  await expect(dialog.getByRole('button', { name: 'My filter', exact: true })).toHaveCount(0);
  expect((await record(page)).items).toHaveLength(0);
});

test('approved page list actions and filter chips at each width and theme', async ({
  page,
}, info) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [390, 1440])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width} ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await mount(page);
        const hero = page.locator('.page-list-actions:visible');
        await expect(hero.getByRole('heading')).toHaveCount(0);
        await expect(hero).not.toContainText('Pages, decisions and conversations');
        await expect(
          hero.getByRole('button', { name: 'Save as shortcut', exact: true }),
        ).toBeVisible();
        await expect(
          page
            .locator('.colab-catalog-head')
            .getByRole('button', { name: 'New page', exact: true }),
        ).toBeVisible();
        const filter = page.getByRole('button', { name: 'Filter', exact: true });
        if (width === 390) {
          await expect(page.locator('#list-fixture [data-slot="tabs-list"]')).toHaveCSS(
            'flex-wrap',
            'nowrap',
          );
          const sort = page.getByRole('button', { name: 'Sort: Recently updated', exact: true });
          await expect(sort).toBeVisible();
          const sortBox = (await sort.boundingBox())!;
          const box = (await filter.boundingBox())!;
          expect(Math.abs(sortBox.y - box.y)).toBeLessThanOrEqual(1);
          await expect(page.getByRole('combobox', { name: 'Search pages' })).toHaveAttribute(
            'data-placeholder',
            'Search pages, or type project:',
          );
          expect(box.x + box.width).toBeLessThanOrEqual(width);
          expect(
            await page.evaluate(() => document.documentElement.scrollWidth),
          ).toBeLessThanOrEqual(width);
        }
        await closeMenu(page);
        await filter.click();
        await page.getByRole('menuitemcheckbox', { name: 'To do', exact: true }).click();
        await filter.click();
        await page.getByRole('menuitemcheckbox', { name: 'Done', exact: true }).click();
        // Picked conditions are tokens inside the field, the same element a typed one is.
        const field = page.locator('#list-fixture .page-list-search-box .tmt-rich-input');
        await expect(field.locator('[data-kind=state]')).toHaveText(['state:To do', 'state:Done']);
        await expect(page.locator('#list-fixture .page-list-condition-chips')).toHaveCount(0);
        const tokenBoxes = await field.evaluate((host) => {
          const boundary = host.getBoundingClientRect();
          return [...host.querySelectorAll<HTMLElement>('[data-kind]')].map((chip) => {
            const box = chip.getBoundingClientRect();
            return { left: box.left - boundary.left, right: boundary.right - box.right };
          });
        });
        expect(
          tokenBoxes.length === 2 && tokenBoxes.every((box) => box.left >= 0 && box.right >= 0),
          JSON.stringify(tokenBoxes),
        ).toBe(true);
        // Filter stays on the field's first line.
        const fieldTop = (await field.boundingBox())!.y;
        expect(Math.abs((await filter.boundingBox())!.y - fieldTop)).toBeLessThanOrEqual(1);
        if (width === 1440) {
          const searchBox = (await page
            .locator('#list-fixture .page-list-search-box')
            .boundingBox())!;
          const tabsBox = (await page
            .locator('#list-fixture .page-stage-tabs [role="tablist"]')
            .boundingBox())!;
          // Search shares the row with stage tabs at 1440 (#7113).
          expect(searchBox.width).toBeGreaterThanOrEqual(136);
          expect(Math.abs(searchBox.y - tabsBox.y)).toBeLessThanOrEqual(12);
        }
        await page.screenshot({ path: info.outputPath('list-filter.png') });
        // Its x removes the condition at once: the menu and the field read the same set.
        await page.getByRole('button', { name: 'Remove state:To do' }).click();
        await expect(field.locator('[data-kind=state]')).toHaveText(['state:Done']);
        await filter.click();
        await expect(
          page.getByRole('menuitemcheckbox', { name: 'To do', exact: true }),
        ).toHaveAttribute('aria-checked', 'false');
        await page.keyboard.press('Escape');
      });
});

test('phone Manage opens the list, then an editor with a back action and fixed footer in each theme', async ({
  page,
}, info) => {
  test.setTimeout(2 * 30_000);
  stepped.add(page);
  for (const theme of ['light', 'dark'] as const)
    await test.step(`${theme}`, async () => {
      await page.setViewportSize({ width: 390, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await mount(page);
      await closeMenu(page);
      await page.getByRole('button', { name: 'Save as shortcut', exact: true }).click();
      const save = page.getByRole('dialog', { name: 'Save as shortcut' });
      await save.getByRole('textbox', { name: 'Name' }).fill('My shortcut');
      await save.getByRole('button', { name: 'Save', exact: true }).click();
      await page.getByRole('button', { name: /^tmt · / }).click();
      await openWideMenu(page);
      await manageShortcuts(page).click();
      const dialog = page.getByRole('dialog', { name: 'Manage shortcuts' });
      await expect(dialog.getByRole('button', { name: 'My shortcut', exact: true })).toBeVisible();
      await expect(dialog.getByRole('textbox', { name: 'Name' })).toBeHidden();
      await page.screenshot({ path: info.outputPath('manage-list.png') });
      await dialog.getByRole('button', { name: 'My shortcut', exact: true }).click();
      await expect(dialog.getByRole('textbox', { name: 'Name' })).toBeVisible();
      await expect(dialog.getByRole('button', { name: 'Save', exact: true })).toBeVisible();
      await page.screenshot({ path: info.outputPath('manage-editor.png') });
      await dialog.getByRole('button', { name: 'Back to shortcuts' }).click();
      await expect(dialog.getByRole('button', { name: 'My shortcut', exact: true })).toBeVisible();
      await expect(dialog.getByRole('button', { name: 'My shortcut', exact: true })).toBeFocused();
    });
});

test('shortcut filter, empty and storage-error review states at each width and theme', async ({
  page,
}, info) => {
  test.setTimeout(4 * 30_000);
  stepped.add(page);
  for (const width of [390, 1440])
    for (const theme of ['light', 'dark'] as const)
      await test.step(`${width} ${theme}`, async () => {
        await page.setViewportSize({ width, height: 900 });
        await page.emulateMedia({ colorScheme: theme });
        await mount(page);
        await closeMenu(page);
        await page.getByRole('button', { name: 'Filter', exact: true }).click();
        await expect(
          page.getByRole('menuitemcheckbox', { name: 'To do', exact: true }),
        ).toBeVisible();
        for (const name of ['Page state', 'Project', 'Also'])
          await expect(page.getByRole('group', { name, exact: true })).toBeVisible();
        const projects = page.getByRole('group', { name: 'Project', exact: true });
        await expect(
          projects.getByRole('menuitemcheckbox', { name: 'design', exact: true }),
        ).toBeVisible();
        await expect(
          projects.getByRole('menuitem', { name: 'Manage projects…', exact: true }),
        ).toBeVisible();
        await page.screenshot({ path: info.outputPath('filter-open.png') });
        await page.keyboard.press('Escape');
        if (width === 390) await page.getByRole('button', { name: /^tmt · / }).click();
        await openWideMenu(page);
        await manageShortcuts(page).click();
        const manage = page.getByRole('dialog', { name: 'Manage shortcuts', exact: true });
        await expect(manage.getByText('No shortcuts yet.')).toBeVisible();
        await reviewScreenshot(page, `menu-empty-${width}-${theme}.png`);
        await manage.getByRole('button', { name: 'Done', exact: true }).click();
        await closeMenu(page);
        await page.getByRole('button', { name: 'Save as shortcut', exact: true }).click();
        const save = page.getByRole('dialog', { name: 'Save as shortcut', exact: true });
        await save.getByRole('textbox', { name: 'Name' }).fill('Retained draft');
        await page.evaluate(() => {
          Storage.prototype.setItem = () => {
            throw new Error('quota');
          };
        });
        await save.getByRole('button', { name: 'Save', exact: true }).click();
        await expect(save.getByRole('alert')).toContainText('could not');
        await expect(save.getByRole('textbox', { name: 'Name' })).toHaveValue('Retained draft');
        await page.screenshot({ path: info.outputPath('save-error.png') });
      });
});
