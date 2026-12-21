import { expect, test, type Page } from '@playwright/test';
import { text } from '../src/strings.js';
import { capturePath } from './captures.js';
import { backToPageList } from '../test/home-list.js';
import { moreAction, pageAction } from '../test/page-actions.js';
import { expectStableLayout, layoutShift, watchLayout } from '../test/layout-shift.js';

/**
 * The page's own projects (#4116): since #6652 the top bar's labels are the one button that opens
 * the list row's picker. More → Projects… still works alongside the title's Add label editor.
 */
const fixture = '/test/ask-page-browser.tsx';
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
const requests = (page: Page) =>
  page.evaluate(async (path) => (await import(path)).projectProof().requests, fixture) as Promise<
    { pageId: string; projects: string[] }[]
  >;
const pins = (page: Page) =>
  page.evaluate(async (path) => (await import(path)).projectProof().pins, fixture) as Promise<
    { pageId: string; pinned: boolean }[]
  >;
const reads = (page: Page) =>
  page.evaluate(
    async (path) => (await import(path)).projectProof().spaceHomeReads,
    fixture,
  ) as Promise<number>;
const proof = (page: Page) =>
  page.evaluate(async (path) => (await import(path)).projectProof(), fixture) as Promise<{
    spaceHomeReads: number;
    spaceHomeRunning: number;
    spaceHomeAborted: number;
  }>;
const names = ['alpha', 'beta', 'gamma'];

async function open(
  page: Page,
  width = 1440,
  theme: 'light' | 'dark' = 'light',
  options: {
    current?: string[];
    all?: string[];
    fail?: boolean;
    deepLink?: boolean;
    slowRead?: boolean;
    strict?: boolean;
    pinFail?: string;
    height?: number;
  } = {},
) {
  await page.setViewportSize({ width, height: options.height ?? 900 });
  await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
  await page.goto('/');
  await run(page, 'mount', {
    strict: options.strict,
    projects: {
      names: options.all ?? names,
      current: options.current ?? ['alpha', 'beta'],
      fail: options.fail,
      deepLink: options.deepLink,
      slowRead: options.slowRead,
      pinFail: options.pinFail,
    },
  });
  await expect(page.frameLocator('#ask-page-fixture iframe').locator('#selected')).toBeVisible();
  return page.locator('#ask-page-fixture');
}
/** The page's project labels on its title's meta line: one button that opens the picker (#6652),
 * for an HTML page as for a page of blocks (#7305). */
const labels = (page: Page) => page.locator('.page-mobile-title:visible button.page-meta-labels');
const labelNames = (page: Page) => labels(page).locator('.page-meta-label');
/** The meta line writes a project as a #tag; a count stays a count. */
const tags = (names: readonly string[]) =>
  names.map((name) => (name.startsWith('+') ? name : `#${name}`));
const editor = (page: Page) => page.getByRole('dialog', { name: 'Edit labels' });
const rows = (page: Page) => editor(page).locator('button[aria-pressed]');
const done = (page: Page) => editor(page).getByRole('button', { name: 'Done', exact: true });
async function openPicker(page: Page) {
  await labels(page).click();
  await expect(rows(page).first()).toBeVisible();
}
async function openMoreProjects(page: Page) {
  await (await pageAction(page.locator('#ask-page-fixture'), 'Projects…')).click();
  await expect(page.getByRole('menuitemcheckbox').first()).toBeVisible();
}
const capture = async (page: Page, name: string) => {
  if (process.env.COLAB_CAPTURE_DIR) await page.screenshot({ path: capturePath(name) });
};
const noOverflow = (page: Page) =>
  page.evaluate(() => document.documentElement.scrollWidth <= innerWidth);

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`Add label assigns the first project, creates another and clears both at ${width} ${theme}`, async ({
      page,
    }) => {
      await open(page, width, theme, { current: [] });
      const add = page.getByRole('button', { name: 'Add label', exact: true });
      const panel = page.getByRole('dialog', { name: 'Edit labels' });
      const search = panel.getByRole('searchbox');
      const done = panel.getByRole('button', { name: 'Done', exact: true });
      await expect(add).toHaveText('Add label');
      await capture(page, `meta-empty-${width}-${theme}.png`);
      await add.click();
      await panel.getByRole('button', { name: '#alpha', exact: true }).click();
      await search.fill('two  spaces');
      await expect(panel.getByRole('button', { name: /^Create/ })).toHaveCount(0);
      await search.fill('Launch');
      await panel.getByRole('button', { name: 'Create “Launch”' }).click();
      await expect(panel.getByRole('button', { pressed: true })).toHaveCount(2);
      expect(await requests(page)).toEqual([]);
      expect(await noOverflow(page)).toBe(true);
      await expect(search).toBeInViewport({ ratio: 1 });
      await expect(done).toBeInViewport({ ratio: 1 });
      await capture(page, `meta-labels-${width}-${theme}.png`);
      await done.click();
      await expect(labelNames(page)).toHaveText(['#Launch', '#alpha']);
      await expect(labels(page)).toBeFocused();
      await labels(page).locator('.page-meta-add').click();
      for (const name of ['#Launch', '#alpha'])
        await panel.getByRole('button', { name, exact: true }).click();
      await done.click();
      await expect(add).toHaveText('Add label');
      await expect(labelNames(page)).toHaveCount(0);
      expect((await requests(page)).map((request) => request.projects)).toEqual([
        ['Launch', 'alpha'],
        [],
      ]);
    });

