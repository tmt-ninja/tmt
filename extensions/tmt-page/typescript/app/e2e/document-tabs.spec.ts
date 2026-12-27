import { expect, test, type Locator, type Page } from '@playwright/test';
import { backToPageList, homeList, openModuleNavigation } from '../test/home-list.js';
import { reviewScreenshot } from './captures.js';

// Document tabs (#7522): the address owns the set, a tab opens behind the current page, and only
// the page on screen holds a connection.
const fixture = '/test/document-tabs-browser.tsx';
const id = (n: number) => `c01${String(n).padStart(5, '0')}-1111-4111-8111-000000000001`;
const [gui, chat, core, release] = [1, 2, 3, 4].map(id) as [string, string, string, string];
const at = (page: string, tabs?: string) => `/page/${page}${tabs ? `?tabs=${tabs}` : ''}`;

const list = (tabs?: string) => `/page/work/list${tabs ? `?tabs=${tabs}` : ''}`;

async function mount(page: Page, url: string, unread?: string) {
  await page.goto('/');
  const origin = new URL(page.url()).origin;
  await page.route('**/page/renderer.html', async (route) =>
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
    // One page has its tab too (#8814), with nothing to close; no second title stands beside it.
    await expect(tabs(page)).toHaveText([/GUI squad board/]);
    await expect(tab(page, 'GUI squad board').getByRole('button')).toHaveCount(0);
    await expect(page.locator('#tabs-fixture .tmt-ui-topbar-title-current')).toBeHidden();
    await reviewScreenshot(page, `8814-one-tab-1440-${theme}.png`);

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
    // The list and Work landing share the page prefix. Return through at most both entries.
    await page.goBack();
    if (new URL(page.url()).pathname === '/page/') await page.goBack();
    await expect.poll(() => here(page)).toBe(at(gui, `-,${core}`));
    await expect(body(page, 'GUI squad board')).toBeVisible();
    await expect(tabs(page)).toHaveCount(2);

    // Closing the current tab shows its neighbour, the last one, which stays.
    await tab(page, 'GUI squad board').getByRole('button', { name: 'Close GUI' }).click();
    await expect(body(page, 'Core decisions')).toBeVisible();
    await expect(tabs(page)).toHaveText([/Core decisions/]);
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

test('Cmd/Ctrl-click keeps a tab and an ordinary link replaces only the preview', async ({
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

  // The explicit GUI tab stays even when it is the one on screen.
  await expect(tab(page, 'GUI squad board')).toHaveAttribute('aria-description', 'Pinned tab');
  await expect(tab(page, 'Chat panel follow-ups')).toHaveAttribute('data-preview', '');
  await related.getByRole('link', { name: /Release plan/ }).click();
  await expect(body(page, 'Release plan')).toBeVisible();
  await expect.poll(() => here(page)).toBe(at(release, `${core},${gui},-`));
  await expect(tabs(page)).toHaveText([/Core decisions/, /GUI squad board/, /Release plan/]);
  await expect(tab(page, 'Release plan').locator('.tmt-ui-document-tab-title')).toHaveCSS(
    'font-style',
    'italic',
  );
  await expect(page.locator('[data-document-tab][data-preview]')).toHaveCount(1);
  expect(await page.evaluate(() => 'sameDocument' in window)).toBe(true);
});

test('pinning the preview keeps it across ordinary visits, unpinning makes it replaceable again', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, at(chat));
  await expect(body(page, 'Chat panel follow-ups')).toBeVisible();
  const pin = page.getByRole('button', { name: 'Pin tab', exact: true });
  const related = page.getByRole('region', { name: 'Related' });
  await pin.click();
  await expect(pin).toHaveAttribute('aria-pressed', 'true');
  await expect(page.locator('[data-document-tab][data-preview]')).toHaveCount(0);
  await related.getByRole('link', { name: /GUI squad board/ }).click();
  await expect(body(page, 'GUI squad board')).toBeVisible();
  await expect(tabs(page)).toHaveText([/Chat panel/, /GUI squad board/]);
  await expect(pin).toHaveAttribute('aria-pressed', 'false');
  await tab(page, 'Chat panel follow-ups').click();
  await expect(body(page, 'Chat panel follow-ups')).toBeVisible();
  await expect(pin).toHaveAttribute('aria-pressed', 'true');
  await pin.click();
  await expect(tab(page, 'Chat panel follow-ups')).toHaveAttribute('data-preview', '');
  await related.getByRole('link', { name: /GUI squad board/ }).click();
  await expect(body(page, 'GUI squad board')).toBeVisible();
  await related.getByRole('link', { name: /Release plan/ }).click();
  await expect(body(page, 'Release plan')).toBeVisible();
  await expect(tabs(page)).toHaveText([/GUI squad board/, /Release plan/]);
  await expect.poll(() => here(page)).toBe(at(release, `${gui},-`));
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
  await mount(page, '/page/?work=home');
  const link = page.locator('[data-work-home]').getByRole('link', { name: 'GUI squad board' });
  await link.first().click({ modifiers: ['ControlOrMeta'] });
  await expect(tabs(page)).toHaveText([/GUI squad board/]);
  await expect.poll(() => here(page)).toBe(`/page/?work=home&tabs=${gui}`);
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
  // The row's menu (#8819) stands between its name and its close button.
  await expect(sheet.locator('[data-document-row]').last().locator('button').nth(1)).toBeFocused();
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

test('a page that cannot open keeps its own tab when it is the only one (#8814)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  await page.evaluate(
    async ({ app, url }) => (await import(app)).mountHostApp(url, undefined, true),
    { app: '/test/spa-links-browser.tsx', url: at(id(0)) },
  );
  await expect(page.locator('main').getByRole('heading', { level: 2 })).toBeVisible();
  await expect(tabs(page)).toHaveText(['Unknown page']);
  await expect(tabs(page)).toHaveAttribute('aria-selected', 'true');
  await expect(tabs(page).getByRole('button')).toHaveCount(0);
  await reviewScreenshot(page, '8814-one-tab-failed-1440-light.png');
  // The reader is not stuck: "+" finds another page, shown in a tab beside this one.
  await plus(page).click();
  await expect(picker(page).getByRole('option').first()).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(plus(page)).toBeFocused();
  await plus(page).click();
  await picker(page)
    .getByRole('option', { name: /Working notes/ })
    .click();
  // This preview's synthetic ID is not a public page selector.
  await expect.poll(() => here(page)).toBe(`/page/pages/notes?tabs=${id(0)},-`);
  await expect(tab(page, 'Working notes')).toHaveAttribute('aria-selected', 'true');
});

test('the address of a deleted page keeps the other tabs in reach (#8723)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, `/page/${id(0).slice(0, 8)}?tabs=${gui},-,${core}`);
  await expect(page.getByRole('heading', { name: 'This page was deleted' })).toBeVisible();
  await expect(tabs(page)).toHaveText([/GUI squad board/, /Core decisions/]);
  await tab(page, 'Core decisions').click();
  await expect(body(page, 'Core decisions')).toBeVisible();
  await expect.poll(() => here(page)).toBe(at(core, `${gui},-`));
});

