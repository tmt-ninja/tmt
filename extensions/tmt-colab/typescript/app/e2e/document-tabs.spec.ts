import { expect, test, type Locator, type Page } from '@playwright/test';
import { backToPageList, homeList, openModuleNavigation } from '../test/home-list.js';
import { reviewScreenshot } from './captures.js';

// Document tabs (#7522): the address owns the set, a tab opens behind the current page, and only
// the page on screen holds a connection.
const fixture = '/test/document-tabs-browser.tsx';
const id = (n: number) => `c010000${n}-1111-4111-8111-000000000001`;
const [gui, chat, core, release] = [1, 2, 3, 4].map(id) as [string, string, string, string];
const at = (page: string, tabs?: string) => `/colab/pages/${page}${tabs ? `?tabs=${tabs}` : ''}`;

const list = (tabs?: string) => `/colab/work/list${tabs ? `?tabs=${tabs}` : ''}`;

async function mount(page: Page, url: string, unread?: string) {
  await page.goto('/');
  const origin = new URL(page.url()).origin;
  await page.route('**/colab/renderer.html', async (route) =>
    route.fulfill({ response: await route.fetch({ url: `${origin}/renderer.html` }) }),
  );
  await page.evaluate(
    async ({ fixture, url, unread }) => (await import(fixture)).mountTabs(url, unread),
    { fixture, url, unread },
  );
}
test.afterEach(async ({ page }) => {
  await page.unrouteAll({ behavior: 'wait' });
});
const connections = (page: Page) =>
  page.evaluate(async (fixture) => (await import(fixture)).connections(), fixture);
const here = (page: Page) =>
  page.evaluate(() => decodeURIComponent(location.pathname + location.search));
const body = (page: Page, title: string) =>
  page.frameLocator('#tabs-fixture iframe').getByText(`Body of ${title}`);
const tabs = (page: Page) => page.getByRole('tablist', { name: 'Open pages' }).getByRole('tab');
const tab = (page: Page, name: string) =>
  page.getByRole('tablist', { name: 'Open pages' }).getByRole('tab', { name });

for (const theme of ['light', 'dark'] as const)
  test(`pages open, switch and close as tabs (${theme})`, async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    await mount(page, at(gui));
    await expect(body(page, 'GUI squad board')).toBeVisible();
    await expect(tabs(page)).toHaveCount(0);

    // The team tree's row action opens a tab behind this page; nothing connects to it.
    const menu = await openModuleNavigation(page);
    const row = menu.locator('li[data-menu-item="team:' + core + '"]');
    await row.locator(':scope > a').hover();
    await row.getByRole('button', { name: 'Open in new tab' }).click();
    await expect(tabs(page)).toHaveCount(2);
    await expect.poll(() => here(page)).toBe(at(gui, `-,${core}`));
    await page.keyboard.press('Escape');
    expect(await connections(page)).toEqual({
      opened: ['GUI squad board'],
      live: ['GUI squad board'],
    });

    // The strip takes the title's place in the bar, on the bar's own row.
    const strip = (await page.getByRole('tablist', { name: 'Open pages' }).boundingBox())!;
    const bar = (await page.locator('.tmt-ui-topbar:visible').boundingBox())!;
    expect(strip.y).toBeGreaterThanOrEqual(bar.y);
    expect(strip.y + strip.height).toBeLessThanOrEqual(bar.y + bar.height);
    // The app's own icon size does not reach the tabs' marks.
    const mark = (await tab(page, 'Core decisions').locator('svg').first().boundingBox())!;
    expect([mark.width, mark.height]).toEqual([14, 14]);
    await reviewScreenshot(page, `7522-tabs-1440-${theme}.png`);

    // Hover keeps the tab's own neutral colours, not the app's link colour for plain buttons.
    const colour = (target: Locator) =>
      target.evaluate((element) => getComputedStyle(element).color);
    const close = tab(page, 'Core decisions').getByRole('button', { name: 'Close Core' });
    await tab(page, 'Core decisions').hover();
    await close.hover();
    await expect.poll(() => colour(close)).toBe(await colour(tab(page, 'GUI squad board')));
    await reviewScreenshot(page, `7522-tabs-1440-hover-${theme}.png`);

    // Choosing it connects that page and closes the one left.
    await tab(page, 'Core decisions').click();
    await expect(body(page, 'Core decisions')).toBeVisible();
    await expect(tab(page, 'Core decisions')).toHaveAttribute('aria-selected', 'true');
    await expect.poll(() => here(page)).toBe(at(core, `${gui},-`));
    await expect.poll(async () => (await connections(page)).live).toEqual(['Core decisions']);

    // Back returns to the page with the tabs as they were.
    await page.goBack();
    await expect(body(page, 'GUI squad board')).toBeVisible();
    await expect(tabs(page)).toHaveText([/GUI squad board/, /Core decisions/]);
    await expect.poll(async () => (await connections(page)).live).toEqual(['GUI squad board']);

    // The list shows them too, with no page on screen, and coming Back keeps them.
    await backToPageList(page);
    await expect(tabs(page)).toHaveText([/GUI squad board/, /Core decisions/]);
    await expect(page.locator('[role="tab"][data-document-tab][aria-selected="true"]')).toHaveCount(
      0,
    );
    while (!(await here(page)).startsWith('/colab/pages/')) await page.goBack();
    await expect(tabs(page)).toHaveCount(2);

    // Closing the current tab shows its neighbour; the last page alone has no strip.
    await tab(page, 'GUI squad board').getByRole('button', { name: 'Close GUI' }).click();
    await expect(body(page, 'Core decisions')).toBeVisible();
    await expect(tabs(page)).toHaveCount(0);
    await expect.poll(() => here(page)).toBe(at(core));
  });

