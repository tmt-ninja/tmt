import { expect, test, type Locator, type Page } from '@playwright/test';
import { backToPageList, openModuleNavigation } from '../test/home-list.js';
import { reviewScreenshot } from './captures.js';

// Document tabs (#7522): the address owns the set, a tab opens behind the current page, and only
// the page on screen holds a connection.
const fixture = '/test/document-tabs-browser.tsx';
const id = (n: number) => `c010000${n}-1111-4111-8111-000000000001`;
const [gui, chat, core, release] = [1, 2, 3, 4].map(id) as [string, string, string, string];
const at = (page: string, tabs?: string) => `/colab/pages/${page}${tabs ? `?tabs=${tabs}` : ''}`;

async function mount(page: Page, url: string) {
  await page.goto('/');
  const origin = new URL(page.url()).origin;
  await page.route('**/colab/renderer.html', async (route) =>
    route.fulfill({ response: await route.fetch({ url: `${origin}/renderer.html` }) }),
  );
  await page.evaluate(async ({ fixture, url }) => (await import(fixture)).mountTabs(url), {
    fixture,
    url,
  });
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

    // Leaving for the list and coming Back keeps them too.
    await backToPageList(page);
    await expect(tabs(page)).toHaveCount(0);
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
  // Three pages may stay, however many were opened: the one on screen, and two earlier ones that
  // callbacks of the page view still name (its heading lookup and its copied block link). The view
  // stays mounted from page to page, and React keeps a callback until its inputs change.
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
    // A long title ends in an ellipsis inside a tab of the same width as the others.
    const cut = tab(page, 'Go rewrite');
    const widths = await tabs(page).evaluateAll((all) =>
      all.map((one) => one.getBoundingClientRect().width),
    );
    expect(new Set(widths).size).toBe(1);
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