test('a page whose title is not read yet is named by its number (#8723)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, `/page/${id(0).slice(0, 8)}?tabs=${gui},-,${core}`, core);
  await expect(tabs(page)).toHaveText([/GUI squad board/, /W-3/]);
});

test('a tab goes back to where its page was left; Back keeps its own places (#9038)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, at(gui, `-,${chat}`));
  await page.addStyleTag({ content: '#tabs-fixture { min-height: 4000px }' });
  await expect(body(page, 'GUI squad board')).toBeVisible();
  const depth = () => page.evaluate(() => window.scrollY);
  const scroll = async (to: number) => {
    await page.evaluate((to) => window.scrollTo(0, to), to);
    await expect.poll(depth).toBe(to);
    // The router notes a scrolled target from its event, one frame later.
    await page.evaluate(() => new Promise((done) => requestAnimationFrame(() => done(null))));
  };
  const show = async (title: string) => {
    await tab(page, title).click();
    await expect(body(page, title)).toBeVisible();
  };
  await scroll(600);
  await show('Chat panel follow-ups');
  await expect.poll(depth).toBe(0);
  await scroll(300);
  await show('GUI squad board');
  await expect.poll(depth).toBe(600);
  // Reading on here changes no earlier place in the history.
  await scroll(900);
  await show('Chat panel follow-ups');
  await expect.poll(depth).toBe(300);
  await page.goBack();
  await expect(body(page, 'GUI squad board')).toBeVisible();
  await expect.poll(depth).toBe(900);
  await page.goBack();
  await expect(body(page, 'Chat panel follow-ups')).toBeVisible();
  await expect.poll(depth).toBe(300);
  await page.goBack();
  await expect(body(page, 'GUI squad board')).toBeVisible();
  await expect.poll(depth).toBe(600);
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
  await expect(tabs(page)).toHaveText([/Core decisions/]);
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
    // Every tab is equally wide (#8815); a title with no room ends in an ellipsis.
    const cut = tab(page, 'Go rewrite');
    const widths = await tabs(page).evaluateAll((all) =>
      all.map((one) => one.getBoundingClientRect().width),
    );
    expect(new Set(widths).size).toBe(1);
    expect(widths[0]).toBeGreaterThanOrEqual(144);
    expect(widths[0]).toBeLessThanOrEqual(184);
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
    // The three pages, after the row that opens another.
    expect(starts).toHaveLength(4);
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

/** The search that "+" opens. */
const picker = (page: Page) => page.getByRole('dialog', { name: 'Open a page in a new tab' });
const plus = (page: Page) => page.getByRole('button', { name: 'Open a page in a new tab' });
for (const theme of ['light', 'dark'] as const)
  test(`"+" opens a page in a new tab and shows it (#8814) (${theme})`, async ({ page }) => {
    await page.setViewportSize({ width: 1440, height: 900 });
    await page.emulateMedia({ colorScheme: theme });
    await mount(page, at(gui));
    await expect(body(page, 'GUI squad board')).toBeVisible();
    await expect(plus(page)).toHaveAttribute('title', 'Open a page in a new tab');
    // By keyboard: Escape gives the focus back.
    await plus(page).focus();
    await page.keyboard.press('Enter');
    await expect(picker(page)).toBeVisible();
    // The page on screen is not offered.
    await expect(picker(page).getByRole('option', { name: /GUI squad board/ })).toHaveCount(0);
    await reviewScreenshot(page, `8814-plus-1440-${theme}.png`);
    await page.keyboard.press('Escape');
    await expect(picker(page)).toHaveCount(0);
    await expect(plus(page)).toBeFocused();
    // By mouse: the chosen page gets a tab after the others and is on screen.
    await plus(page).click();
    await picker(page)
      .getByRole('option', { name: /Core decisions/ })
      .click();
    await expect(body(page, 'Core decisions')).toBeVisible();
    await expect(tabs(page)).toHaveText([/GUI squad board/, /Core decisions/]);
    await expect.poll(() => here(page)).toBe(at(core, `${gui},-`));
    // A page that is open already is shown, not opened twice.
    await plus(page).click();
    await picker(page)
      .getByRole('option', { name: /GUI squad board/ })
      .click();
    await expect(body(page, 'GUI squad board')).toBeVisible();
    await expect(tabs(page)).toHaveCount(2);
  });

test('"+" says when the window holds no more tabs (#8814)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  // 110 pages the list does not know fill the address.
  const others = Array.from({ length: 110 }, (_, n) => id(1000 + n));
  await mount(page, at(gui, ['-', ...others].join(',')));
  await expect(body(page, 'GUI squad board')).toBeVisible();
  const before = await here(page);
  await plus(page).click();
  await picker(page)
    .getByRole('option', { name: /Core decisions/ })
    .click();
  await expect(picker(page).getByRole('status')).toHaveText(
    'No more tabs fit in this window. Close a tab and try again.',
  );
  expect(await here(page)).toBe(before);
});