test('Cmd/Ctrl-click and Cmd/Ctrl+Enter on tree rows open several tabs, the menu staying open', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, at(release));
  await expect(body(page, 'Release plan')).toBeVisible();
  const menu = await openModuleNavigation(page);
  const row = (key: string) => menu.locator(`li[data-menu-item="${key}"] > a`);
  await row(`team:${core}`).click({ modifiers: ['ControlOrMeta'] });
  await expect.poll(() => here(page)).toBe(at(release, `-,${core}`));
  await expect(menu).toBeVisible();
  // The same from the keyboard, on the row that has focus.
  await row(`team:${gui}`).focus();
  await page.keyboard.press('ControlOrMeta+Enter');
  await expect.poll(() => here(page)).toBe(at(release, `-,${core},${gui}`));
  await expect(menu).toBeVisible();
  await expect(row(`team:${gui}`)).toBeFocused();
  // Nothing connected to them, and the browser opened no tab of its own.
  expect((await connections(page)).opened).toEqual(['Release plan']);
  expect(page.context().pages()).toHaveLength(1);
});

test('Cmd/Ctrl-click on a page link opens a tab; a click keeps the other tabs', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, at(chat, `-,${core}`));
  await expect(body(page, 'Chat panel follow-ups')).toBeVisible();
  const related = page.getByRole('region', { name: 'Related' });
  const link = related.getByRole('link', { name: /GUI squad board/ });
  await link.click({ modifiers: ['ControlOrMeta'] });
  await expect.poll(() => here(page)).toBe(at(chat, `-,${core},${gui}`));
  expect((await connections(page)).opened).toEqual(['Chat panel follow-ups']);
  expect(page.context().pages()).toHaveLength(1);

  // A plain click shows the page in the tab it already has, without loading the app again.
  await page.evaluate(() => Object.assign(window, { sameDocument: true }));
  await link.click();
  await expect(body(page, 'GUI squad board')).toBeVisible();
  await expect.poll(() => here(page)).toBe(at(gui, `${chat},${core},-`));

  // A page with no tab of its own takes the place of the one on screen.
  await related.getByRole('link', { name: /Release plan/ }).click();
  await expect(body(page, 'Release plan')).toBeVisible();
  await expect.poll(() => here(page)).toBe(at(release, `${chat},${core},-`));
  expect(await page.evaluate(() => 'sameDocument' in window)).toBe(true);
});

