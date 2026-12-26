import { expect, test, type Page } from '@playwright/test';
import { capturePath } from './captures.js';
import { expectOutsideLinkPlacement } from './outside-link.js';
import { chatAction, commentsAction } from '../test/page-actions.js';
import { chatRegion, commentsClose, commentsRegion } from '../test/comments-region.js';

// #7026: the page's tools sit on a rail at the window's end (Chat, Comments, Select, Tidy to-dos),
// and Chat and Comments open as tabs of one side panel. From 1280px the panel pushes the page and
// its bar; narrower it lies over the page; on a phone the rail is a bottom bar and the panel a sheet.
const fixture = '/test/reply-notifications-browser.ts';
const run = (page: Page, method: string, argument?: unknown) =>
  page.evaluate(
    async ({ fixture, method, argument }) => (await import(fixture))[method](argument),
    { fixture, method, argument },
  );
const rail = (page: Page) => page.locator('.tmt-side-rail');
const sidePanel = (page: Page) => page.locator('.tmt-side-panel[aria-label="Page panel"]');
const shell = (page: Page) => page.locator('#ask-page-fixture .tmt-ui-shell');

async function mount(page: Page, width: number, theme: 'light' | 'dark' = 'light') {
  await page.setViewportSize({ width, height: 900 });
  await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' });
  await page.goto('/test/reply-notifications.html');
  await run(page, 'mount');
  await expect(page.locator('#ask-page-fixture .status')).toContainText('Live');
  await expect(chatAction(page)).toBeVisible();
}

const token = (page: Page, name: string) =>
  page.evaluate(
    (name) => parseFloat(getComputedStyle(document.documentElement).getPropertyValue(name)) || 0,
    name,
  );