test('"+" on the page list keeps the tabs and shows the page (#8814)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, list(core));
  await expect(tabs(page)).toHaveText([/Core decisions/]);
  // A lone tab beside the list can close: the list is the way in.
  await tab(page, 'Core decisions').hover();
  await expect(tab(page, 'Core decisions').getByRole('button', { name: /^Close/ })).toBeVisible();
  await plus(page).click();
  await picker(page)
    .getByRole('option', { name: /Release plan/ })
    .click();
  await expect(body(page, 'Release plan')).toBeVisible();
  await expect.poll(() => here(page)).toBe(at(release, `${core},-`));
});

for (const theme of ['light', 'dark'] as const)
  test(`a phone has the button for one page, and "+" first in its sheet (#8814) (${theme})`, async ({
    page,
  }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.emulateMedia({ colorScheme: theme });
    await mount(page, at(gui));
    await expect(body(page, 'GUI squad board')).toBeVisible();
    const count = page.getByRole('button', { name: '1 tab', exact: true });
    await expect(count).toBeInViewport({ ratio: 1 });
    await reviewScreenshot(page, `8814-one-tab-390-${theme}.png`);
    await count.click();
    const sheet = page.getByRole('dialog', { name: '1 tab' });
    await expect(sheet.getByRole('listitem').first()).toHaveText('Open a page in a new tab');
    await reviewScreenshot(page, `8814-one-tab-390-open-${theme}.png`);
    await plus(page).click();
    await expect(sheet).toHaveCount(0);
    await page.keyboard.press('Escape');
    await expect(picker(page)).toHaveCount(0);
    await expect(count).toBeFocused();
    await count.click();
    await plus(page).click();
    await picker(page)
      .getByRole('option', { name: /Core decisions/ })
      .click();
    await expect(body(page, 'Core decisions')).toBeVisible();
    await expect(page.getByRole('button', { name: '2 tabs' })).toBeVisible();
  });