test('a page list link opens a tab behind the list, and the strip shows it (#8723)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, list());
  const link = (name: string) => homeList(page).getByRole('link', { name, exact: true }).first();
  await expect(link('Core decisions')).toBeVisible();
  await expect(tabs(page)).toHaveCount(0);
  await link('Core decisions').click({ modifiers: ['ControlOrMeta'] });
  await expect(tabs(page)).toHaveText([/Core decisions/]);
  await expect.poll(() => here(page)).toBe(list(core));
  // The same from the keyboard, and from the row's own action.
  await link('Release plan').focus();
  await page.keyboard.press('ControlOrMeta+Enter');
  await expect.poll(() => here(page)).toBe(list(`${core},${release}`));
  await expect(link('Release plan')).toBeFocused();
  const own = page.getByRole('button', { name: 'Open GUI squad board in a new tab' }).first();
  await link('GUI squad board').hover();
  await own.click();
  await expect.poll(() => here(page)).toBe(list(`${core},${release},${gui}`));
  // Nothing connected to them, and the browser opened no tab of its own.
  expect((await connections(page)).opened).toEqual([]);
  expect(page.context().pages()).toHaveLength(1);
  // A tab closes there, and opens its page with the others beside it.
  await tab(page, 'Release plan').hover();
  await tab(page, 'Release plan').getByRole('button', { name: 'Close Release plan' }).click();
  await expect.poll(() => here(page)).toBe(list(`${core},${gui}`));
  await tab(page, 'GUI squad board').click();
  await expect(body(page, 'GUI squad board')).toBeVisible();
  await expect.poll(() => here(page)).toBe(at(gui, `${core},-`));
});

test('the sticky list controls clear the open tabs (#8723)', async ({ page }) => {
  for (const [width, height] of [
    [1440, 500],
    [390, 500],
  ] as const) {
    await page.setViewportSize({ width, height });
    await mount(page, list(`${core},${release}`));
    const home = page.locator('[data-page-list]');
    await expect(
      homeList(page).getByRole('link', { name: 'Core decisions' }).first(),
    ).toBeVisible();
    await home.evaluate((node) => (node.scrollTop = node.scrollHeight));
    await expect(home).toHaveAttribute('data-compact', '');
    const strip = (await page.locator('#tabs-fixture .tmt-ui-document-tabs').boundingBox())!;
    const search = (await home.locator('.page-list-search').boundingBox())!;
    const controls = (await home.locator('.page-list-controls').boundingBox())!;
    expect(search.y).toBeGreaterThanOrEqual(strip.y + strip.height);
    // The search starts on the column's edge, where the table does.
    const rows = (await home.getByRole('grid').first().boundingBox())!;
    expect(Math.abs(search.x - rows.x)).toBeLessThanOrEqual(1);
    // It turned compact as it reached that place, so the row did not jump there.
    const top = await home.evaluate((node) => {
      const boundary = node.querySelector('.page-list-controls-boundary')!;
      return boundary.getBoundingClientRect().bottom - node.getBoundingClientRect().top;
    });
    expect(top).toBeLessThanOrEqual(controls.y);
  }
});

test('the page left for the list keeps its tab, whose place the next page takes (#8723)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, at(chat, `${gui},-,${core}`));
  await expect(body(page, 'Chat panel follow-ups')).toBeVisible();
  await backToPageList(page);
  await expect(tabs(page)).toHaveText([/GUI squad board/, /Chat panel/, /Core decisions/]);
  await expect.poll(() => here(page)).toContain(`tabs=${gui},-${chat},${core}`);
  // The address says so without the window's memory, as after a reload.
  await mount(page, await here(page));
  await expect(tabs(page)).toHaveText([/GUI squad board/, /Chat panel/, /Core decisions/]);
  await homeList(page).getByRole('link', { name: 'Release plan', exact: true }).first().click();
  await expect(body(page, 'Release plan')).toBeVisible();
  await expect.poll(() => here(page)).toBe(at(release, `${gui},-,${core}`));
});

test('Work links open tabs behind Work (#8723)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, '/colab/?work=home');
  const link = page.locator('[data-work-home]').getByRole('link', { name: 'GUI squad board' });
  await link.first().click({ modifiers: ['ControlOrMeta'] });
  await expect(tabs(page)).toHaveText([/GUI squad board/]);
  await expect.poll(() => here(page)).toBe(`/colab/?work=home&tabs=${gui}`);
  expect(page.context().pages()).toHaveLength(1);
  expect((await connections(page)).opened).toEqual([]);
});