for (const theme of ['light', 'dark'] as const) {
  test(`the rail keeps its order at the window's end and the panel pushes the page at 1440 ${theme}`, async ({
    page,
  }) => {
    await mount(page, 1440, theme);
    const railWidth = await token(page, '--tmt-ui-side-rail-width');
    const panelWidth = await token(page, '--tmt-ui-side-panel-width');
    expect([railWidth, panelWidth]).toEqual([56, 384]);
    const names = await rail(page)
      .getByRole('button')
      .evaluateAll((nodes) => nodes.map((node) => node.getAttribute('aria-label') ?? ''));
    // The page's More menu closes the rail, after the separator (Ben, 12-02).
    expect(names.map((name) => name.split(/ \(| ·/)[0])).toEqual([
      'Chat',
      'Comments',
      'Selection mode',
      'Resources',
      'More',
    ]);
    const column = (await rail(page).boundingBox())!;
    const more = (await rail(page)
      .getByRole('button', { name: 'More', exact: true })
      .boundingBox())!;
    const select = (await rail(page)
      .getByRole('button', { name: /^Selection mode/ })
      .boundingBox())!;
    expect(more.y - select.y - select.height).toBe(61);
    expect(column.y + column.height - more.y - more.height).toBe(6);
    expect(column).toMatchObject({ x: 1440 - railWidth, y: 12, width: 50, height: 245 });
    await expect(rail(page)).toHaveCSS('border-radius', '999px');
    await expect(chatAction(page)).toHaveCSS('border-radius', '999px');
    // The shell keeps its bar and page clear of the rail.
    await expect(shell(page)).toHaveCSS('padding-inline-end', `${railWidth}px`);

    await chatAction(page).click();
    await expect(chatRegion(page)).toBeVisible();
    // Both open the one panel; each says whether it shows its own tab (#7064).
    await expect(chatAction(page)).toHaveAttribute('aria-expanded', 'true');
    await expect(commentsAction(page)).toHaveAttribute('aria-expanded', 'false');
    const panel = (await sidePanel(page).boundingBox())!;
    expect(panel).toMatchObject({ x: 1440 - railWidth - 10 - panelWidth, y: 12, height: 876 });
    await expect(sidePanel(page)).toHaveCSS('border-radius', '18px');
    expect(column.x - panel.x - panel.width).toBe(10);
    // From 1280px nothing on the page lies under the panel: the shell ends where it starts.
    await expect(shell(page)).toHaveCSS('padding-inline-end', `${railWidth + 10 + panelWidth}px`);
    const bar = (await page.locator('#ask-page-fixture .tmt-ui-topbar').boundingBox())!;
    expect(bar.x + bar.width).toBeLessThanOrEqual(panel.x + 0.5);
    await page.screenshot({ path: capturePath(`side-rail-chat-1440-${theme}.png`) });

    // The tabs switch in place; Escape closes the panel and focus returns to the opener.
    await sidePanel(page)
      .getByRole('tab', { name: /^Comments/ })
      .click();
    await expect(commentsRegion(page)).toBeVisible();
    await expect(commentsAction(page)).toHaveAttribute('aria-expanded', 'true');
    await expect(chatAction(page)).toHaveAttribute('aria-expanded', 'false');
    await page.keyboard.press('Escape');
    await expect(sidePanel(page)).toBeHidden();
    // Escape on the Comments tab closes Comments, which hands focus to the rail's Comments button.
    await expect(commentsAction(page)).toBeFocused();
    await expect(shell(page)).toHaveCSS('padding-inline-end', `${railWidth}px`);
  });
}

test('narrower than 1280px the panel lies over the page and reserves nothing', async ({ page }) => {
  await mount(page, 1024);
  await commentsAction(page).click();
  await expect(commentsRegion(page)).toBeVisible();
  await expect(shell(page)).toHaveCSS('padding-inline-end', '56px');
  const panel = (await sidePanel(page).boundingBox())!;
  expect(panel).toMatchObject({ x: 1024 - 66 - 384, y: 12, height: 876 });
  await commentsClose(page, 'empty').click();
  await expect(sidePanel(page)).toBeHidden();
  await expect(commentsAction(page)).toBeFocused();
});

// From 761px a notification stands toward the page, the token gap clear of the rail, so it never
// covers the page tools. An open panel holds notifications back, so none lies over it.
for (const width of [1024, 1440])
  test(`notifications stand clear of the rail at ${width}`, async ({ page }) => {
    await mount(page, width);
    const gap = await token(page, '--tmt-ui-space-s');
    expect(gap).toBeGreaterThan(0);
    const card = page.locator('.tmt-ui-notification');
    await run(page, 'arrive', { destination: 'Thread', human: true });
    await expect(card).toHaveCount(1);
    const column = (await rail(page).boundingBox())!;
    const box = (await card.boundingBox())!;
    expect(box.x + box.width).toBeCloseTo(column.x - gap, 0);
    await page.screenshot({ path: capturePath(`side-rail-notification-${width}.png`) });
    await chatAction(page).click();
    await expect(chatRegion(page)).toBeVisible();
    await expect(card).toHaveCount(0);
  });

for (const theme of ['light', 'dark'] as const) {
  test(`a phone has the tools as a labelled bottom bar and the panel as a sheet ${theme}`, async ({
    page,
  }) => {
    await mount(page, 390, theme);
    const bar = (await rail(page).boundingBox())!;
    const inset = await token(page, '--tmt-ui-space-m');
    expect(bar.x).toBeCloseTo(inset, 0);
    expect(bar.x + bar.width).toBeCloseTo(390 - inset, 0);
    expect(900 - bar.y - bar.height).toBeCloseTo(inset, 0);
    // Each name shows under its icon; the button's name already says it.
    await expect(rail(page).locator('.tmt-side-rail-label').first()).toBeVisible();
    await expect(rail(page).locator('.tmt-side-rail-label').first()).toHaveAttribute(
      'aria-hidden',
      'true',
    );
    // Each name is one short line under its icon, as in m6; Selection mode's says Select.
    await expect(rail(page).locator('.tmt-side-rail-label')).toHaveText([
      'Chat',
      'Comments',
      'Select',
      'Resources',
      'More',
    ]);
    for (const label of await rail(page).locator('.tmt-side-rail-label').all()) {
      const box = (await label.boundingBox())!;
      const line = await label.evaluate((node) => parseFloat(getComputedStyle(node).lineHeight));
      expect(box.height).toBeCloseTo(line, 0);
    }
    await page.screenshot({ path: capturePath(`side-rail-bar-390-${theme}.png`) });
    await chatAction(page).click();
    await expect(chatRegion(page)).toBeVisible();
    const sheet = (await sidePanel(page).boundingBox())!;
    expect(sheet).toMatchObject({ x: 10, width: 370 });
    expect(sheet.y + sheet.height).toBe(900 - 72);
    expect(sheet.y + sheet.height).toBeLessThanOrEqual(bar.y);
    expect(sheet.height).toBeCloseTo(900 * 0.85, 0);
    await expect(sidePanel(page).locator('.tmt-side-panel-grip')).toBeVisible();
    await page.screenshot({ path: capturePath(`side-rail-sheet-390-${theme}.png`) });
    // Escape puts the sheet away and focus returns to the bar's Chat button.
    await page.keyboard.press('Escape');
    await expect(sidePanel(page)).toBeHidden();
    await expect(chatAction(page)).toBeFocused();
  });
}

for (const width of [1440, 390])
  for (const name of ['Selection mode', 'Chat', 'Comments', 'Resources'] as const)
    test(`the ${name} tooltip opens toward the page with the token gap at ${width}`, async ({
      page,
    }) => {
      await mount(page, width);
      const action = rail(page).getByRole('button', {
        name: new RegExp(`^${name}(?: \\(| ·|$)`),
      });
      for (const input of ['hover', 'keyboard'] as const) {
        await page.mouse.move(0, 0);
        if (input === 'hover') await action.hover();
        else await action.focus();
        const tooltip = rail(page).locator('.tmt-ui-icon-action-tooltip:popover-open');
        await expect(tooltip).toHaveCount(1);
        const label = tooltip.locator('.tmt-ui-icon-action-tooltip-label');
        await expect(label).toBeVisible();
        const [button, help, gap] = await Promise.all([
          action.boundingBox(),
          label.boundingBox(),
          tooltip.evaluate((node) =>
            parseFloat(getComputedStyle(node).getPropertyValue('--tmt-ui-toggle-gap')),
          ),
        ]);
        expect(gap).toBeGreaterThan(0);
        if (width === 1440) {
          // Beside the column, toward the page, centred on its button.
          expect(button!.x - help!.x - help!.width).toBeGreaterThanOrEqual(gap - 0.5);
          expect(help!.y + help!.height / 2).toBeCloseTo(button!.y + button!.height / 2, 0);
        } else {
          // Over the bottom bar.
          expect(button!.y - help!.y - help!.height).toBeGreaterThanOrEqual(gap - 0.5);
        }
        await page.keyboard.press('Escape');
        await expect(tooltip).toHaveCount(0);
      }
    });

for (const width of [390, 1440])
  test(`the Comments count marks unseen thread news with a dot at ${width}`, async ({ page }) => {
    await mount(page, width);
    const action = commentsAction(page);
    const item = rail(page).locator('.tmt-side-rail-item[data-id="comments"]');
    await run(page, 'secondThread');
    await expect(action).toHaveAccessibleName('Comments (2)');
    await expect(item.locator('.tmt-side-rail-count')).toHaveText('2');
    await expect(item.locator('.tmt-side-rail-dot')).toHaveCount(0);
    if (width === 390) {
      // On the bar the count rides the icon's top end corner, as in m6, clear of the name (#7026).
      const icon = (await item.locator('.tmt-ui-icon-action-icon > svg').boundingBox())!;
      const count = (await item.locator('.tmt-side-rail-count').boundingBox())!;
      const name = (await item.locator('.tmt-side-rail-label').boundingBox())!;
      const xs = await token(page, '--tmt-ui-space-xs');
      expect(count.x).toBeCloseTo(icon.x + icon.width - xs, 0);
      expect(count.y).toBeCloseTo(icon.y - xs, 0);
      expect(count.y + count.height).toBeLessThanOrEqual(name.y);
    }
    await run(page, 'agentResolves');
    await expect(action).toHaveAccessibleName('Comments (1) · New');
    await expect(item.locator('.tmt-side-rail-count')).toHaveText('1');
    await expect(item.locator('.tmt-side-rail-dot')).toBeVisible();
  });

test('a Chat reply cites pages of the space as chips that open them in the app (#7354)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  const id = (n: number) => `30000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
  const origin = new URL(page.url()).origin;
  await page.evaluate(
    async ({ fixture, reply, listed }) =>
      (await import(fixture)).mount({ pastReplies: true, pastReply: reply, listedPages: listed }),
    {
      fixture: '/test/ask-page-browser.tsx',
      // A token, a short link on the app's own address, and a page the space does not list.
      reply: `Plan: colab://page/${id(1)}\n\n${origin}/page/${id(2)}\n\nAnd colab://page/${id(3)}.`,
      listed: [
        { id: id(1), title: 'Release plan', icon: '🚀' },
        { id: id(2), title: 'Weekly notes for the platform squad and the release train' },
      ],
    },
  );
  await chatAction(page).click();
  const bubble = chatRegion(page).locator('.tmt-chat-bubble[data-side="agent"]').first();
  const chips = bubble.locator('.tmt-chat-bubble-references > a');
  await expect(chips).toHaveText([
    '🚀Release plan',
    'Weekly notes for the platform squad and the release train',
  ]);
  // A long title is one line with an ellipsis; its whole text is the chip's name and tip.
  const [short, wide] = [await chips.first().boundingBox(), await chips.nth(1).boundingBox()];
  expect(Math.abs(short!.height - wide!.height)).toBeLessThanOrEqual(1);
  await expect(chips.nth(1)).toHaveAccessibleName(
    'Weekly notes for the platform squad and the release train',
  );
  await expect(chips.nth(1).locator('.reply-reference-label')).toHaveAttribute(
    'title',
    'Weekly notes for the platform squad and the release train',
  );
  // Hover underlines the title, not the page's emoji.
  await chips.first().hover();
  await expect(chips.first()).toHaveCSS('text-decoration-line', 'none');
  await expect(chips.first().locator('.reply-reference-label')).toHaveCSS(
    'text-decoration-line',
    'underline',
  );
  await page.mouse.move(0, 0);
  await expect(chips.first()).toHaveAttribute('href', `/page/${id(1)}`);
  await expect(chips.nth(1)).toHaveAttribute('data-page-reference', id(2));
  // A citation in a sentence reads as the page's title, one on its own line is the chip alone, and
  // an unlisted page stays its text.
  await expect(bubble.getByTestId('ask-reply')).toHaveText(
    `Plan: Release plan And colab://page/${id(3)}.`,
  );
  await page.evaluate(() => Object.assign(globalThis, { appMarker: 'still here' }));
  await chips.first().click();
  // The app opened it: the document was not replaced, and the route names the page.
  await expect
    .poll(() => page.evaluate(() => (globalThis as { appMarker?: string }).appMarker))
    .toBe('still here');
  await expect.poll(() => page.evaluate(() => location.pathname + location.hash)).toContain(id(1));
  // Reading the registered remotes left this browser without a Remote store it never had.
  expect(
    await page.evaluate(async () => (await indexedDB.databases()).map((db) => db.name)),
  ).not.toContain('tmt-remote');
});