for (const theme of ['light', 'dark'] as const) {
  test(`the project labels open the picker under them at 1440 ${theme}`, async ({ page }) => {
    const header = await open(page, 1440, theme);
    await expect(labelNames(page)).toHaveText(tags(['alpha', 'beta']));
    await expect(labels(page)).toHaveAccessibleName('Projects: alpha, beta. Edit projects');
    // The title row owns the chips. The quick menu keeps its hidden anchor.
    await expect(header.locator('.page-project-group')).toHaveCount(0);
    await expect(header.locator('.page-header-projects-anchor button')).toBeHidden();
    expect(await noOverflow(page)).toBe(true);
    await capture(page, `projects-two-labels-1440-${theme}.png`);
    await openPicker(page);
    await expect(rows(page)).toHaveText(['#alpha', '#beta', '#gamma']);
    await expect(rows(page).nth(0)).toHaveAttribute('aria-pressed', 'true');
    await expect(rows(page).nth(0).locator('svg')).toBeVisible();
    await expect(rows(page).nth(2)).toHaveAttribute('aria-pressed', 'false');
    await expect(
      editor(page).getByRole('searchbox', { name: 'Find or create a label' }),
    ).toBeVisible();
    const picker = (await editor(page).boundingBox())!;
    const bar = (await labels(page).boundingBox())!;
    expect(picker.y).toBeGreaterThanOrEqual(bar.y + bar.height - 2);
    await capture(page, `projects-picker-1440-${theme}.png`);
  });

  test(`a page in no project shows no labels and still assigns through More at 1440 ${theme}`, async ({
    page,
  }) => {
    await open(page, 1440, theme, { current: [] });
    await expect(labels(page)).toHaveCount(0);
    expect(await noOverflow(page)).toBe(true);
    await openMoreProjects(page);
    await page.getByRole('menuitemcheckbox', { name: 'gamma' }).click();
    await expect(labelNames(page)).toHaveText(tags(['gamma']));
    await expect(page.locator('.page-header-projects-status')).toHaveText(text.pageList.saved);
    expect((await requests(page)).map((request) => request.projects)).toEqual([['gamma']]);
  });

  test(`a failed write shows a mark with the failure words only while it holds at 1440 ${theme}`, async ({
    page,
  }) => {
    await open(page, 1440, theme, { fail: true });
    await openPicker(page);
    await editor(page).getByRole('button', { name: '#gamma' }).click();
    await done(page).click();
    const mark = editor(page).getByRole('alert');
    await expect(mark).toContainText(text.pageList.failures.UNKNOWN);
    await expect(mark).toHaveAttribute('role', 'alert');
    // The labels are what the page holds: nothing was written.
    await expect(labelNames(page)).toHaveText(tags(['alpha', 'beta']));
    expect(await requests(page)).toEqual([]);
    expect(await noOverflow(page)).toBe(true);
    await capture(page, `projects-failure-1440-${theme}.png`);
    await page.keyboard.press('Escape');
    await expect(mark).toHaveCount(0);
    await openMoreProjects(page);
    await page.getByRole('menuitemcheckbox', { name: 'gamma' }).click();
    const attention = page.locator('.page-attention[data-attention="projects"]');
    await expect(attention).toHaveAttribute('role', 'alert');
    await expect(attention).toContainText(text.pageList.failures.UNKNOWN);
    expect(await requests(page)).toEqual([]);
  });
}