test('the keyboard stays on the strip when it changes the page (#8723)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, at(gui, `-,${chat},${core}`));
  await expect(body(page, 'GUI squad board')).toBeVisible();
  await tab(page, 'GUI squad board').focus();
  await page.keyboard.press('ArrowRight');
  await page.keyboard.press('Enter');
  await expect(body(page, 'Chat panel follow-ups')).toBeVisible();
  await expect(tab(page, 'Chat panel follow-ups')).toBeFocused();
  // Closing the page on screen shows its neighbour, which takes the focus.
  await page.keyboard.press('Delete');
  await expect(body(page, 'Core decisions')).toBeVisible();
  await expect(tab(page, 'Core decisions')).toBeFocused();
});

test('closing a page in the phone sheet keeps the focus in the sheet (#8746)', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 844 });
  await mount(page, at(gui, `-,${chat},${core},${release}`));
  await expect(body(page, 'GUI squad board')).toBeVisible();
  await page.getByRole('button', { name: '4 tabs' }).click();
  const sheet = page.getByRole('dialog');
  const close = (name: string) => sheet.getByRole('button', { name: `Close ${name}` });
  // The row that takes its place, then the one before it at the end of the list.
  await close('Core decisions').press('Enter');
  await expect(sheet).toHaveAccessibleName('3 tabs');
  await expect(close('Release plan')).toBeFocused();
  await page.keyboard.press('Enter');
  await expect(sheet).toHaveAccessibleName('2 tabs');
  await expect(close('Chat panel follow-ups')).toBeFocused();
  await page.keyboard.press('Shift+Tab');
  await expect(
    sheet.getByRole('button', { name: 'Chat panel follow-ups', exact: true }),
  ).toBeFocused();
});

test('a page that cannot open keeps the other tabs in reach (#8723)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await page.evaluate(
    async ({ app, url }) => (await import(app)).mountHostApp(url, undefined, true),
    { app: '/test/spa-links-browser.tsx', url: at(id(0), `${gui},-,${core}`) },
  );
  await expect(page.locator('main').getByRole('heading', { level: 2 })).toBeVisible();
  // The page that failed is the selected tab; pages the list does not hold claim no title.
  await expect(tabs(page)).toHaveCount(3);
  await expect(tabs(page).nth(1)).toHaveAttribute('aria-selected', 'true');
  await expect(tabs(page).first()).toHaveText('Unknown page');
  await tabs(page).nth(2).click();
  await expect.poll(() => here(page)).toBe(at(core, `${gui},${id(0)},-`));
});

test('the address of a deleted page keeps the other tabs in reach (#8723)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, `/colab/p/${id(0).slice(0, 8)}?tabs=${gui},-,${core}`);
  await expect(page.getByRole('heading', { name: 'This page was deleted' })).toBeVisible();
  await expect(tabs(page)).toHaveText([/GUI squad board/, /Core decisions/]);
  await tab(page, 'Core decisions').click();
  await expect(body(page, 'Core decisions')).toBeVisible();
  await expect.poll(() => here(page)).toBe(at(core, `${gui},-`));
});

test('a page whose title is not read yet is named by its number (#8723)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, `/colab/p/${id(0).slice(0, 8)}?tabs=${gui},-,${core}`, core);
  await expect(tabs(page)).toHaveText([/GUI squad board/, /W-3/]);
});

test('pages left behind leave memory', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, at(gui, `-,${chat},${core}`));
  await expect(body(page, 'GUI squad board')).toBeVisible();
  const session = await page.context().newCDPSession(page);
  const held = async () => {
    await session.send('HeapProfiler.collectGarbage');
    return page.evaluate(async (fixture) => (await import(fixture)).held(), fixture);
  };
  const openNine = async () => {
    for (let turn = 0; turn < 3; turn += 1)
      for (const title of ['Chat panel follow-ups', 'Core decisions', 'GUI squad board']) {
        await tab(page, title).click();
        await expect(body(page, title)).toBeVisible();
      }
  };
  // Three pages may stay, however many were opened: the one on screen, the one just left, and the
  // first one opened. The page view stays mounted from page to page, and its callbacks keep the last
  // two until their inputs change.
  await openNine();
  expect((await connections(page)).opened).toHaveLength(10);
  await expect.poll(held).toBeLessThanOrEqual(3);
  const afterTen = await held();
  await openNine();
  expect((await connections(page)).opened).toHaveLength(19);
  await expect.poll(held).toBeLessThanOrEqual(afterTen);
});

