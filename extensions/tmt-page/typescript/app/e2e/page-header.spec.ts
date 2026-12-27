import { expect, test, type Page } from '@playwright/test';
import { capturePath } from './captures.js';
import { moreAction, pendingDot } from '../test/page-actions.js';
import { readFileSync } from 'node:fs';

/**
 * The shell keeps Search and page attention. The rail opens Chat. More beside the title
 * opens Comments, Resources and pending targets.
 */
const fixture = '/test/ask-page-browser.tsx';
for (const width of [390, 1440])
  for (const theme of ['light', 'dark'] as const) {
    test(`a long header suffix stays on one line at ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 844 });
      await page.emulateMedia({ colorScheme: theme });
      await page.goto('/');
      await page.evaluate(async () => {
        const path = '/test/header-suffix-browser.tsx';
        await (await import(path)).mountHeaderSuffix();
      });
      const header = page.locator('#header-suffix-fixture header');
      const title = header.getByRole('heading', { name: 'Release plan' });
      const suffix = header.locator('.tmt-ui-heading-suffix > span');
      await expect(title).toBeVisible();
      await expect(suffix).toBeVisible();
      await header.screenshot({ path: await capturePath(`6070-header-${width}-${theme}.png`) });
      const geometry = await suffix.evaluate((node) => ({
        height: node.getBoundingClientRect().height,
        lineHeight: parseFloat(getComputedStyle(node).lineHeight),
        left: node.getBoundingClientRect().left,
        right: node.getBoundingClientRect().right,
        headerRight: node.closest('header')!.getBoundingClientRect().right,
      }));
      expect(geometry.height).toBeLessThanOrEqual(geometry.lineHeight * 1.5);
      expect(geometry.right).toBeLessThanOrEqual(geometry.headerRight);
      expect(await title.evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
    });
  }
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );

async function open(
  page: Page,
  width: number,
  theme: 'light' | 'dark',
  options: { shared?: boolean; remoteOffline?: boolean; waiting?: boolean } = {},
) {
  await page.setViewportSize({ width, height: 900 });
  await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
  await page.goto('/');
  await run(page, 'mount', { shared: options.shared, remoteOffline: options.remoteOffline });
  if (options.waiting) {
    await run(page, 'review', { sections: 2 });
    await expect(page.locator('[data-inline-review]').first()).not.toHaveAttribute('data-detached');
  } else {
    await expect(page.frameLocator('#ask-page-fixture iframe').locator('#selected')).toBeVisible();
  }
}
/** The bar's page entries from left to right, by accessible name. */
const names = (page: Page) =>
  page.evaluate(() => {
    // The fixture keeps a hidden earlier router beside the live one.
    const bar = [...document.querySelectorAll('.tmt-ui-topbar')].find(
      (node) => node.getBoundingClientRect().width > 0,
    )!;
    const entries = [
      ...bar.querySelectorAll<HTMLElement>(
        '.needs-you-header-trigger, .page-attention, .page-header-actions button',
      ),
    ];
    return entries
      .filter((node) => node.getBoundingClientRect().width > 1)
      .sort((a, b) => a.getBoundingClientRect().left - b.getBoundingClientRect().left)
      .map((node) => node.getAttribute('aria-label') ?? node.textContent!.trim());
  });

test('More groups the admitted page actions with the proposal labels', async ({ page }) => {
  await open(page, 1440, 'light', { shared: true });
  await page.getByRole('button', { name: 'More', exact: true }).click();
  const menu = page.locator('.tmt-ui-menu-surface[open]');
  await expect(menu).toBeVisible();
  for (const label of ['Organize', 'Content', 'Page']) {
    await expect(menu.getByText(label, { exact: true })).toBeVisible();
  }
  await expect(menu.getByRole('menuitem', { name: /^Comments/ })).toBeVisible();
  await expect(menu.getByRole('menuitem', { name: /^Resources/ })).toBeVisible();
  await expect(menu.getByRole('menuitem', { name: /^Share…/ })).toHaveCount(0);
  await expect(menu.getByRole('menuitem', { name: /creator/i })).toHaveCount(0);
  await expect(menu.getByRole('menuitem', { name: /^Theme/ })).toHaveCount(0);
  await expect(menu.getByRole('menuitem', { name: /^Remote/ })).toHaveCount(0);
});

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`page actions share the existing header menu at ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await page.goto('/');
      await page.evaluate(async () => {
        const fixture = '/test/page-move-browser.tsx';
        (await import(fixture)).mountMove();
      });
      const more = page.getByRole('button', { name: 'More', exact: true });
      await expect(more).toHaveCount(1);
      await more.click();
      const menu = page.locator('.tmt-ui-menu-surface[open]');
      await expect(menu.getByRole('menuitem', { name: 'Put under a page…' })).toBeVisible();
      await expect(menu.getByRole('menuitem', { name: 'Archive…' })).toHaveAttribute(
        'data-separated',
        'true',
      );
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(`6057-6058-header-${width}-${theme}.png`) });
    });

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`Archive is in the existing More menu at ${width} ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await page.goto('/');
      await run(page, 'mount', { projects: { names: ['Product'], current: ['Product'] } });
      await expect(
        page.frameLocator('#ask-page-fixture iframe').locator('#selected'),
      ).toBeVisible();
      await expect(page.getByRole('button', { name: 'More', exact: true })).toHaveCount(1);
      await page.getByRole('button', { name: 'More', exact: true }).click();
      const menu = page.locator('.tmt-ui-menu-surface[open]');
      const archive = menu.getByRole('menuitem', { name: 'Archive…', exact: true });
      await expect(archive).toBeVisible();
      await expect(archive).toHaveAttribute('data-separated', 'true');
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(`6057-header-menu-${width}-${theme}.png`) });
      await archive.click();
      const dialog = page.getByRole('dialog');
      await expect(dialog).toContainText('An archived page stays readable');
      await dialog.getByRole('button', { name: 'Cancel' }).click();
      await expect(dialog).toHaveCount(0);
    });

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const) {
    test(`idle: the bar shows no state and no page actions at ${width} ${theme}`, async ({
      page,
    }) => {
      await open(page, width, theme);
      const header = page.locator('.tmt-ui-topbar:visible');
      await expect(header.locator('.page-attention')).toHaveCount(0);
      await expect(header.locator('.needs-you-header-trigger')).toHaveCount(0);
      // Nothing waits and nothing shows; no Remote chip and no access chip.
      await expect(header.getByText('Nothing waits')).toBeHidden();
      await expect(header.locator('.remote-header-chip')).toHaveCount(0);
      // Search is in the pill's menu. More stays beside the visible page title.
      expect(await names(page)).toEqual([]);
      await expect(moreAction(page)).toBeVisible();
      await expect(header.getByRole('button', { name: /^tmt · / })).toBeVisible();
      await expect(header.getByRole('button', { name: 'Search TMT', exact: true })).toHaveCount(0);
      await expect(header.locator('.page-connection')).toHaveText('Private · Live');
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(`header-idle-${width}-${theme}.png`) });
    });

    test(`More signals two pending targets while the bar keeps Remote offline and Shared at ${width} ${theme}`, async ({
      page,
    }) => {
      await open(page, width, theme, { shared: true, remoteOffline: true, waiting: true });
      const header = page.locator('.tmt-ui-topbar:visible');
      await expect(pendingDot(page, 2)).toBeVisible();
      const offline = header.locator('.page-attention[data-attention="remote"]');
      const shared = header.locator('.page-attention[data-attention="shared"]');
      await expect(offline).toContainText('Remote offline');
      await expect(shared).toContainText('Shared');
      // A phone keeps the glyph and hides the word visually, never from the accessible name.
      if (width < 480)
        for (const mark of [offline, shared])
          expect(
            (await mark.locator('.page-attention-word').boundingBox())!.width,
          ).toBeLessThanOrEqual(1);
      else
        for (const mark of [offline, shared])
          expect((await mark.locator('.page-attention-word').boundingBox())!.width).toBeGreaterThan(
            1,
          );
      const order = await names(page);
      await expect(header.locator('.page-needs-dot')).toHaveCount(0);
      expect(order.join(' ')).toMatch(/^△.*◉/s);
      // More is beside the title while the title is on screen.
      expect(order).toHaveLength(2);
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(
        true,
      );
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(`header-waiting-${width}-${theme}.png`) });
    });

    test(`More groups page actions without Theme or Remote at ${width} ${theme}`, async ({
      page,
    }) => {
      await open(page, width, theme, { shared: true, remoteOffline: true });
      await page.getByRole('button', { name: 'More', exact: true }).click();
      const menu = page.locator('[data-slot="dropdown-menu-content"], .tmt-ui-menu-surface[open]');
      await expect(menu.first()).toBeVisible();
      const rows = await page
        .getByRole('menuitem')
        .or(page.getByRole('menuitemradio'))
        .allInnerTexts();
      await expect(page.locator('.tmt-ui-topbar:visible .page-connection')).toHaveText(
        'Link · Live',
      );
      expect(rows.map((row) => row.replace(/\s+/g, ' ').trim())).toEqual([
        'Comments 0',
        'Resources 0',
        'Questions…',
        'Source',
        'Export page',
        'Agent status',
        'Manage page',
        'About this page',
      ]);
      await expect(page.getByRole('menuitem', { name: /^Files/ })).toHaveCount(0);
      if (process.env.COLAB_CAPTURE_DIR)
        await page.screenshot({ path: capturePath(`header-more-${width}-${theme}.png`) });
    });
  }

/**
 * The shared top bar (#4841, #5237): Search first at the left, then the page's actions, then Theme and
 * the Remote link. The page title and work controls share the bar on desktop and scroll together on phones.
 */
test.describe('the shell bar', () => {
  async function mountPage(page: Page, options: { subpage?: boolean } = {}) {
    await page.goto('/');
    await run(page, 'mount', options);
    await expect(page.locator('.tmt-ui-shell-bar:visible .tmt-ui-topbar')).toBeVisible();
  }
  async function mountHome(page: Page, count = 3) {
    await page.goto('/');
    await page.evaluate(async (count) => {
      const path = '/test/remote-header-browser.tsx';
      await (await import(path)).mount({ home: true, count });
    }, count);
    await expect(page.locator('.tmt-ui-shell-bar:visible .tmt-ui-topbar')).toBeVisible();
  }
  // The quick-switcher fixture mounts the header with a search that is allowed to open.
  async function mountSwitcher(page: Page) {
    await page.route('**/src/main.tsx', (route) =>
      route.fulfill({ contentType: 'text/javascript', body: '' }),
    );
    await page.goto('/');
    await page.evaluate(async () => {
      const path = '/test/quick-switcher-browser.tsx';
      await (await import(path)).mount('page');
    });
    await expect(page.locator('.tmt-ui-shell-bar:visible .tmt-ui-topbar')).toBeVisible();
  }
  // The ask-page fixture keeps a hidden earlier router beside the live one.
  const bar = (page: Page) => page.locator('.tmt-ui-shell-bar:visible');
  // The bar's pill opens the menu, which holds Search, the theme and pairing (#7026).
  const pill = (page: Page) => bar(page).getByRole('button', { name: /^tmt · / });
  const menu = (page: Page) => page.locator('nav.tmt-ui-rail:visible');
  const openMenu = async (page: Page) => {
    if ((await pill(page).getAttribute('aria-expanded')) !== 'true') await pill(page).click();
    await expect(menu(page)).toBeVisible();
  };
  // Closed, the menu keeps its field in the tree: it still mirrors the dialog's state.
  const search = (page: Page) =>
    page
      .locator('nav.tmt-ui-rail')
      .getByRole('button', { name: 'Search TMT', exact: true, includeHidden: true });
  const dialog = (page: Page) => page.getByRole('dialog', { name: 'Search pages', exact: true });
  const views = [
    { width: 1440, scheme: 'light' },
    { width: 390, scheme: 'dark' },
  ] as const;

  for (const { width, scheme } of views) {
    const look = async (page: Page) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: scheme, reducedMotion: 'reduce' });
    };

    test(`the page title and work controls stay reachable at ${width} ${scheme}`, async ({
      page,
    }) => {
      await look(page);
      await mountPage(page, { subpage: true });
      // The bar repeats the page's title, then its status (#6611); the page keeps one heading, its
      // own title block.
      const title = bar(page).locator('.tmt-ui-topbar-title');
      await expect(title.locator('.tmt-ui-topbar-title-current')).toContainText('Live shared page');
      // This fixture's viewer receives no work facts: the bar shows no status chip (#6611).
      await expect(title.locator('.page-bar-status')).toHaveCount(0);
      await expect(page.getByRole('heading', { level: 1 })).toHaveCount(1);
      const visibleTitle = page.locator('.page-mobile-title:visible h1');
      await expect(visibleTitle).toBeVisible();
      await expect(visibleTitle).toHaveText('Live shared page');
      await expect(page.locator('.colab-title-row')).toHaveCount(0);
      await expect(bar(page).locator('.tmt-ui-brand, .tmt-ui-wordmark, .tmt-ui-mark')).toHaveCount(
        0,
      );
      // No row of work controls under the title (#6652); a viewer without work facts has no status
      // details either, and its sub-pages stay in the page menu.
      if (width <= 900)
        await expect(page.locator('#ask-page-fixture .tmt-ui-module-menu')).toBeHidden();
      await expect(page.locator('#ask-page-fixture .page-mobile-title .work-band')).toHaveCount(0);
      // The title scrolls with the page.
      const beforeScroll = (await visibleTitle.boundingBox())!.y;
      await page.evaluate(() => {
        document.querySelector<HTMLElement>('#ask-page-fixture .canvas')!.style.minHeight =
          '3000px';
        window.scrollTo(0, 400);
      });
      await expect.poll(() => page.evaluate(() => window.scrollY)).toBe(400);
      await expect
        .poll(async () => (await visibleTitle.boundingBox())!.y)
        .toBeLessThan(beforeScroll);
    });

    test(`the search opens from the shortcut once, with its key hint, and Escape returns focus at ${width} ${scheme}`, async ({
      page,
    }) => {
      await look(page);
      await mountSwitcher(page);
      await openMenu(page);
      const control = search(page);
      await expect(control).toBeVisible();
      // The menu owns the one Search control and the bar the one shortcut.
      await expect(
        page.getByRole('button', { name: 'Search TMT', exact: true }).locator('visible=true'),
      ).toHaveCount(1);
      await expect(control).toHaveAttribute('aria-keyshortcuts', /^(Meta|Control)\+K$/);
      await expect(control.locator('kbd')).toHaveText(/^(⌘K|Ctrl K)$/);
      await page.keyboard.press('Escape');
      const shortcut = await page.evaluate(() =>
        /Mac|iPhone|iPad|iPod/.test(navigator.platform) ? 'Meta+k' : 'Control+k',
      );
      // From anywhere: with nothing focused the shortcut opens one dialog, and Escape closes it.
      await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur());
      await page.keyboard.press(shortcut);
      await expect(dialog(page)).toHaveCount(1);
      await expect(dialog(page)).toBeVisible();
      // The control mirrors the switcher's open state (#5253).
      await expect(control).toHaveAttribute('aria-expanded', 'true');
      await page.keyboard.press('Escape');
      await expect(dialog(page)).toHaveCount(0);
      await expect(control).toHaveAttribute('aria-expanded', 'false');
      // Opened from the menu's field, the menu closes and Escape returns focus to the pill.
      await openMenu(page);
      await control.click();
      await expect(dialog(page)).toBeVisible();
      await page.keyboard.press('Escape');
      await expect(dialog(page)).toHaveCount(0);
      await expect(pill(page)).toBeFocused();
    });
  }

  test('Search leads the menu above Home, and the foot shows the theme and pairing at 1440', async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await mountHome(page);
    await openMenu(page);
    // The fixture keeps a hidden earlier shell beside the visible one: read the open menu's own.
    const control = menu(page).getByRole('button', { name: 'Search TMT', exact: true });
    const home = menu(page).locator('a[data-id="home"]');
    const [searchBox, homeBox] = await Promise.all(
      [control, home].map((node) => node.boundingBox()),
    );
    expect(searchBox!.y + searchBox!.height).toBeLessThan(homeBox!.y);
    await expect(menu(page).getByRole('group', { name: 'Theme', exact: true })).toBeVisible();
    await expect(menu(page).locator('.tmt-ui-rail-pairing')).toContainText('3 live sessions');
    await expect(page.locator('.remote-header-chip:visible')).toHaveCount(0);
    for (const name of [/^Theme/, /^Remote:/])
      await expect(bar(page).getByRole('button', { name })).toHaveCount(0);
  });

  test('the rail mark keeps its paint while a hidden shell shares the document', async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    // The home fixture leaves the real app mounted (hidden) beside the visible shell: two rails.
    await mountHome(page);
    const source = readFileSync(
      new URL('../../../../../design/browser-ui/src/brand/light-24.svg', import.meta.url),
      'utf8',
    );
    const shape = source.match(/<path[^>]* d="([^"]+)"/)![1]!;
    const result = await page.evaluate(() => {
      const marks = [...document.querySelectorAll<SVGElement>('.tmt-ui-shell-open-mark > svg')];
      const visible = marks.find((mark) => mark.getBoundingClientRect().width > 0)!;
      return {
        marks: marks.length,
        shapes: marks.map((mark) => mark.querySelector('path')!.getAttribute('d')),
        references: marks.flatMap((mark) => [...mark.innerHTML.matchAll(/url\(#[^)]+\)/g)]),
        ids: marks.flatMap((mark) => [...mark.querySelectorAll('[id]')].map((node) => node.id)),
        paint: {
          ink: getComputedStyle(visible.querySelector('.tmt-brand-mark-ink')!).fill,
          detail: getComputedStyle(visible.querySelector('.tmt-brand-mark-detail')!).fill,
          terminal: getComputedStyle(visible.querySelector('rect[fill="#f23b24"]')!).fill,
        },
      };
    });
    expect(result.marks).toBeGreaterThan(1);
    expect(result.shapes).toEqual(Array(result.marks).fill(shape));
    expect(result.references).toEqual([]);
    expect(result.ids).toEqual([]);
    expect(result.paint).toEqual({
      ink: 'rgb(22, 25, 27)',
      detail: 'rgb(255, 254, 248)',
      terminal: 'rgb(242, 59, 36)',
    });
  });

  test('at 390 the pill leads the bar and the menu fills the window', async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 900 });
    await mountHome(page);
    const box = (await pill(page).boundingBox())!;
    expect(box.x).toBeGreaterThan(0);
    expect(box.x + box.width).toBeLessThanOrEqual(390);
    await openMenu(page);
    expect((await menu(page).boundingBox())!.width).toBe(390 - 16);
    await expect(menu(page).locator('.tmt-ui-rail-pairing')).toContainText('3 live sessions');
  });

  for (const mount of [mountPage, mountHome])
    test(`the bar does not overflow at 320 (${mount.name})`, async ({ page }) => {
      await page.setViewportSize({ width: 320, height: 900 });
      await mount(page);
      expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(
        320,
      );
      expect(await bar(page).evaluate((node) => node.scrollWidth <= node.clientWidth)).toBe(true);
      const box = (await pill(page).boundingBox())!;
      expect(box.x).toBeGreaterThanOrEqual(0);
      expect(box.x + box.width).toBeLessThanOrEqual(320);
    });
});

test('the busiest page status and global controls fit at 320', async ({ page }) => {
  await open(page, 320, 'light', { shared: true, remoteOffline: true, waiting: true });
  const bar = page.locator('.tmt-ui-topbar:visible');
  const controls = [bar.getByRole('button', { name: /^tmt · / }), bar.locator('.page-header-meta')];
  const boxes = await Promise.all(controls.map((control) => control.boundingBox()));
  for (let i = 1; i < boxes.length; i++)
    expect(boxes[i]!.x).toBeGreaterThanOrEqual(boxes[i - 1]!.x + boxes[i - 1]!.width);
  expect(boxes.at(-1)!.x + boxes.at(-1)!.width).toBeLessThanOrEqual(320);
});

for (const width of [390, 1440])
  for (const theme of ['light', 'dark'] as const)
    test(`grouped More review capture ${width} ${theme}`, async ({ page }, info) => {
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
      await page.addInitScript((value) => {
        document.documentElement.dataset.theme = value;
      }, theme);
      await page.goto('/');
      await run(page, 'mount', {
        creator: true,
        attachments: true,
        projects: { names: ['design'], current: ['design'] },
      });
      await expect(
        page.frameLocator('#ask-page-fixture iframe').locator('#selected'),
      ).toBeVisible();
      const share = page.getByRole('button', { name: 'Share', exact: true });
      await expect(share).toBeInViewport();
      await expect(share).toHaveAccessibleDescription('Private · Live');
      await page.getByRole('button', { name: 'More', exact: true }).click();
      const menu = page.getByRole('menu', { name: 'More', exact: true });
      for (const label of ['Organize', 'Content', 'Page'])
        await expect(menu.getByRole('group', { name: label, exact: true })).toBeVisible();
      await expect(menu.getByRole('menuitem', { name: 'Files 0', exact: true })).toBeVisible();
      for (const name of [/^Comments\b/, /^Resources\b/, 'Files 0']) {
        const item = menu.getByRole('menuitem', { name, exact: true });
        const icon = await item.locator('.tmt-ui-menu-leading-icon > svg').boundingBox();
        const label = await item.locator('.tmt-ui-menu-label > span').first().boundingBox();
        expect(icon).not.toBeNull();
        expect(label).not.toBeNull();
        expect(icon!.width).toBe(16);
        expect(icon!.height).toBe(16);
        expect(
          Math.abs(icon!.y + icon!.height / 2 - label!.y - label!.height / 2),
          `${name}: icon ${JSON.stringify(icon)} label ${JSON.stringify(label)}`,
        ).toBeLessThanOrEqual(2);
      }
      const heading = menu.getByRole('group', { name: 'Organize' }).locator('.tmt-ui-menu-heading');
      await expect(heading).toHaveCSS('margin-top', '4px');
      await expect(heading).toHaveCSS('padding-top', '16px');
      await page.screenshot({ path: info.outputPath('open.png') });
      const files = menu.getByRole('menuitem', { name: 'Files 0', exact: true });
      await files.hover();
      await page.screenshot({ path: info.outputPath('hover.png') });
      await files.focus();
      await page.screenshot({ path: info.outputPath('focus.png') });
    });
