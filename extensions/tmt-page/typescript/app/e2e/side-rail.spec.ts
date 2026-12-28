import { expect, test, type Page } from '@playwright/test';
import { capturePath } from './captures.js';
import { expectOutsideLinkPlacement } from './outside-link.js';
import { chatAction, commentsAction, commentsStatus, moreAction } from '../test/page-actions.js';
import { chatRegion, commentsClose, commentsRegion } from '../test/comments-region.js';

// The right column contains Chat and the outline. Other tools open through the heading.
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
    const panelWidth = await token(page, '--tmt-ui-side-panel-width');
    expect(panelWidth).toBe(384);
    const column = (await rail(page).boundingBox())!;
    expect(column).toMatchObject({ x: 1440 - 14 - 48, y: 15, width: 48 });
    await expect(rail(page).locator('.tmt-side-rail-item:visible')).toHaveCount(1);
    await expect(rail(page).locator('.page-outline-slot')).toBeHidden();
    await expect(rail(page).getByRole('button', { name: 'Chat', exact: true })).toHaveAttribute(
      'aria-expanded',
      'false',
    );
    await expect(moreAction(page)).toBeVisible();
    await expect(shell(page)).toHaveCSS('padding-inline-end', '70px');
    await moreAction(page).click();
    const names = await page
      .getByRole('menuitem')
      .or(page.getByRole('menuitemcheckbox'))
      .allTextContents();
    const comments = names.findIndex((item) => item.startsWith('Comments'));
    const select = names.findIndex((item) => item.startsWith('Selection mode'));
    const resources = names.findIndex((item) => item.startsWith('Resources'));
    expect(comments).toBeGreaterThanOrEqual(0);
    expect(select).toBeGreaterThan(comments);
    expect(resources).toBeGreaterThan(select);
    await page.keyboard.press('Escape');
    await expect(moreAction(page)).toBeFocused();
    await chatAction(page).click();
    await expect(chatRegion(page)).toBeVisible();
    await expect(rail(page)).toBeHidden();
    await expect(chatAction(page)).toHaveAccessibleName('Close (Esc)');
    await expect(chatAction(page)).toBeFocused();
    await expect(commentsRegion(page)).toBeHidden();
    const panel = (await sidePanel(page).boundingBox())!;
    expect(panel).toMatchObject({
      x: 1440 - 12 - panelWidth,
      y: 15,
      height: 870,
      width: panelWidth,
    });
    await expect(sidePanel(page)).toHaveCSS('border-radius', '18px');
    await expect(shell(page)).toHaveCSS('padding-inline-end', `${24 + panelWidth}px`);
    const bar = (await page.locator('#ask-page-fixture .tmt-ui-topbar').boundingBox())!;
    expect(bar.x + bar.width).toBeLessThanOrEqual(panel.x + 0.5);
    await page.screenshot({ path: capturePath(`side-rail-chat-1440-${theme}.png`) });

    // More switches the conversation in place and receives focus on Escape.
    await (await commentsAction(page)).click();
    await expect(commentsRegion(page)).toBeVisible();
    await expect(chatRegion(page)).toBeHidden();
    await expect(chatAction(page)).toHaveAttribute('aria-expanded', 'false');
    await page.keyboard.press('Escape');
    await expect(sidePanel(page)).toBeHidden();
    await expect(moreAction(page)).toBeFocused();
    await expect(shell(page)).toHaveCSS('padding-inline-end', '70px');
  });
}

test('the tablet reserves space for the right column and Comments', async ({ page }) => {
  await mount(page, 1024);
  await (await commentsAction(page)).click();
  await expect(commentsRegion(page)).toBeVisible();
  await expect(shell(page)).toHaveCSS('padding-inline-end', '464px');
  const panel = (await sidePanel(page).boundingBox())!;
  expect(panel).toMatchObject({ x: 1024 - 12 - 384, y: 15, height: 870 });
  await commentsClose(page, 'empty').click();
  await expect(sidePanel(page)).toBeHidden();
  await expect(moreAction(page)).toBeFocused();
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
    expect(box.x + box.width).toBeLessThanOrEqual(column.x - gap);
    await page.screenshot({ path: capturePath(`side-rail-notification-${width}.png`) });
    await chatAction(page).click();
    await expect(chatRegion(page)).toBeVisible();
    await expect(card).toHaveCount(0);
  });