test('a link on a registered remote is a chip named by its alias that opens only through the bar (#7354)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.goto('/');
  // This browser registered one remote in Remote; the app only reads that store.
  const registered = JSON.stringify({
    version: 1,
    entries: [
      {
        name: 'studio',
        kind: 'local',
        url: 'http://127.0.0.1:9001/r/aaaaaaaaaaaaaaaa/',
        project: null,
      },
    ],
  });
  await page.evaluate(
    (value) =>
      new Promise<void>((resolve, reject) => {
        const opening = indexedDB.open('tmt-remote', 1);
        opening.onupgradeneeded = () => opening.result.createObjectStore('device');
        opening.onerror = () => reject(opening.error);
        opening.onsuccess = () => {
          const writing = opening.result.transaction('device', 'readwrite');
          writing.objectStore('device').put(value, 'remotes-v1');
          writing.oncomplete = () => (opening.result.close(), resolve());
          writing.onerror = () => reject(writing.error);
        };
      }),
    registered,
  );
  const seed = 'Zm9yLXRlc3RzLW9ubHktbm90LWEtcmVhbC1zZWVkLTAz';
  const reader = `http://127.0.0.1:9001/read/Ab_9-xyz#v=1&page=x&link=Ab_9-xyz&seed=${seed}&role=reader`;
  await page.evaluate(
    async ({ fixture, reply }) =>
      (await import(fixture)).mount({ pastReplies: true, pastReply: reply }),
    { fixture: '/test/ask-page-browser.tsx', reply: `Shared as ${reader} today.` },
  );
  await chatAction(page).click();
  const bubble = chatRegion(page).locator('.tmt-chat-bubble[data-side="agent"]').first();
  const chip = bubble.locator('.tmt-chat-bubble-references > button');
  await expect(chip).toHaveText('studio · Work page');
  await expect(bubble.getByTestId('ask-reply')).toHaveText('Shared as studio · Work page today.');
  // Nothing on the page carries the link's seed: no text, attribute or label.
  expect(await page.evaluate(() => document.documentElement.outerHTML)).not.toContain(seed);
  await page.evaluate(() => {
    const opened: string[] = [];
    Object.assign(globalThis, { opened });
    window.open = ((url: string) => (opened.push(url), null)) as typeof window.open;
  });
  await chip.click();
  const bar = page.locator('.page-link-bar');
  await expect(bar).toBeVisible();
  await expect(bar.locator('.page-link-url')).toHaveText('http://127.0.0.1:9001/read/Ab_9-xyz#…');
  await expectOutsideLinkPlacement(
    bar,
    page.locator('.tmt-side-panel:not([hidden]) .tmt-side-panel-body:visible'),
  );
  expect(await bar.evaluate((node) => node.outerHTML)).not.toContain(seed);
  expect(await page.evaluate(() => (globalThis as { opened?: string[] }).opened)).toEqual([]);
  await bar.getByRole('button', { name: 'Open' }).click();
  // The person confirmed: the full link opens in a new tab, as the author wrote it.
  expect(await page.evaluate(() => (globalThis as { opened?: string[] }).opened)).toEqual([reader]);
});