test('choosing a project writes the page set and updates the labels; unchecking removes it', async ({
  page,
}) => {
  await open(page);
  await openPicker(page);
  await editor(page).getByRole('button', { name: '#gamma' }).click();
  await done(page).click();
  await expect(labelNames(page)).toHaveText(tags(['alpha', 'beta', '+1']));
  await expect(labels(page)).toHaveAccessibleName('Projects: alpha, beta, gamma. Edit projects');
  expect((await requests(page)).map((request) => request.projects)).toEqual([
    ['alpha', 'beta', 'gamma'],
  ]);
  await expect(page.locator('.template-toast[role="status"]:not(:empty)')).toHaveText(
    text.pageMeta.savedLabels,
  );
  await openPicker(page);
  await editor(page).getByRole('button', { name: '#alpha' }).click();
  await done(page).click();
  await expect(labelNames(page)).toHaveText(tags(['beta', 'gamma']));
  expect((await requests(page)).at(-1)!.projects).toEqual(['beta', 'gamma']);
});

test('the labels and plus stage the same projects as More without writing on Escape', async ({
  page,
}) => {
  await open(page);
  await labels(page).click();
  await expect(rows(page)).toHaveText(['#alpha', '#beta', '#gamma']);
  await rows(page).last().click();
  await page.keyboard.press('Escape');
  await expect(editor(page)).toHaveCount(0);
  expect(await requests(page)).toEqual([]);
  await expect(labels(page)).toBeFocused();
  await labels(page).locator('.page-meta-add').click();
  await expect(rows(page)).toHaveText(['#alpha', '#beta', '#gamma']);
  await expect(rows(page).last()).toHaveAttribute('aria-pressed', 'false');
  await page.keyboard.press('Escape');
  await openMoreProjects(page);
  await expect(page.getByRole('menuitemcheckbox')).toHaveText(['alpha✓', 'beta✓', 'gamma']);
  await expect(page.getByRole('menuitemcheckbox').first()).toHaveAttribute('aria-checked', 'true');
  await expect(page.getByRole('menuitemcheckbox').last()).toHaveAttribute('aria-checked', 'false');
});

for (const current of [['alpha'], ['alpha', 'beta', 'gamma', 'delta']])
  test(`the labels open the picker from the keyboard and take focus back: ${current.length}`, async ({
    page,
  }) => {
    await open(page, 1440, 'light', { current, all: [...current, 'extra'] });
    await expect(labels(page)).toHaveAccessibleName(
      `Projects: ${current.join(', ')}. Edit projects`,
    );
    await expect(labelNames(page)).toHaveText(
      tags(current.length === 1 ? current : [...current.slice(0, 2), '+2']),
    );
    for (const key of ['Enter', 'Space']) {
      await labels(page).focus();
      await labels(page).press(key);
      await expect(rows(page)).toHaveCount(current.length + 1);
      await page.keyboard.press('Escape');
      await expect(labels(page)).toBeFocused();
    }
    await labels(page).click();
    await expect(editor(page).getByRole('searchbox')).toBeFocused();
    await page.keyboard.press('Escape');
    await openMoreProjects(page);
    await page.getByRole('menuitem', { name: text.pageList.newProjectItem }).click();
    const dialog = page.getByRole('dialog', { name: text.pageList.newProject });
    await expect(dialog.getByRole('textbox', { name: text.pageList.nameField })).toBeFocused();
    expect(await requests(page)).toEqual([]);
  });