const eight = [chat, core, release, ...[5, 6, 7, 8].map(id)];
const order = (page: Page) =>
  tabs(page).evaluateAll((all) => all.map((one) => (one as HTMLElement).dataset.documentTab));

for (const [width, theme, room, place] of [
  // Two places on; the first and the fifth stand still under it.
  [1440, 'light', 5, 3],
  // The row holds two of the eight, so the second takes the first one's place.
  [980, 'dark', 2, 0],
] as const)
  test(`a tab is dragged to another place and nothing else moves at ${width} (#8819)`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 });
    await page.emulateMedia({ colorScheme: theme, reducedMotion: 'no-preference' });
    await mount(page, at(gui, ['-', ...eight].join(',')));
    await expect(body(page, 'GUI squad board')).toBeVisible();
    const before = await order(page);
    const boxes = () =>
      tabs(page).evaluateAll((all) => all.map((one) => one.getBoundingClientRect().x));
    const at0 = await boxes();
    expect(at0.length).toBeGreaterThanOrEqual(room);
    if (!place) expect(at0).toHaveLength(room);
    const step = at0[1]! - at0[0]!;
    const history = await page.evaluate(() => window.history.length);
    const y = (await tabs(page).nth(1).boundingBox())!.y + 10;
    const grab = at0[1]! + 40;

    // The press opens the tab, as in a browser. Escape puts it back in its place.
    await page.mouse.move(grab, y);
    await page.mouse.down();
    await expect(body(page, 'Chat panel follow-ups')).toBeVisible();
    await page.mouse.move(grab + Math.sign(place - 1) * step, y, { steps: 4 });
    await page.keyboard.press('Escape');
    await page.mouse.up();
    expect(await order(page)).toEqual(before);
    await expect(tab(page, 'Chat panel follow-ups')).toHaveAttribute('aria-selected', 'true');
    await expect(body(page, 'Chat panel follow-ups')).toBeVisible();

    await page.mouse.move(grab, y);
    await page.mouse.down();
    await page.mouse.move(grab + (place - 1) * step, y, { steps: 8 });
    const after = before.filter((_, n) => n !== 1);
    after.splice(place, 0, before[1]);
    const during = before.map((id) => at0[after.indexOf(id)]!);
    await expect
      .poll(async () => (await boxes()).every((x, n) => Math.abs(x - during[n]!) <= 0.5))
      .toBe(true);
    await reviewScreenshot(page, `8819-drag-${width}-${theme}.png`);
    await page.mouse.up();
    expect(await order(page)).toEqual(after);
    // Opening it was one visit; moving it is none.
    await expect(body(page, 'Chat panel follow-ups')).toBeVisible();
    await expect(tab(page, 'Chat panel follow-ups')).toHaveAttribute('aria-selected', 'true');
    await expect
      .poll(() => here(page))
      .toContain(`tabs=${after.map((id) => (id === chat ? '-' : id)).join(',')}`);
    expect(await page.evaluate(() => window.history.length)).toBe(history + 1);
    expect(await boxes()).toEqual(at0);

    // A press without movement still opens a tab.
    await tab(page, 'GUI squad board').click();
    await expect(body(page, 'GUI squad board')).toBeVisible();
    expect(await order(page)).toEqual(after);
  });