test('a Chat reply cites blocks as chips under its bubble, and only a live one jumps', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 });
  await page.emulateMedia({ reducedMotion: 'reduce' });
  await page.goto('/');
  const id = (n: number) => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
  await page.evaluate(
    async ({ fixture, reply }) =>
      (await import(fixture)).mount({
        structuredOutline: true,
        outlineSections: 12,
        pastReplies: true,
        pastReply: reply,
      }),
    {
      fixture: '/test/ask-page-browser.tsx',
      reply: `See colab://block/${id(1)}/${id(101)} and colab://block/${id(1)}/${id(999)}.`,
    },
  );
  await chatAction(page).click();
  const bubble = chatRegion(page).locator('.tmt-chat-bubble[data-side="agent"]').first();
  const chips = bubble.locator('.tmt-chat-bubble-references > button');
  await expect(chips).toHaveText(['Overview', 'Deleted block']);
  await expect(chips.first()).toHaveAccessibleName('Jump to Overview');
  // A citation inside a sentence reads as its block's name there, never a gap (#7026).
  await expect(bubble.getByTestId('ask-reply')).toHaveText('See Overview and Deleted block.');
  // A block the page no longer has is named, inert.
  await expect(chips.nth(1)).toBeDisabled();
  const target = page.locator(`.structured-page-stage [data-block-id="${id(101)}"]`);
  await page.mouse.wheel(0, 4000);
  await expect(target).not.toBeInViewport();
  await chips.first().click();
  await expect(target).toBeInViewport();
  await expect(target).toHaveAttribute('data-arrived', '');
  // The mark fades on its own.
  await expect(target).not.toHaveAttribute('data-arrived', '', { timeout: 4000 });
});