for (const width of [1440, 390])
  test(`the picker opened from More → Projects… sits right-aligned beside More at ${width}`, async ({
    page,
  }) => {
    await open(page, width, 'light');
    await (await pageAction(page.locator('#ask-page-fixture'), 'Projects…')).click();
    const picker = page.locator('dialog[open]:has([role="menuitemcheckbox"])');
    await expect(picker).toBeVisible();
    // The floating desktop rail leaves room below More. The phone bar still flips the picker up.
    const more = (await moreAction(page).boundingBox())!;
    if (width === 1440) {
      await expect.poll(async () => (await picker.boundingBox())!.y).toBe(more.y + more.height);
    } else {
      await expect
        .poll(async () => {
          const placed = (await picker.boundingBox())!;
          return placed.y + placed.height;
        })
        .toBeLessThanOrEqual(more.y + 2);
    }
    const box = (await picker.boundingBox())!;
    expect(box.y).toBeGreaterThanOrEqual(0);
    expect(box.x + box.width).toBeLessThanOrEqual(more.x + more.width + 2);
    expect(box.x + box.width).toBeGreaterThanOrEqual(more.x + more.width - 12);
    await capture(page, `projects-picker-from-more-${width}-light.png`);
  });

test('a page in eight projects cannot take a ninth or a new one', async ({ page }) => {
  const eight = ['p1', 'p2', 'p3', 'p4', 'p5', 'p6', 'p7', 'p8'];
  await open(page, 1440, 'light', { current: eight, all: [...eight, 'p9'] });
  // The approved title row reserves space for Add label after two names (#7678).
  await expect(labelNames(page)).toHaveText(tags(['p1', 'p2', '+6']));
  await expect(labelNames(page).last()).toHaveAccessibleName('6 more projects');
  await labels(page).locator('.page-meta-add').click();
  const editor = page.getByRole('dialog', { name: 'Edit labels' });
  await expect(editor.getByRole('button', { name: '#p9', exact: true })).toBeDisabled();
  await editor.getByRole('searchbox').fill('new project');
  await expect(editor.getByRole('button', { name: 'Create “new project”' })).toBeDisabled();
  await editor.getByRole('button', { name: 'Cancel' }).click();
  await openMoreProjects(page);
  await expect(page.getByRole('menuitemcheckbox', { name: 'p9' })).toBeDisabled();
  await expect(page.getByRole('menuitem', { name: text.pageList.newProjectItem })).toBeDisabled();
});

test('New project… names a project and puts this page in it', async ({ page }) => {
  await open(page);
  await openMoreProjects(page);
  await page.getByRole('menuitem', { name: text.pageList.newProjectItem }).click();
  const dialog = page.getByRole('dialog', { name: text.pageList.newProject });
  await dialog.getByLabel(text.pageList.nameField).fill('delta');
  await expect(dialog.getByRole('checkbox')).toBeChecked();
  await dialog.getByRole('button', { name: text.pageList.create, exact: true }).click();
  await expect(dialog).toBeHidden();
  await expect(labelNames(page)).toHaveText(tags(['alpha', 'beta', '+1']));
  await expect(labels(page)).toHaveAccessibleName('Projects: alpha, beta, delta. Edit projects');
  expect((await requests(page)).at(-1)!.projects).toEqual(['alpha', 'beta', 'delta']);
});

test('a page opened by a link reads the list once and then shows its labels', async ({ page }) => {
  await open(page, 1440, 'light', { deepLink: true });
  await expect(labelNames(page)).toHaveText(tags(['alpha', 'beta']));
  expect(await reads(page)).toBe(1);
  await openPicker(page);
  // The editor refreshes the catalog and selects this page's projects.
  await expect(rows(page)).toHaveText(['#alpha', '#beta', '#gamma']);
  await expect(editor(page).getByRole('button', { pressed: true })).toHaveText(['#alpha', '#beta']);
  await expect.poll(() => reads(page)).toBe(2);
});

test('a page opened by a link in a strict tree still shows its labels, with no read left running', async ({
  page,
}) => {
  await open(page, 1440, 'light', { deepLink: true, strict: true });
  await expect(labelNames(page)).toHaveText(tags(['alpha', 'beta']));
  const { spaceHomeReads, spaceHomeRunning } = await proof(page);
  expect(spaceHomeReads).toBeLessThanOrEqual(2);
  expect(spaceHomeRunning).toBe(0);
});