test('with reduced motion only the dragged tab moves until it is let go (#8819)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await mount(page, at(gui, `-,${chat},${core}`));
  await expect(body(page, 'GUI squad board')).toBeVisible();
  const boxes = () =>
    tabs(page).evaluateAll((all) => all.map((one) => one.getBoundingClientRect().x));
  const at0 = await boxes();
  const step = at0[1]! - at0[0]!;
  const y = (await tabs(page).first().boundingBox())!.y + 10;
  await page.mouse.move(at0[0]! + 40, y);
  await page.mouse.down();
  await page.mouse.move(at0[0]! + 40 + step, y, { steps: 4 });
  await expect(tabs(page).first()).toHaveAttribute('data-drag', 'held');
  const during = await boxes();
  expect(Math.abs(during[0]! - at0[1]!)).toBeLessThanOrEqual(0.5);
  expect(during.slice(1)).toEqual(at0.slice(1));
  await page.mouse.up();
  await expect.poll(() => order(page)).toEqual([chat, gui, core]);
  expect(await boxes()).toEqual(at0);
});

test('a focused tab moves by keyboard and the address keeps it (#8819)', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await mount(page, at(gui, `-,${chat},${core}`));
  await expect(body(page, 'GUI squad board')).toBeVisible();
  await tab(page, 'GUI squad board').focus();
  await page.keyboard.press('Control+Shift+ArrowRight');
  await expect(tab(page, 'GUI squad board')).toBeFocused();
  await expect(page.getByRole('status').filter({ hasText: 'tab 2 of 3' })).toHaveCount(1);
  await expect.poll(() => here(page)).toBe(at(gui, `${chat},-,${core}`));
  const url = page.url();
  await mount(page, url);
  await expect(body(page, 'GUI squad board')).toBeVisible();
  expect(await order(page)).toEqual([chat, gui, core]);
});

test('a page waiting in the "+N" list moves by its menu and the row keeps its tabs (#8819)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 980, height: 900 });
  await mount(page, at(gui, ['-', ...eight].join(',')));
  await expect(body(page, 'GUI squad board')).toBeVisible();
  const before = await order(page);
  const more = page.getByRole('button', { name: /more tabs/ });
  await more.click();
  const waiting = [gui, ...eight].filter((held) => !before.includes(held));
  expect(waiting.length).toBeGreaterThan(1);
  const row = page.locator('[data-document-row]').last();
  await row.getByRole('button', { name: /^Move / }).click();
  await page.getByRole('menuitem', { name: 'Move up' }).click();
  const all = [gui, ...eight];
  all.splice(-2, 2, all.at(-1)!, all.at(-2)!);
  await expect.poll(() => here(page)).toBe(at(gui, ['-', ...all.slice(1)].join(',')));
  expect(await order(page)).toEqual(before);
  await reviewScreenshot(page, '8819-list-980-light.png');
});

for (const theme of ['light', 'dark'] as const)
  test(`a phone moves a page in its sheet (#8819) (${theme})`, async ({ page }) => {
    await page.setViewportSize({ width: 390, height: 844 });
    await page.emulateMedia({ colorScheme: theme });
    await mount(page, at(gui, `-,${chat},${core}`));
    await expect(body(page, 'GUI squad board')).toBeVisible();
    await page.getByRole('button', { name: '3 tabs' }).click();
    const sheet = page.getByRole('dialog', { name: '3 tabs' });
    await sheet.getByRole('button', { name: 'Move Core decisions' }).click();
    await expect(page.getByRole('menuitem', { name: 'Move down' })).toBeDisabled();
    await reviewScreenshot(page, `8819-sheet-390-${theme}.png`);
    await page.getByRole('menuitem', { name: 'Move up' }).click();
    await expect.poll(() => here(page)).toBe(at(gui, `-,${core},${chat}`));
    await expect(sheet).toBeVisible();
    await expect(sheet.getByRole('button', { name: 'Move Core decisions' })).toBeFocused();
  });