for (const width of [1440, 390])
  for (const theme of ['light', 'dark'] as const)
    test(`page chips at rest and on hover, for review: ${width} ${theme} (#7354)`, async ({
      page,
    }) => {
      test.skip(!process.env.COLAB_CAPTURE_DIR, 'captures only');
      await page.setViewportSize({ width, height: 900 });
      await page.emulateMedia({ colorScheme: theme });
      await page.addInitScript((value) => {
        document.documentElement.dataset.theme = value;
      }, theme);
      await page.goto('/');
      const id = (n: number) => `30000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
      await page.evaluate(
        async ({ fixture, reply, listed }) =>
          (await import(fixture)).mount({
            pastReplies: true,
            pastReply: reply,
            listedPages: listed,
          }),
        {
          fixture: '/test/ask-page-browser.tsx',
          reply: `Plan: colab://page/${id(1)}\n\ncolab://page/${id(2)}`,
          listed: [
            { id: id(1), title: 'Release plan', icon: '🚀' },
            { id: id(2), title: 'Weekly notes for the platform squad and the release train' },
          ],
        },
      );
      await chatAction(page).click();
      const bubble = chatRegion(page).locator('.tmt-chat-bubble[data-side="agent"]').first();
      const chips = bubble.locator('.tmt-chat-bubble-references > a');
      await expect(chips).toHaveCount(2);
      await page.mouse.move(0, 0);
      await page.screenshot({ path: capturePath(`page-chip-bubble-${width}-${theme}.png`) });
      await chips.first().hover();
      await page.screenshot({ path: capturePath(`page-chip-hover-page-${width}-${theme}.png`) });
    });