for (const theme of ['light', 'dark'] as const) {
  test(`a phone puts Chat at the bottom right and opens it full screen ${theme}`, async ({
    page,
  }) => {
    await mount(page, 390, theme);
    const bar = (await rail(page).boundingBox())!;
    expect(bar).toMatchObject({ x: 390 - 16 - 48, y: 900 - 16 - 48, width: 48, height: 48 });
    await expect(rail(page).getByRole('button')).toHaveCount(1);
    await expect(chatAction(page)).toHaveAccessibleName('Chat');
    await expect(rail(page).locator('.tmt-side-rail-label')).toBeHidden();
    await expect(moreAction(page)).toBeVisible();
    await page.screenshot({ path: capturePath(`side-rail-bar-390-${theme}.png`) });
    await chatAction(page).click();
    await expect(chatRegion(page)).toBeVisible();
    const sheet = (await sidePanel(page).boundingBox())!;
    expect(sheet).toMatchObject({ x: 0, y: 0, width: 390, height: 900 });
    await expect(sidePanel(page).locator('.tmt-side-panel-grip')).toBeHidden();
    await expect(rail(page)).toBeHidden();
    await expect(page.locator('.tmt-ui-shell-bar')).toBeHidden();
    await expect(chatAction(page)).toBeFocused();
    await page.screenshot({ path: capturePath(`side-rail-sheet-390-${theme}.png`) });
    // Escape puts the sheet away and focus returns to the bar's Chat button.
    await page.keyboard.press('Escape');
    await expect(sidePanel(page)).toBeHidden();
    await expect(chatAction(page)).toBeFocused();
  });
}

for (const width of [1440, 390])
  for (const name of ['Selection mode', 'Chat', 'Comments', 'Resources'] as const)
    test(`the ${name} tool has an accessible pointer and keyboard target at ${width}`, async ({
      page,
    }) => {
      await mount(page, width);
      if (name !== 'Chat') {
        await moreAction(page).click();
        const item = page.getByRole(name === 'Selection mode' ? 'menuitemcheckbox' : 'menuitem', {
          name: new RegExp('^' + name),
        });
        await expect(item).toBeVisible();
        await item.focus();
        await expect(item).toBeFocused();
        await page.keyboard.press('Escape');
        await expect(moreAction(page)).toBeFocused();
        return;
      }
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
    const action = commentsStatus(page);
    const dot = page.locator('.page-comments-status .page-needs-dot');
    await run(page, 'secondThread');
    await expect(action).toHaveAccessibleName('Comments (2)');
    await expect(dot).toHaveCount(0);
    await expect(await commentsAction(page)).toContainText('2');
    await page.keyboard.press('Escape');
    await run(page, 'agentResolves');
    await expect(action).toHaveAccessibleName('Comments (1) · New');
    await expect(dot).toBeVisible();
    const marker = (await dot.boundingBox())!;
    const trigger = (await moreAction(page).boundingBox())!;
    expect(marker.x).toBeGreaterThan(trigger.x);
    expect(marker.x + marker.width).toBeLessThanOrEqual(trigger.x + trigger.width);
    expect(marker.y).toBeLessThan(trigger.y + trigger.height / 2);
    await expect(await commentsAction(page)).toContainText('1');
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

for (const width of [390, 1440])
  test(`a topic or a page opened from Chat is what the reader sees at ${width}`, async ({
    page,
  }) => {
    const phone = width === 390;
    await page.setViewportSize({ width, height: 844 });
    await page.emulateMedia({ reducedMotion: 'reduce' });
    await page.goto('/');
    const id = (n: number) => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`;
    await page.evaluate(
      async ({ fixture, reply, listed }) =>
        (await import(fixture)).mount({
          structuredOutline: true,
          outlineSections: 12,
          pastReplies: true,
          pastReply: reply,
          listedPages: listed,
        }),
      {
        fixture: '/test/ask-page-browser.tsx',
        reply: `See colab://block/${id(1)}/${id(101)} and colab://page/${id(2)}.`,
        listed: [{ id: id(2), title: 'The other page' }],
      },
    );
    const chips = chatRegion(page)
      .locator('.tmt-chat-bubble[data-side="agent"]')
      .first()
      .locator('.tmt-chat-bubble-references > *');
    /** Chat lies over a phone's whole page, and beside the page on a wide screen. */
    const chatStays = async () => {
      if (phone) await expect(page.locator('.tmt-side-panel:visible')).toHaveCount(0);
      else await expect(chatRegion(page)).toBeVisible();
    };
    await chatAction(page).click();
    await chips.nth(0).click();
    const target = page.locator(`.structured-page-stage [data-block-id="${id(101)}"]`);
    await expect(target).toHaveAttribute('data-arrived', '');
    await chatStays();
    await expect(target).toBeInViewport();
    if (phone) await chatAction(page).click();
    await chips.nth(1).click();
    await expect.poll(() => page.evaluate(() => location.href)).toContain(id(2));
    await expect(target).toHaveCount(0);
    await chatStays();
    // The window opens its next page the same way.
    expect(await page.evaluate(() => sessionStorage.getItem('tmt:colab:side-panel'))).toBe(
      phone ? null : 'chat',
    );
  });