for (const theme of ['light', 'dark'] as const)
  test(
    'two delayed long project labels keep the phone reading position in ' + theme,
    async ({ page }) => {
      const all = [1, 2, 3].map((n) => 'W'.repeat(31) + n);
      await watchLayout(page);
      const app = await open(page, 390, theme, {
        height: 720,
        current: all.slice(0, 2),
        all,
        deepLink: true,
        slowRead: true,
      });
      await expect.poll(async () => (await proof(page)).spaceHomeRunning).toBe(1);
      const frame = app.locator('iframe');
      const top = () => frame.evaluate((node) => node.getBoundingClientRect().top);
      await layoutShift(page);
      const before = await top();
      await run(page, 'releaseProjectRead');
      await expect(labelNames(page)).toHaveText(tags(all.slice(0, 2)));
      await expectStableLayout(page, 'two long labels');
      expect(await top()).toBe(before);
      await labels(page).focus();
      await expect(labels(page)).toHaveCSS('outline-style', 'solid');
      await page.keyboard.press('Enter');
      await expect(rows(page)).toHaveCount(3);
      await page.keyboard.press('Escape');
      await openMoreProjects(page);
      const items = page.getByRole('menuitemcheckbox');
      await expect(items).toHaveCount(3);
      for (const [index, name] of all.entries()) {
        const item = items.nth(index);
        await expect(item).toContainText(name);
        await expect(item).toHaveAttribute('aria-checked', String(index < 2));
        expect(await item.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
      }
      const menu = page.getByRole('menu').filter({ has: items.first() }).last();
      expect(await menu.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
    },
  );

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`a direct page keeps its title height when Add label arrives at ${width} ${theme}`, async ({
      page,
    }) => {
      const app = await open(page, width, theme, { current: [], deepLink: true, slowRead: true });
      await expect.poll(async () => (await proof(page)).spaceHomeRunning).toBe(1);
      const add = app.getByRole('button', { name: 'Add label', exact: true });
      await expect(add).toBeHidden();
      const title = app.locator('.page-mobile-title:visible');
      const height = () => title.evaluate((node) => node.getBoundingClientRect().height);
      await page.evaluate(() => document.fonts.ready.then(() => undefined));
      const body = app.locator('iframe');
      const bodyTop = () => body.evaluate((node) => node.getBoundingClientRect().top);
      const before = await height();
      const top = await bodyTop();
      expect(before).toBeGreaterThan(0);
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(`title-${width}-${theme}-pending.png`) });
      await run(page, 'releaseProjectRead');
      await expect(add).toBeVisible();
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(`title-${width}-${theme}-ready.png`) });
      expect(await height()).toBe(before);
      expect(await bodyTop()).toBe(top);

      // The row clips its leading separator. A button can have a full bounding box but lose
      // its left border and inset focus ring to that clip (#7757).
      await add.focus();
      await expect(add).toHaveCSS('outline-style', 'solid');
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(`title-${width}-${theme}-focus.png`) });
      expect(
        await add.evaluate((button) => {
          const { left, top, height } = button.getBoundingClientRect();
          return button.contains(document.elementFromPoint(left + 0.5, top + height / 2));
        }),
      ).toBe(true);
    });

test('leaving a page while its list read waits cancels that read', async ({ page }) => {
  await open(page, 1440, 'light', { deepLink: true, slowRead: true });
  await expect.poll(async () => (await proof(page)).spaceHomeRunning).toBe(1);
  await expect(labels(page)).toHaveCount(0);
  await backToPageList(page);
  await expect.poll(async () => (await proof(page)).spaceHomeAborted).toBe(1);
  expect((await proof(page)).spaceHomeRunning).toBe(0);
});

test('arriving from the list shows the labels with no read, and the picker refreshes behind what it shows', async ({
  page,
}) => {
  await open(page);
  await expect(labelNames(page)).toHaveText(tags(['alpha', 'beta']));
  expect(await reads(page)).toBe(0);
  await openPicker(page);
  await expect.poll(() => reads(page)).toBe(1);
});

test('a viewer who cannot write projects sees no labels, Projects… or Pin', async ({ page }) => {
  await page.goto('/');
  await run(page, 'mount', {});
  await expect(page.frameLocator('#ask-page-fixture iframe').locator('#selected')).toBeVisible();
  await expect(labels(page)).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Add label', exact: true })).toHaveCount(0);
  await expect(page.locator('.page-meta-owner')).toHaveCount(0);
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await expect(page.getByRole('menuitem', { name: 'Projects…' })).toHaveCount(0);
  await expect(page.getByRole('menuitem', { name: /^(Pin to top|Unpin)$/ })).toHaveCount(0);
});