test('a pasted address restores the tabs and drops a malformed set', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, at(core, `${gui},-,${chat}`));
  await expect(tabs(page)).toHaveText([/GUI squad board/, /Core decisions/, /Chat panel/]);
  await expect(tab(page, 'Chat panel follow-ups')).toContainText('needs you');
  expect((await connections(page)).opened).toEqual(['Core decisions']);
  await mount(page, at(core, `${gui},../settings`));
  await expect(body(page, 'Core decisions')).toBeVisible();
  await expect(tabs(page)).toHaveCount(0);
});

for (const theme of ['light', 'dark'] as const)
  test(`nine tabs cut long titles and keep the rest behind one list (${theme})`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    const long = id(5);
    await mount(page, at(gui, ['-', long, ...[2, 3, 4, 6, 7, 8, 9].map(id)].join(',')));
    await expect(body(page, 'GUI squad board')).toBeVisible();
    // A tab is as wide as its title up to a limit, where the title ends in an ellipsis.
    const cut = tab(page, 'Go rewrite');
    const widths = await tabs(page).evaluateAll((all) =>
      all.map((one) => one.getBoundingClientRect().width),
    );
    expect(Math.max(...widths)).toBe(184);
    expect(await cut.evaluate((one) => one.getBoundingClientRect().width)).toBe(184);
    expect(Math.min(...widths)).toBeLessThan(150);
    const title = cut.locator('.tmt-ui-document-tab-title');
    await expect(title).toHaveCSS('text-overflow', 'ellipsis');
    expect(await title.evaluate((one) => one.scrollWidth > one.clientWidth)).toBe(true);
    const hidden = 9 - widths.length;
    expect(hidden).toBeGreaterThan(0);
    const more = page.getByRole('button', { name: new RegExp(`^${hidden} more tab`) });
    await expect(more).toBeInViewport({ ratio: 1 });
    await more.click();
    const list = page.getByRole('list', { name: new RegExp(`^${hidden} more tab`) });
    await expect(list).toBeInViewport({ ratio: 1 });
    await expect(list.getByRole('button', { name: /^Close (?!others)/ })).toHaveCount(hidden);
    await reviewScreenshot(page, `7522-tabs-1440-more-${theme}.png`);
    // A page chosen there shows, and its tab joins the strip.
    await list.getByRole('button', { name: /^Install checks/ }).click();
    await expect(body(page, 'Install checks')).toBeVisible();
    await expect(tab(page, 'Install checks')).toHaveAttribute('aria-selected', 'true');
  });

for (const theme of ['light', 'dark'] as const)
  test(`a phone shows one count button and its list (${theme})`, async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.emulateMedia({ colorScheme: theme });
    await mount(page, at(gui, `-,${chat},${core}`));
    await expect(body(page, 'GUI squad board')).toBeVisible();
    await expect(tabs(page)).toHaveCount(0);
    const count = page.getByRole('button', { name: '3 tabs' });
    await expect(count).toBeInViewport({ ratio: 1 });
    await reviewScreenshot(page, `7522-tabs-390-${theme}.png`);
    await count.click();
    const sheet = page.getByRole('dialog', { name: '3 tabs' });
    await expect(sheet).toBeInViewport({ ratio: 1 });
    // Titles start on one edge, beside an icon or an agent's mark.
    const starts = await sheet
      .locator('.tmt-ui-document-tab-title')
      .evaluateAll((nodes) => nodes.map((node) => Math.round(node.getBoundingClientRect().left)));
    expect(starts).toHaveLength(3);
    expect(new Set(starts).size).toBe(1);
    await reviewScreenshot(page, `7522-tabs-390-open-${theme}.png`);
    // The heading row is one line of text: the app's plain-button padding does not reach it.
    const others = (await sheet.getByRole('button', { name: 'Close others' }).boundingBox())!;
    expect(others.height).toBeLessThanOrEqual(24);
    await sheet.getByRole('button', { name: 'Close Core decisions' }).click();
    await expect.poll(() => here(page)).toBe(at(gui, `-,${chat}`));
    await page
      .getByRole('dialog', { name: '2 tabs' })
      .getByRole('button', { name: 'Chat panel follow-ups', exact: true })
      .click();
    await expect(body(page, 'Chat panel follow-ups')).toBeVisible();
    await expect
      .poll(async () => (await connections(page)).live)
      .toEqual(['Chat panel follow-ups']);
  });