for (const width of [1440, 390])
  test(`More pins and unpins the page at ${width}`, async ({ page }) => {
    const header = await open(page, width);
    // Pin left the page header for the page menu (#6652).
    await expect(header.locator('.page-header-pin')).toHaveCount(0);
    await (await pageAction(header, text.pageList.pinItem)).click();
    await expect
      .poll(async () => (await pins(page)).map((request) => request.pinned))
      .toEqual([true]);
    await (await pageAction(header, text.pageList.unpinItem)).click();
    await expect
      .poll(async () => (await pins(page)).map((request) => request.pinned))
      .toEqual([true, false]);
    expect(await noOverflow(page)).toBe(true);
  });

test('a phone keeps its title readable', async ({ page }) => {
  const header = await open(page, 390);
  await expect(header.locator('.page-mobile-title h1')).toHaveText('Live shared page');
  expect(await noOverflow(page)).toBe(true);
});

test('More says why a pin was refused, keeps the page unpinned, and hides Pin when archived', async ({
  page,
}) => {
  const host = page.locator('#ask-page-fixture');
  await open(page, 390, 'light', { pinFail: 'CAPACITY' });
  const layout = () =>
    page.evaluate(() => {
      const frame = document.querySelector('#ask-page-fixture iframe');
      const menu = frame?.closest('.tmt-ui-shell')?.querySelector('.tmt-ui-module-menu');
      if (!menu || !frame) throw new Error('The page fixture needs its shell and frame.');
      return {
        menuHeight: menu.getBoundingClientRect().height,
        frame: frame.getBoundingClientRect().top,
      };
    });
  const beforeNotice = await layout();
  await (await pageAction(host, text.pageList.pinItem)).click();
  const notice = page.locator('.page-pin-notice [role="alert"]');
  await expect(notice).toBeVisible();
  await expect(notice).toContainText(text.pageList.pinFull);
  const noticeBox = await notice.boundingBox();
  expect(noticeBox).not.toBeNull();
  const withNotice = await layout();
  // The phone child tree lives in the closed drawer, not a content-offset tab strip.
  expect(beforeNotice.menuHeight).toBe(0);
  expect(withNotice.menuHeight).toBe(0);
  // The page moves down by the notice and by the projects' failure mark under the title, which
  // holds the same words without the alert role; nothing covers the page (#6652).
  const mark = page.locator('.page-attention[data-attention="projects"]');
  const markBox = (await mark.boundingBox())!;
  expect(withNotice.frame).toBeCloseTo(beforeNotice.frame + noticeBox!.height + markBox.height, 0);
  await expect(page.getByRole('alert')).toHaveCount(1);
  await expect(page.locator('.page-attention[data-attention="projects"]')).not.toHaveAttribute(
    'role',
    'alert',
  );
  await pageAction(host, text.pageList.pinItem);
  await expect(
    page.getByRole('menuitem', { name: text.pageList.unpinItem, exact: true }),
  ).toHaveCount(0);
  await page.keyboard.press('Escape');
  expect((await pins(page)).map((request) => request.pinned)).toEqual([true]);
  // A successful retry uses the unchanged pin state and clears the readable refusal.
  await (await pageAction(host, text.pageList.pinItem)).click();
  await expect(notice).toHaveCount(0);
  await pageAction(host, text.pageList.unpinItem);
  await page.keyboard.press('Escape');
  expect((await pins(page)).map((request) => request.pinned)).toEqual([true, true]);

  await open(page, 390, 'light', { pinFail: 'CAPACITY' });
  await (await pageAction(host, text.pageList.pinItem)).click();
  await expect(notice).toBeVisible();
  await notice.getByRole('button', { name: 'Close', exact: true }).click();
  await expect(notice).toHaveCount(0);
  await expect(host.locator('.page-attention[data-attention="projects"]')).toHaveCount(0);
  expect(await layout()).toEqual(beforeNotice);

  await open(page, 390, 'light', { pinFail: 'CAPACITY' });
  await (await pageAction(host, text.pageList.pinItem)).click();
  await expect(notice).toBeVisible();
  await run(page, 'navigateHome');
  await expect(notice).toHaveCount(0);

  await open(page, 1440);
  await run(page, 'archive');
  await page.getByRole('button', { name: 'More', exact: true }).click();
  await expect(page.getByRole('menuitem', { name: /^(Pin to top|Unpin)$/ })).toHaveCount(0);
});
